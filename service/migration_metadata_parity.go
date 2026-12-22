package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/oekit/logx"
	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/git-ferry-core/migration"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
	sdkprov "github.com/yi-nology/go-git-platform/provider"
)

// verifyRepoParity 计算单个仓库对的完整 Parity:Git refs + (按策略请求的)元数据,
// 合并后应用仓库级豁免。调用方(VerifyMigration / Cutover 最终门禁)复用同一入口,
// 保证豁免规则在预校验与最终门禁一致生效。
func (s *Service) verifyRepoParity(ctx context.Context, c *model.MigrationCampaign, policy model.MigrationPolicy, mr *model.MigrationRepo) (*migration.ParityReport, error) {
	refsRep, err := s.verifyRepoRefs(ctx, c, mr)
	if err != nil {
		return nil, err
	}
	reports := []*migration.ParityReport{refsRep}
	if len(policy.MetadataTypes) > 0 {
		metaRep, merr := s.verifyRepoMetadata(ctx, c, policy, mr)
		if merr != nil {
			return nil, merr
		}
		reports = append(reports, metaRep)
	}
	merged := migration.MergeParityReports(reports...)
	waived, werr := s.applyRepoWaivers(ctx, mr.ID, merged)
	if werr != nil {
		return nil, werr
	}
	return waived, nil
}

// loadMetaSync 加载仓库对上下文并构造元数据执行器(源/目标本地仓 + 平台)。
func (s *Service) loadMetaSync(ctx context.Context, c *model.MigrationCampaign, policy model.MigrationPolicy, mr *model.MigrationRepo) (*metaSync, error) {
	if strings.TrimSpace(mr.TargetRepoKey) == "" {
		return nil, migrationInvalid("target repo is not bound")
	}
	srcRepo, err := s.GetRepo(ctx, mr.SourceRepoKey)
	if err != nil {
		return nil, errors.Wrap(err, "load source repo")
	}
	tgtRepo, err := s.GetRepo(ctx, mr.TargetRepoKey)
	if err != nil {
		return nil, errors.Wrap(err, "load target repo")
	}
	srcPlat, err := s.GetPlatformByID(ctx, c.SourcePlatformID)
	if err != nil {
		return nil, errors.Wrap(err, "load source platform")
	}
	tgtPlat, err := s.GetPlatformByID(ctx, c.TargetPlatformID)
	if err != nil {
		return nil, errors.Wrap(err, "load target platform")
	}
	return newMetaSync(s, c, policy, mr, srcRepo, tgtRepo, srcPlat, tgtPlat), nil
}

// verifyRepoMetadata 对仓库对执行请求的元数据类型逐项对齐检查。
// 检查 key 统一加 mr.SourceRepoKey 前缀(与 verifyRepoRefs 一致,合并报告可区分仓库)。
func (s *Service) verifyRepoMetadata(ctx context.Context, c *model.MigrationCampaign, policy model.MigrationPolicy, mr *model.MigrationRepo) (*migration.ParityReport, error) {
	e, err := s.loadMetaSync(ctx, c, policy, mr)
	if err != nil {
		return nil, err
	}
	if err := e.requireMeta(); err != nil {
		return nil, err
	}
	mappings, err := e.pairMappings(ctx)
	if err != nil {
		return nil, err
	}
	pc := &metadataParityChecker{svc: s, e: e, c: c, policy: policy, mr: mr, mappings: mappings}

	pc.checkMappings()
	if err := pc.checkExhaustedJobs(ctx); err != nil {
		return nil, err
	}
	if err := pc.checkSourceMissingObjects(ctx); err != nil {
		return nil, err
	}
	types := policy.MetadataTypes
	if model.HasMigrationMetadataType(types, model.MigrationMetadataLabel) {
		if err := pc.checkLabels(ctx); err != nil {
			return nil, err
		}
	}
	if model.HasMigrationMetadataType(types, model.MigrationMetadataMilestone) {
		if err := pc.checkMilestones(ctx); err != nil {
			return nil, err
		}
	}
	if model.HasMigrationMetadataType(types, model.MigrationMetadataIssue) {
		if err := pc.checkIssues(ctx); err != nil {
			return nil, err
		}
	}
	if model.HasMigrationMetadataType(types, model.MigrationMetadataIssueComment) {
		if err := pc.checkIssueComments(ctx); err != nil {
			return nil, err
		}
	}
	if model.HasMigrationMetadataType(types, model.MigrationMetadataPullRequest) {
		if err := pc.checkPullRequests(ctx); err != nil {
			return nil, err
		}
	}
	if model.HasMigrationMetadataType(types, model.MigrationMetadataCRComment) {
		if err := pc.checkCRComments(ctx); err != nil {
			return nil, err
		}
	}
	if model.HasMigrationMetadataType(types, model.MigrationMetadataRelease) {
		if err := pc.checkReleases(ctx); err != nil {
			return nil, err
		}
	}
	if model.HasMigrationMetadataType(types, model.MigrationMetadataSetting) {
		if err := pc.checkSettings(ctx); err != nil {
			return nil, err
		}
	}
	if model.HasMigrationMetadataType(types, model.MigrationMetadataProtectedBranch) {
		if err := pc.checkProtectedBranches(ctx); err != nil {
			return nil, err
		}
	}
	if model.HasMigrationMetadataType(types, model.MigrationMetadataMember) {
		if err := pc.checkMembers(ctx); err != nil {
			return nil, err
		}
	}
	if model.HasMigrationMetadataType(types, model.MigrationMetadataWikiPage) {
		if err := pc.checkWikiPage(ctx); err != nil {
			return nil, err
		}
	}
	if pc.skippedSystem > 0 {
		pc.warn("unsupported", "system_notes",
			fmt.Sprintf("%d system comments/notes skipped", pc.skippedSystem))
	}
	if prefix := strings.TrimSpace(mr.SourceRepoKey); prefix != "" {
		prefix += ":"
		for i := range pc.checks {
			pc.checks[i].Key = prefix + pc.checks[i].Key
		}
	}
	return migration.BuildParityReport(pc.checks), nil
}

// repoMappingIndex 仓库对相关的映射快照(按 objectType/sourceNumber 索引)。
type repoMappingIndex struct {
	all    []model.MigrationMapping
	byType map[string]map[string]*model.MigrationMapping
}

// pairMappings 拉取活动内属于当前仓库对的映射行(DTO 拷贝,避免持有 ORM 行指针)。
func (e *metaSync) pairMappings(ctx context.Context) (*repoMappingIndex, error) {
	if e.svc == nil || e.svc.migrationMappings == nil {
		return nil, errors.New("migration mapping repository is not configured")
	}
	rows, err := e.svc.migrationMappings.ListByCampaign(ctx, e.campaignID())
	if err != nil {
		return nil, errors.Wrap(err, "list migration mappings")
	}
	srcKey, tgtKey := e.srcRepoKey(), e.tgtRepoKey()
	srcPlat := e.srcPlatformType()
	idx := &repoMappingIndex{byType: map[string]map[string]*model.MigrationMapping{}}
	for _, row := range rows {
		if row.SourceRepo != srcKey {
			continue
		}
		if row.TargetRepo != "" && row.TargetRepo != tgtKey {
			continue
		}
		if srcPlat != "" && row.SourcePlatform != "" && row.SourcePlatform != srcPlat {
			continue
		}
		idx.all = append(idx.all, row)
	}
	sort.SliceStable(idx.all, func(i, j int) bool {
		if idx.all[i].ObjectType != idx.all[j].ObjectType {
			return idx.all[i].ObjectType < idx.all[j].ObjectType
		}
		if idx.all[i].SourceNumber == idx.all[j].SourceNumber {
			return false
		}
		return metaIIDLess(idx.all[i].SourceNumber, idx.all[j].SourceNumber)
	})
	for i := range idx.all {
		m := &idx.all[i]
		byKey := idx.byType[m.ObjectType]
		if byKey == nil {
			byKey = map[string]*model.MigrationMapping{}
			idx.byType[m.ObjectType] = byKey
		}
		byKey[m.SourceNumber] = m
	}
	return idx, nil
}

// metadataParityChecker 单仓库对元数据逐类检查的累积状态。
type metadataParityChecker struct {
	svc      *Service
	e        *metaSync
	c        *model.MigrationCampaign
	policy   model.MigrationPolicy
	mr       *model.MigrationRepo
	mappings *repoMappingIndex
	checks   []migration.Check

	srcIssues         []*sdkmodel.Issue
	srcIssuesLoaded   bool
	srcCRs            []*sdkmodel.ChangeRequest
	srcCRsLoaded      bool
	srcReleases       []*sdkmodel.ReleaseInfo
	srcReleasesLoaded bool

	tgtIssueComments map[string][]*sdkmodel.IssueComment
	tgtCRNotes       map[string][]*sdkmodel.IssueComment

	skippedSystem int
}

func (pc *metadataParityChecker) add(category, key, status, detail string) {
	pc.checks = append(pc.checks, migration.Check{Category: category, Key: key, Status: status, Detail: detail})
}

func (pc *metadataParityChecker) pass(category, key string) {
	pc.add(category, key, migration.CheckPass, "")
}

func (pc *metadataParityChecker) fail(category, key, detail string) {
	pc.add(category, key, migration.CheckFail, detail)
}

func (pc *metadataParityChecker) warn(category, key, detail string) {
	pc.add(category, key, migration.CheckWarn, detail)
}

func (pc *metadataParityChecker) mapping(objectType, key string) *model.MigrationMapping {
	if pc.mappings == nil {
		return nil
	}
	byKey := pc.mappings.byType[objectType]
	if byKey == nil {
		return nil
	}
	return byKey[key]
}

func (pc *metadataParityChecker) checkMappings() {
	for _, m := range pc.mappings.all {
		key := m.ObjectType + "/" + m.SourceNumber
		if m.Status == model.MigrationMappingPending || m.Status == model.MigrationMappingFailed {
			pc.fail("mapping", key, fmt.Sprintf("mapping status=%s", m.Status))
			continue
		}
		targetNumber := strings.TrimSpace(m.TargetNumber)
		if targetNumber == "" {
			pc.fail("mapping", key, "mapping target_number is empty")
			continue
		}
		// IID 一致性(不可豁免):issue/MR 的源/目标编号应保持同一数值语义
		// (plan §8.6;非数值平台标识退化为字符串比较)。
		if m.ObjectType == model.MigrationObjectIssue || m.ObjectType == model.MigrationObjectPR {
			if !migration.IIDEqual(m.SourceNumber, targetNumber) {
				pc.fail("iid", key, fmt.Sprintf("source iid=%s target iid=%s", m.SourceNumber, targetNumber))
			} else {
				pc.pass("iid", key)
			}
		}
	}
}

// checkExhaustedJobs 将重试耗尽的元数据作业显式纳入 Parity 门禁
// (设计 §8.3.5/§10.1 映射完整性:exhausted=0)。
func (pc *metadataParityChecker) checkExhaustedJobs(ctx context.Context) error {
	if pc.svc == nil || pc.svc.migrationJobs == nil || pc.mr == nil {
		return nil
	}
	jobs, err := pc.svc.migrationJobs.ListByRepo(ctx, pc.mr.ID, 200)
	if err != nil {
		return errors.Wrap(err, "list migration event jobs")
	}
	for _, j := range jobs {
		if j == nil || j.Status != model.MigrationEventStatusExhausted {
			continue
		}
		pc.fail("mapping", "exhausted_job:"+strconv.FormatUint(uint64(j.ID), 10),
			fmt.Sprintf("migration event job exhausted: %s", strings.TrimSpace(j.LastError)))
	}
	return nil
}

// checkSourceMissingObjects 校验源侧已删除对象的映射目标状态:
// - propagate_deletes=true:issue/MR 目标必须已关闭、release 目标必须已删除,否则阻塞门禁;
// - propagate_deletes=false:仅告警(source_missing)。
func (pc *metadataParityChecker) checkSourceMissingObjects(ctx context.Context) error {
	if pc.e == nil || pc.e.meta == nil || pc.mappings == nil {
		return nil
	}
	types := pc.policy.MetadataTypes
	tgtOwner, tgtRepo := pc.e.tgtOwnerRepo()

	if model.HasMigrationMetadataType(types, model.MigrationMetadataIssue) {
		if byKey := pc.mappings.byType[model.MigrationObjectIssue]; len(byKey) > 0 {
			src, err := pc.sourceIssues(ctx)
			if err != nil {
				return err
			}
			live := map[string]bool{}
			for _, si := range src {
				if si != nil && !si.IsPullRequest {
					if n := strings.TrimSpace(si.Number); n != "" {
						live[n] = true
					}
				}
			}
			for _, key := range sortedMappingKeys(byKey) {
				if live[key] {
					continue
				}
				m := byKey[key]
				catKey := "source_missing:" + key
				if !pc.policy.PropagateDeletes {
					pc.warn("issue", catKey, "source issue missing (propagate_deletes=false)")
					continue
				}
				tn := strings.TrimSpace(m.TargetNumber)
				if tn == "" {
					pc.fail("issue", catKey, "source issue missing and mapping has no target")
					continue
				}
				ti, gerr := pc.e.meta.GetIssue(ctx, pc.e.tgtPlat, tgtOwner, tgtRepo, tn)
				if gerr != nil {
					if isMigrationNotFound(gerr) {
						pc.pass("issue", catKey)
						continue
					}
					pc.fail("issue", catKey, fmt.Sprintf("target issue %s unavailable: %v", tn, gerr))
					continue
				}
				if ti == nil || normalizeIssueState(ti.State) == normalizeIssueState(sdkmodel.IssueStateClosed) {
					pc.pass("issue", catKey)
				} else {
					pc.fail("issue", catKey, "source issue missing but target issue is still open")
				}
			}
		}
	}

	if model.HasMigrationMetadataType(types, model.MigrationMetadataPullRequest) {
		if byKey := pc.mappings.byType[model.MigrationObjectPR]; len(byKey) > 0 {
			src, err := pc.sourceCRs(ctx)
			if err != nil {
				return err
			}
			live := map[string]bool{}
			for _, sc := range src {
				if sc != nil {
					if n := strings.TrimSpace(sc.Number); n != "" {
						live[n] = true
					}
				}
			}
			for _, key := range sortedMappingKeys(byKey) {
				if live[key] {
					continue
				}
				m := byKey[key]
				catKey := "source_missing:" + key
				if !pc.policy.PropagateDeletes {
					pc.warn("pull_request", catKey, "source change request missing (propagate_deletes=false)")
					continue
				}
				tn := strings.TrimSpace(m.TargetNumber)
				if tn == "" {
					pc.fail("pull_request", catKey, "source change request missing and mapping has no target")
					continue
				}
				tc, gerr := pc.e.meta.GetCR(ctx, pc.e.tgtPlat, tgtOwner, tgtRepo, tn)
				if gerr != nil {
					if isMigrationNotFound(gerr) {
						pc.pass("pull_request", catKey)
						continue
					}
					pc.fail("pull_request", catKey, fmt.Sprintf("target change request %s unavailable: %v", tn, gerr))
					continue
				}
				if tc == nil || tc.State == sdkmodel.CRStateClosed || tc.State == sdkmodel.CRStateMerged {
					pc.pass("pull_request", catKey)
				} else {
					pc.fail("pull_request", catKey, "source change request missing but target is still open")
				}
			}
		}
	}

	if model.HasMigrationMetadataType(types, model.MigrationMetadataRelease) {
		if byKey := pc.mappings.byType[model.MigrationObjectRelease]; len(byKey) > 0 {
			srcList, err := pc.sourceReleases(ctx)
			if err != nil {
				return err
			}
			live := map[string]bool{}
			for _, r := range srcList {
				if r != nil {
					if tag := strings.TrimSpace(r.TagName); tag != "" {
						live[tag] = true
					}
				}
			}
			for _, key := range sortedMappingKeys(byKey) {
				if live[key] {
					continue
				}
				catKey := "source_missing:" + key
				if !pc.policy.PropagateDeletes {
					pc.warn("release", catKey, "source release missing (propagate_deletes=false)")
					continue
				}
				m := byKey[key]
				tn := strings.TrimSpace(m.TargetNumber)
				if tn == "" {
					pc.fail("release", catKey, "source release missing and mapping has no target")
					continue
				}
				tr, gerr := pc.e.meta.GetReleaseByTag(ctx, pc.e.tgtPlat, tgtOwner, tgtRepo, tn)
				if gerr != nil {
					if isMigrationNotFound(gerr) {
						pc.pass("release", catKey)
						continue
					}
					pc.fail("release", catKey, fmt.Sprintf("target release %s unavailable: %v", tn, gerr))
					continue
				}
				if tr == nil {
					pc.pass("release", catKey)
				} else {
					pc.fail("release", catKey, "source release missing but target release still exists")
				}
			}
		}
	}
	return nil
}

func (pc *metadataParityChecker) checkLabels(ctx context.Context) error {
	src, err := pc.e.ensureSourceLabels(ctx)
	if err != nil {
		return err
	}
	tgt, err := pc.e.targetLabels(ctx)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(src))
	for name := range src {
		names = append(names, name)
	}
	sort.Strings(names)
	expected := map[string]bool{}
	for _, name := range names {
		sl := src[name]
		if sl == nil {
			continue
		}
		targetName := name
		if m := pc.mapping(model.MigrationObjectLabel, name); m != nil && strings.TrimSpace(m.TargetNumber) != "" {
			targetName = strings.TrimSpace(m.TargetNumber)
		}
		tl := tgt[targetName]
		if tl == nil {
			tl = tgt[name]
		}
		if tl == nil {
			pc.fail("label", name, "missing on target")
			continue
		}
		actualName := strings.TrimSpace(tl.Name)
		if actualName == "" {
			actualName = targetName
		}
		expected[actualName] = true
		var diffs []string
		if sl.Color != tl.Color {
			diffs = append(diffs, fmt.Sprintf("color source=%q target=%q", sl.Color, tl.Color))
		}
		if sl.Description != tl.Description {
			diffs = append(diffs, fmt.Sprintf("description source=%q target=%q", sl.Description, tl.Description))
		}
		if len(diffs) > 0 {
			pc.fail("label", name, strings.Join(diffs, "; "))
		} else {
			pc.pass("label", name)
		}
	}
	tgtNames := make([]string, 0, len(tgt))
	for name := range tgt {
		tgtNames = append(tgtNames, name)
	}
	sort.Strings(tgtNames)
	for _, name := range tgtNames {
		if expected[name] {
			continue
		}
		pc.warn("label", name, "exists only on target")
	}
	return nil
}

func (pc *metadataParityChecker) checkMilestones(ctx context.Context) error {
	owner, repo := pc.e.srcOwnerRepo()
	list, err := pc.e.meta.ListMilestones(ctx, pc.e.srcPlat, owner, repo)
	if err != nil {
		return errors.Wrap(err, "list source milestones")
	}
	srcList := make([]sdkmodel.Milestone, 0, len(list))
	for _, m := range list {
		if strings.TrimSpace(m.Title) != "" {
			srcList = append(srcList, m)
		}
	}
	sort.SliceStable(srcList, func(i, j int) bool {
		if srcList[i].Title != srcList[j].Title {
			return srcList[i].Title < srcList[j].Title
		}
		return srcList[i].Number < srcList[j].Number
	})
	tgt, err := pc.e.targetMilestones(ctx)
	if err != nil {
		return err
	}
	for _, sm := range srcList {
		key := strings.TrimSpace(sm.Title)
		m := pc.mapping(model.MigrationObjectMilestone, key)
		if m == nil {
			pc.fail("milestone", key, "mapping missing on source object")
			continue
		}
		if m.Status != model.MigrationMappingConverged {
			pc.fail("milestone", key, fmt.Sprintf("mapping status=%s", m.Status))
			continue
		}
		targetNumber := strings.TrimSpace(m.TargetNumber)
		if targetNumber == "" {
			pc.fail("milestone", key, "mapping target_number is empty")
			continue
		}
		tm, ok := tgt[targetNumber]
		if !ok {
			pc.fail("milestone", key, fmt.Sprintf("target milestone %s missing", targetNumber))
			continue
		}
		sc, tc := sm, tm
		if sc.State == "" {
			sc.State = sdkmodel.MilestoneStateOpen
		}
		if tc.State == "" {
			tc.State = sdkmodel.MilestoneStateOpen
		}
		if migration.MilestoneFingerprint(&sc) != migration.MilestoneFingerprint(&tc) {
			pc.fail("milestone", key, "content fingerprint mismatch")
		} else {
			pc.pass("milestone", key)
		}
	}
	return nil
}

func (pc *metadataParityChecker) sourceIssues(ctx context.Context) ([]*sdkmodel.Issue, error) {
	if pc.srcIssuesLoaded {
		return pc.srcIssues, nil
	}
	owner, repo := pc.e.srcOwnerRepo()
	list, err := pc.e.meta.ListIssues(ctx, pc.e.srcPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list source issues")
	}
	out := make([]*sdkmodel.Issue, 0, len(list))
	for _, is := range list {
		if is != nil && !is.IsPullRequest && strings.TrimSpace(is.Number) != "" {
			out = append(out, is)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Number == out[j].Number {
			return false
		}
		return metaIIDLess(out[i].Number, out[j].Number)
	})
	pc.srcIssues = out
	pc.srcIssuesLoaded = true
	return out, nil
}

// sourceReleases 缓存源 Release 列表:source-missing 检查与 checkReleases
// 共用一次源平台 ListReleases 调用(Parity 热路径少一次外部 API 往返)。
func (pc *metadataParityChecker) sourceReleases(ctx context.Context) ([]*sdkmodel.ReleaseInfo, error) {
	if pc.srcReleasesLoaded {
		return pc.srcReleases, nil
	}
	owner, repo := pc.e.srcOwnerRepo()
	list, err := pc.e.meta.ListReleases(ctx, pc.e.srcPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list source releases")
	}
	out := make([]*sdkmodel.ReleaseInfo, 0, len(list))
	for _, r := range list {
		if r != nil && strings.TrimSpace(r.TagName) != "" {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TagName < out[j].TagName })
	pc.srcReleases = out
	pc.srcReleasesLoaded = true
	return out, nil
}

func (pc *metadataParityChecker) sourceCRs(ctx context.Context) ([]*sdkmodel.ChangeRequest, error) {
	if pc.srcCRsLoaded {
		return pc.srcCRs, nil
	}
	owner, repo := pc.e.srcOwnerRepo()
	list, err := pc.e.meta.ListCRs(ctx, pc.e.srcPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list source change requests")
	}
	out := make([]*sdkmodel.ChangeRequest, 0, len(list))
	for _, cr := range list {
		if cr != nil && strings.TrimSpace(cr.Number) != "" {
			out = append(out, cr)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Number == out[j].Number {
			return false
		}
		return metaIIDLess(out[i].Number, out[j].Number)
	})
	pc.srcCRs = out
	pc.srcCRsLoaded = true
	return out, nil
}

func normalizeIssueState(state sdkmodel.IssueState) sdkmodel.IssueState {
	if state == sdkmodel.IssueStateClosed {
		return sdkmodel.IssueStateClosed
	}
	return sdkmodel.IssueStateOpen
}

func normalizedCRState(state sdkmodel.CRState) sdkmodel.CRState {
	n := migration.NormalizeCRStateForTarget(state)
	if n == "" {
		return sdkmodel.CRStateOpened
	}
	return n
}

func (pc *metadataParityChecker) sourceMilestoneTitle(ctx context.Context, ref *sdkmodel.MilestoneRef) (string, error) {
	if ref == nil {
		return "", nil
	}
	if title := strings.TrimSpace(ref.Title); title != "" {
		return title, nil
	}
	if strings.TrimSpace(ref.Number) == "" {
		return "", nil
	}
	owner, repo := pc.e.srcOwnerRepo()
	list, err := pc.e.meta.ListMilestones(ctx, pc.e.srcPlat, owner, repo)
	if err != nil {
		return "", errors.Wrap(err, "list source milestones")
	}
	for _, m := range list {
		if strings.TrimSpace(m.Number) == strings.TrimSpace(ref.Number) {
			return strings.TrimSpace(m.Title), nil
		}
	}
	return "", nil
}

func (pc *metadataParityChecker) targetMilestoneTitle(ctx context.Context, ref *sdkmodel.MilestoneRef) (string, error) {
	if ref == nil {
		return "", nil
	}
	if title := strings.TrimSpace(ref.Title); title != "" {
		return title, nil
	}
	if strings.TrimSpace(ref.Number) == "" {
		return "", nil
	}
	tgt, err := pc.e.targetMilestones(ctx)
	if err != nil {
		return "", err
	}
	if m, ok := tgt[strings.TrimSpace(ref.Number)]; ok {
		return strings.TrimSpace(m.Title), nil
	}
	return "", nil
}

func (pc *metadataParityChecker) checkIssues(ctx context.Context) error {
	src, err := pc.sourceIssues(ctx)
	if err != nil {
		return err
	}
	expected := map[string]bool{}
	if byKey := pc.mappings.byType[model.MigrationObjectIssue]; byKey != nil {
		for _, m := range byKey {
			if m != nil && strings.TrimSpace(m.TargetNumber) != "" {
				expected[strings.TrimSpace(m.TargetNumber)] = true
			}
		}
	}
	tgtOwner, tgtRepo := pc.e.tgtOwnerRepo()
	for _, si := range src {
		key := strings.TrimSpace(si.Number)
		m := pc.mapping(model.MigrationObjectIssue, key)
		if m == nil {
			pc.fail("issue", key, "mapping missing on source object")
			continue
		}
		if m.Status != model.MigrationMappingConverged {
			pc.fail("issue", key, fmt.Sprintf("mapping status=%s", m.Status))
			continue
		}
		targetNumber := strings.TrimSpace(m.TargetNumber)
		if targetNumber == "" {
			pc.fail("issue", key, "mapping target_number is empty")
			continue
		}
		ti, gerr := pc.e.meta.GetIssue(ctx, pc.e.tgtPlat, tgtOwner, tgtRepo, targetNumber)
		if gerr != nil {
			pc.fail("issue", key, fmt.Sprintf("target issue %s unavailable: %v", targetNumber, gerr))
			continue
		}
		if ti == nil {
			pc.fail("issue", key, "target issue is nil")
			continue
		}
		var diffs []string
		if si.Title != ti.Title {
			diffs = append(diffs, fmt.Sprintf("title source=%q target=%q", si.Title, ti.Title))
		}
		if si.Body != ti.Body {
			diffs = append(diffs, fmt.Sprintf("body source=%q target=%q", si.Body, ti.Body))
		}
		if normalizeIssueState(si.State) != normalizeIssueState(ti.State) {
			diffs = append(diffs, fmt.Sprintf("state source=%q target=%q",
				normalizeIssueState(si.State), normalizeIssueState(ti.State)))
		}
		if !sameStringSet(si.Labels, ti.Labels) {
			diffs = append(diffs, fmt.Sprintf("labels source=%v target=%v", si.Labels, ti.Labels))
		}
		srcMS, serr := pc.sourceMilestoneTitle(ctx, si.Milestone)
		if serr != nil {
			return serr
		}
		tgtMS, terr := pc.targetMilestoneTitle(ctx, ti.Milestone)
		if terr != nil {
			return terr
		}
		if srcMS != tgtMS {
			diffs = append(diffs, fmt.Sprintf("milestone source=%q target=%q", srcMS, tgtMS))
		}
		if len(diffs) > 0 {
			pc.fail("issue", key, strings.Join(diffs, "; "))
		} else {
			pc.pass("issue", key)
		}
	}
	owner, repo := pc.e.tgtOwnerRepo()
	tgtList, lerr := pc.e.meta.ListIssues(ctx, pc.e.tgtPlat, owner, repo)
	if lerr != nil {
		return errors.Wrap(lerr, "list target issues")
	}
	for _, ti := range tgtList {
		if ti == nil || ti.IsPullRequest {
			continue
		}
		number := strings.TrimSpace(ti.Number)
		if number == "" || expected[number] {
			continue
		}
		pc.fail("issue", "extra:"+number, "exists only on target")
	}
	return nil
}

func (pc *metadataParityChecker) targetIssueComments(ctx context.Context, targetIssueNumber string) ([]*sdkmodel.IssueComment, error) {
	if pc.tgtIssueComments == nil {
		pc.tgtIssueComments = map[string][]*sdkmodel.IssueComment{}
	}
	if list, ok := pc.tgtIssueComments[targetIssueNumber]; ok {
		return list, nil
	}
	owner, repo := pc.e.tgtOwnerRepo()
	list, err := pc.e.meta.ListIssueComments(ctx, pc.e.tgtPlat, owner, repo, targetIssueNumber)
	if err != nil {
		return nil, errors.Wrapf(err, "list target issue comments for #%s", targetIssueNumber)
	}
	pc.tgtIssueComments[targetIssueNumber] = list
	return list, nil
}

func (pc *metadataParityChecker) checkIssueComments(ctx context.Context) error {
	src, err := pc.sourceIssues(ctx)
	if err != nil {
		return err
	}
	srcOwner, srcRepo := pc.e.srcOwnerRepo()
	expected := map[string]map[int64]bool{}
	for _, si := range src {
		issueNumber := strings.TrimSpace(si.Number)
		comments, lerr := pc.e.meta.ListIssueComments(ctx, pc.e.srcPlat, srcOwner, srcRepo, issueNumber)
		if lerr != nil {
			return errors.Wrapf(lerr, "list source issue comments for #%s", issueNumber)
		}
		sorted := make([]*sdkmodel.IssueComment, 0, len(comments))
		for _, c := range comments {
			if c != nil {
				sorted = append(sorted, c)
			}
		}
		sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
		targetIssueNumber := ""
		if im := pc.mapping(model.MigrationObjectIssue, issueNumber); im != nil && im.Status == model.MigrationMappingConverged {
			targetIssueNumber = strings.TrimSpace(im.TargetNumber)
		}
		for _, sc := range sorted {
			if sc.System {
				pc.skippedSystem++
				continue
			}
			key := strconv.FormatInt(sc.ID, 10)
			rawKey := issueNumber + "/" + key
			m := pc.mapping(model.MigrationObjectIssueComment, key)
			if m == nil {
				pc.fail("issue_comment", rawKey, "mapping missing on source object")
				continue
			}
			if m.Status != model.MigrationMappingConverged {
				pc.fail("issue_comment", rawKey, fmt.Sprintf("mapping status=%s", m.Status))
				continue
			}
			targetNumber := strings.TrimSpace(m.TargetNumber)
			if targetNumber == "" {
				pc.fail("issue_comment", rawKey, "mapping target_number is empty")
				continue
			}
			if targetIssueNumber == "" {
				pc.fail("issue_comment", rawKey, "target issue mapping missing")
				continue
			}
			targetID, perr := strconv.ParseInt(targetNumber, 10, 64)
			if perr != nil {
				pc.fail("issue_comment", rawKey, fmt.Sprintf("invalid target comment id %q", targetNumber))
				continue
			}
			tgtComments, cerr := pc.targetIssueComments(ctx, targetIssueNumber)
			if cerr != nil {
				return cerr
			}
			var tc *sdkmodel.IssueComment
			for _, x := range tgtComments {
				if x != nil && x.ID == targetID {
					tc = x
					break
				}
			}
			if tc == nil {
				pc.fail("issue_comment", rawKey, fmt.Sprintf("target comment %d missing", targetID))
				continue
			}
			if expected[targetIssueNumber] == nil {
				expected[targetIssueNumber] = map[int64]bool{}
			}
			expected[targetIssueNumber][targetID] = true
			if tc.Body != sc.Body {
				pc.fail("issue_comment", rawKey, "body mismatch")
			} else {
				pc.pass("issue_comment", rawKey)
			}
		}
		if targetIssueNumber != "" {
			tgtComments, cerr := pc.targetIssueComments(ctx, targetIssueNumber)
			if cerr != nil {
				return cerr
			}
			for _, tc := range tgtComments {
				if tc == nil || tc.System {
					continue
				}
				if expected[targetIssueNumber] != nil && expected[targetIssueNumber][tc.ID] {
					continue
				}
				pc.fail("issue_comment", "extra:"+strconv.FormatInt(tc.ID, 10), "exists only on target")
			}
		}
	}
	return nil
}

func (pc *metadataParityChecker) checkPullRequests(ctx context.Context) error {
	srcList, err := pc.sourceCRs(ctx)
	if err != nil {
		return err
	}
	expected := map[string]bool{}
	if byKey := pc.mappings.byType[model.MigrationObjectPR]; byKey != nil {
		for _, m := range byKey {
			if m != nil && strings.TrimSpace(m.TargetNumber) != "" {
				expected[strings.TrimSpace(m.TargetNumber)] = true
			}
		}
	}
	tgtOwner, tgtRepo := pc.e.tgtOwnerRepo()
	for _, sc := range srcList {
		key := strings.TrimSpace(sc.Number)
		m := pc.mapping(model.MigrationObjectPR, key)
		if m == nil {
			pc.fail("pull_request", key, "mapping missing on source object")
			continue
		}
		if m.Status != model.MigrationMappingConverged {
			pc.fail("pull_request", key, fmt.Sprintf("mapping status=%s", m.Status))
			continue
		}
		targetNumber := strings.TrimSpace(m.TargetNumber)
		if targetNumber == "" {
			pc.fail("pull_request", key, "mapping target_number is empty")
			continue
		}
		tc, gerr := pc.e.meta.GetCR(ctx, pc.e.tgtPlat, tgtOwner, tgtRepo, targetNumber)
		if gerr != nil {
			pc.fail("pull_request", key, fmt.Sprintf("target change request %s unavailable: %v", targetNumber, gerr))
			continue
		}
		if tc == nil {
			pc.fail("pull_request", key, "target change request is nil")
			continue
		}
		var diffs []string
		if sc.Title != tc.Title {
			diffs = append(diffs, fmt.Sprintf("title source=%q target=%q", sc.Title, tc.Title))
		}
		if sc.Description != tc.Description {
			diffs = append(diffs, fmt.Sprintf("description source=%q target=%q", sc.Description, tc.Description))
		}
		if !sameStringSet(sc.Labels, tc.Labels) {
			diffs = append(diffs, fmt.Sprintf("labels source=%v target=%v", sc.Labels, tc.Labels))
		}
		if sc.SourceBranch != tc.SourceBranch {
			diffs = append(diffs, fmt.Sprintf("source_branch source=%q target=%q", sc.SourceBranch, tc.SourceBranch))
		}
		if sc.TargetBranch != tc.TargetBranch {
			diffs = append(diffs, fmt.Sprintf("target_branch source=%q target=%q", sc.TargetBranch, tc.TargetBranch))
		}
		if normalizedCRState(sc.State) != normalizedCRState(tc.State) {
			diffs = append(diffs, fmt.Sprintf("state source=%q target=%q",
				normalizedCRState(sc.State), normalizedCRState(tc.State)))
		}
		if sc.Draft && !tc.Draft {
			pc.warn("unsupported", "draft/"+key, "draft state not mirrored on target")
		}
		if len(diffs) > 0 {
			pc.fail("pull_request", key, strings.Join(diffs, "; "))
		} else {
			pc.pass("pull_request", key)
		}
	}
	owner, repo := pc.e.tgtOwnerRepo()
	tgtList, lerr := pc.e.meta.ListCRs(ctx, pc.e.tgtPlat, owner, repo)
	if lerr != nil {
		return errors.Wrap(lerr, "list target change requests")
	}
	for _, tc := range tgtList {
		if tc == nil {
			continue
		}
		number := strings.TrimSpace(tc.Number)
		if number == "" || expected[number] {
			continue
		}
		pc.fail("pull_request", "extra:"+number, "exists only on target")
	}
	return nil
}

func isMergedMirrorNote(sc *sdkmodel.ChangeRequest, body string) bool {
	if sc == nil || sc.State != sdkmodel.CRStateMerged {
		return false
	}
	if body == mergedMirrorNoteBody(sc) {
		return true
	}
	number := strings.TrimSpace(sc.Number)
	return body == fmt.Sprintf("Mirrored from source merged MR !%s", number)
}

func (pc *metadataParityChecker) targetCRNotes(ctx context.Context, targetCRNumber string) ([]*sdkmodel.IssueComment, error) {
	if pc.tgtCRNotes == nil {
		pc.tgtCRNotes = map[string][]*sdkmodel.IssueComment{}
	}
	if list, ok := pc.tgtCRNotes[targetCRNumber]; ok {
		return list, nil
	}
	owner, repo := pc.e.tgtOwnerRepo()
	list, err := pc.e.meta.ListCRNotes(ctx, pc.e.tgtPlat, owner, repo, targetCRNumber)
	if err != nil {
		return nil, errors.Wrapf(err, "list target change request notes for !%s", targetCRNumber)
	}
	pc.tgtCRNotes[targetCRNumber] = list
	return list, nil
}

func (pc *metadataParityChecker) checkCRComments(ctx context.Context) error {
	srcList, err := pc.sourceCRs(ctx)
	if err != nil {
		return err
	}
	srcOwner, srcRepo := pc.e.srcOwnerRepo()
	expected := map[string]map[string]bool{}
	for _, sc := range srcList {
		crNumber := strings.TrimSpace(sc.Number)
		notes, lerr := pc.e.meta.ListCRNotes(ctx, pc.e.srcPlat, srcOwner, srcRepo, crNumber)
		if lerr != nil {
			return errors.Wrapf(lerr, "list source notes for change request !%s", crNumber)
		}
		sorted := make([]*sdkmodel.IssueComment, 0, len(notes))
		for _, n := range notes {
			if n != nil {
				sorted = append(sorted, n)
			}
		}
		sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
		targetCRNumber := ""
		if pm := pc.mapping(model.MigrationObjectPR, crNumber); pm != nil && pm.Status == model.MigrationMappingConverged {
			targetCRNumber = strings.TrimSpace(pm.TargetNumber)
		}
		for _, sn := range sorted {
			if sn.System {
				pc.skippedSystem++
				continue
			}
			key := strconv.FormatInt(sn.ID, 10)
			rawKey := crNumber + "/" + key
			m := pc.mapping(model.MigrationObjectCRComment, key)
			if m == nil {
				pc.fail("cr_comment", rawKey, "mapping missing on source object")
				continue
			}
			if m.Status != model.MigrationMappingConverged {
				pc.fail("cr_comment", rawKey, fmt.Sprintf("mapping status=%s", m.Status))
				continue
			}
			targetNumber := strings.TrimSpace(m.TargetNumber)
			if targetNumber == "" {
				pc.fail("cr_comment", rawKey, "mapping target_number is empty")
				continue
			}
			if targetCRNumber == "" {
				pc.fail("cr_comment", rawKey, "target change request mapping missing")
				continue
			}
			tgtNotes, nerr := pc.targetCRNotes(ctx, targetCRNumber)
			if nerr != nil {
				return nerr
			}
			var tn *sdkmodel.IssueComment
			for _, x := range tgtNotes {
				if x != nil && strconv.FormatInt(x.ID, 10) == targetNumber {
					tn = x
					break
				}
			}
			if tn == nil {
				pc.fail("cr_comment", rawKey, fmt.Sprintf("target note %s missing", targetNumber))
				continue
			}
			if expected[targetCRNumber] == nil {
				expected[targetCRNumber] = map[string]bool{}
			}
			expected[targetCRNumber][targetNumber] = true
			if tn.Body != sn.Body {
				pc.fail("cr_comment", rawKey, "body mismatch")
			} else {
				pc.pass("cr_comment", rawKey)
			}
		}
		if targetCRNumber != "" {
			tgtNotes, nerr := pc.targetCRNotes(ctx, targetCRNumber)
			if nerr != nil {
				return nerr
			}
			for _, tn := range tgtNotes {
				if tn == nil || tn.System {
					continue
				}
				idStr := strconv.FormatInt(tn.ID, 10)
				if expected[targetCRNumber] != nil && expected[targetCRNumber][idStr] {
					continue
				}
				if isMergedMirrorNote(sc, tn.Body) {
					continue
				}
				pc.fail("cr_comment", "extra:"+idStr, "exists only on target")
			}
		}
	}
	return nil
}

func (pc *metadataParityChecker) checkReleases(ctx context.Context) error {
	srcList, err := pc.sourceReleases(ctx)
	if err != nil {
		return err
	}
	tgtOwner, tgtRepo := pc.e.tgtOwnerRepo()
	for _, sr := range srcList {
		tag := strings.TrimSpace(sr.TagName)
		m := pc.mapping(model.MigrationObjectRelease, tag)
		if m == nil {
			pc.fail("release", tag, "mapping missing on source object")
			continue
		}
		if m.Status != model.MigrationMappingConverged {
			pc.fail("release", tag, fmt.Sprintf("mapping status=%s", m.Status))
			continue
		}
		targetTag := strings.TrimSpace(m.TargetNumber)
		if targetTag == "" {
			pc.fail("release", tag, "mapping target_number is empty")
			continue
		}
		tr, gerr := pc.e.meta.GetReleaseByTag(ctx, pc.e.tgtPlat, tgtOwner, tgtRepo, targetTag)
		if gerr != nil {
			pc.fail("release", tag, fmt.Sprintf("target release %s unavailable: %v", targetTag, gerr))
			continue
		}
		if tr == nil {
			pc.fail("release", tag, "target release is nil")
			continue
		}
		var diffs []string
		if sr.Title != tr.Title {
			diffs = append(diffs, fmt.Sprintf("title source=%q target=%q", sr.Title, tr.Title))
		}
		if sr.Body != tr.Body {
			diffs = append(diffs, "body mismatch")
		}
		if sr.Draft != tr.Draft {
			diffs = append(diffs, fmt.Sprintf("draft source=%v target=%v", sr.Draft, tr.Draft))
		}
		if sr.Prerelease != tr.Prerelease {
			diffs = append(diffs, fmt.Sprintf("prerelease source=%v target=%v", sr.Prerelease, tr.Prerelease))
		}
		if len(diffs) > 0 {
			pc.fail("release", tag, strings.Join(diffs, "; "))
		} else {
			pc.pass("release", tag)
		}
		if len(sr.Assets) > 0 {
			pc.warn("unsupported", "release_assets/"+tag,
				fmt.Sprintf("%d release assets not replicated", len(sr.Assets)))
		}
	}
	return nil
}

func (pc *metadataParityChecker) checkSettings(ctx context.Context) error {
	srcOwner, srcRepo := pc.e.srcOwnerRepo()
	tgtOwner, tgtRepo := pc.e.tgtOwnerRepo()
	src, err := pc.e.meta.GetRepo(ctx, pc.e.srcPlat, srcOwner, srcRepo)
	if err != nil {
		return errors.Wrap(err, "get source repo settings")
	}
	tgt, err := pc.e.meta.GetRepo(ctx, pc.e.tgtPlat, tgtOwner, tgtRepo)
	if err != nil {
		return errors.Wrap(err, "get target repo settings")
	}
	if src == nil || tgt == nil {
		pc.fail("setting", "repo", "repository settings unavailable for comparison")
		return nil
	}
	if src.Description != tgt.Description {
		pc.fail("setting", "description", fmt.Sprintf("source=%q target=%q", src.Description, tgt.Description))
	} else {
		pc.pass("setting", "description")
	}
	if src.DefaultBranch != tgt.DefaultBranch {
		pc.fail("setting", "default_branch", fmt.Sprintf("source=%q target=%q", src.DefaultBranch, tgt.DefaultBranch))
	} else {
		pc.pass("setting", "default_branch")
	}
	if src.Private != tgt.Private {
		pc.fail("setting", "private", fmt.Sprintf("source=%v target=%v", src.Private, tgt.Private))
	} else {
		pc.pass("setting", "private")
	}
	return nil
}

func (pc *metadataParityChecker) checkProtectedBranches(ctx context.Context) error {
	srcOwner, srcRepo := pc.e.srcOwnerRepo()
	tgtOwner, tgtRepo := pc.e.tgtOwnerRepo()
	srcList, err := pc.e.meta.ListBranchProtections(ctx, pc.e.srcPlat, srcOwner, srcRepo)
	if err != nil {
		return errors.Wrap(err, "list source branch protections")
	}
	tgtList, err := pc.e.meta.ListBranchProtections(ctx, pc.e.tgtPlat, tgtOwner, tgtRepo)
	if err != nil {
		return errors.Wrap(err, "list target branch protections")
	}
	srcByKey := map[string]*sdkmodel.BranchProtection{}
	for _, bp := range srcList {
		if key := branchProtectionKey(bp); key != "" {
			srcByKey[key] = bp
		}
	}
	tgtByKey := map[string]*sdkmodel.BranchProtection{}
	for _, bp := range tgtList {
		if key := branchProtectionKey(bp); key != "" {
			tgtByKey[key] = bp
		}
	}
	srcKeys := make([]string, 0, len(srcByKey))
	for key := range srcByKey {
		srcKeys = append(srcKeys, key)
	}
	sort.Strings(srcKeys)
	for _, key := range srcKeys {
		tb, ok := tgtByKey[key]
		if !ok {
			pc.fail("protected_branch", key, "missing on target")
			continue
		}
		if migration.BranchProtectionFingerprint(srcByKey[key]) != migration.BranchProtectionFingerprint(tb) {
			pc.fail("protected_branch", key, "content fingerprint mismatch")
		} else {
			pc.pass("protected_branch", key)
		}
	}
	tgtKeys := make([]string, 0, len(tgtByKey))
	for key := range tgtByKey {
		tgtKeys = append(tgtKeys, key)
	}
	sort.Strings(tgtKeys)
	for _, key := range tgtKeys {
		if _, ok := srcByKey[key]; ok {
			continue
		}
		pc.fail("protected_branch", key, "exists only on target")
	}
	return nil
}

func (pc *metadataParityChecker) checkMembers(ctx context.Context) error {
	srcOwner, srcRepo := pc.e.srcOwnerRepo()
	tgtOwner, tgtRepo := pc.e.tgtOwnerRepo()
	srcList, err := pc.e.meta.ListCollaborators(ctx, pc.e.srcPlat, srcOwner, srcRepo)
	if err != nil {
		return errors.Wrap(err, "list source collaborators")
	}
	tgtList, err := pc.e.meta.ListCollaborators(ctx, pc.e.tgtPlat, tgtOwner, tgtRepo)
	if err != nil {
		return errors.Wrap(err, "list target collaborators")
	}
	tgtByLower := map[string]*sdkmodel.Collaborator{}
	for _, c := range tgtList {
		if c != nil && strings.TrimSpace(c.Username) != "" {
			tgtByLower[strings.ToLower(strings.TrimSpace(c.Username))] = c
		}
	}
	mappedSources := map[string]bool{}
	if byKey := pc.mappings.byType[model.MigrationObjectMember]; byKey != nil {
		srcUsers := make([]string, 0, len(byKey))
		for u := range byKey {
			srcUsers = append(srcUsers, u)
		}
		sort.Strings(srcUsers)
		for _, srcUser := range srcUsers {
			m := byKey[srcUser]
			mappedSources[strings.ToLower(strings.TrimSpace(srcUser))] = true
			if m == nil {
				continue
			}
			targetUser := strings.TrimSpace(m.TargetNumber)
			if targetUser == "" {
				pc.fail("member", srcUser, "mapping target_number is empty")
				continue
			}
			tc := tgtByLower[strings.ToLower(targetUser)]
			if tc == nil {
				pc.fail("member", srcUser, fmt.Sprintf("target user %q missing", targetUser))
				continue
			}
			perm := migration.NormalizeMemberPermission(tc.Permission)
			if perm != "read" {
				pc.fail("member", srcUser, fmt.Sprintf("target user %q permission=%s want read", targetUser, perm))
			} else {
				pc.pass("member", srcUser)
			}
		}
	}
	srcUsers := map[string]bool{}
	for _, c := range srcList {
		if c == nil {
			continue
		}
		if u := strings.TrimSpace(c.Username); u != "" {
			srcUsers[u] = true
		}
	}
	names := make([]string, 0, len(srcUsers))
	for u := range srcUsers {
		names = append(names, u)
	}
	sort.Strings(names)
	for _, u := range names {
		if mappedSources[strings.ToLower(u)] {
			continue
		}
		pc.warn("member", u, "unmapped")
	}
	return nil
}

func (pc *metadataParityChecker) checkWikiPage(ctx context.Context) error {
	taskKey := strings.TrimSpace(pc.mr.SyncTaskKey)
	if taskKey == "" {
		pc.fail("wiki", "sync_enabled", "hosted sync task is not bound")
	} else {
		task, err := pc.svc.GetTask(ctx, taskKey)
		switch {
		case err != nil:
			pc.fail("wiki", "sync_enabled", fmt.Sprintf("load hosted sync task: %v", err))
		case task == nil || !task.SyncWiki:
			pc.fail("wiki", "sync_enabled", "sync_wiki is disabled on hosted sync task")
		default:
			pc.pass("wiki", "sync_enabled")
		}
	}
	pc.warn("unsupported", "wiki/refs",
		"wiki refs are synced by the hosted Git task; page-by-page ref parity is not compared")
	return nil
}

// --- 豁免(waivers) ---

var migrationWaiverForbiddenCategories = map[string]bool{
	"mapping": true,
	"iid":     true,
	"refs":    true,
}

func isWaiverForbiddenCategory(category string) bool {
	return migrationWaiverForbiddenCategories[strings.ToLower(strings.TrimSpace(category))]
}

func (s *Service) loadMigrationRepo(ctx context.Context, repoID uint) (*model.MigrationRepo, error) {
	mr, err := s.migrationRepos.Get(ctx, repoID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrMigrationNotFound
		}
		return nil, err
	}
	return mr, nil
}

// AddMigrationWaiver 登记/刷新仓库对的奇偶校验豁免项:
// mapping/iid/refs 属数据一致性底线,禁止豁免;其余类别由 applyRepoWaivers 生效。
func (s *Service) AddMigrationWaiver(ctx context.Context, repoID uint, category, key, reason, waivedBy string) (*model.MigrationWaiver, error) {
	mr, err := s.loadMigrationRepo(ctx, repoID)
	if err != nil {
		return nil, err
	}
	category = strings.ToLower(strings.TrimSpace(category))
	key = strings.TrimSpace(key)
	reason = strings.TrimSpace(reason)
	if category == "" || key == "" || reason == "" {
		return nil, migrationInvalid("category, key and reason are required")
	}
	if isWaiverForbiddenCategory(category) {
		return nil, migrationInvalid("migration waiver category %q is not allowed (mapping/iid/refs cannot be waived)", category)
	}
	if s.migrationWaivers == nil {
		return nil, errors.New("migration waiver repository is not configured")
	}
	w := &model.MigrationWaiver{
		CampaignID: mr.CampaignID, RepoID: mr.ID, Category: category, Key: key,
		Reason: reason, WaivedBy: strings.TrimSpace(waivedBy),
	}
	if uerr := s.migrationWaivers.Upsert(ctx, w); uerr != nil {
		return nil, errors.Wrap(uerr, "upsert migration waiver")
	}
	rows, lerr := s.migrationWaivers.ListByRepo(ctx, repoID)
	if lerr != nil {
		return nil, errors.Wrap(lerr, "load migration waiver")
	}
	for _, row := range rows {
		if row != nil && row.Category == category && row.Key == key {
			return row, nil
		}
	}
	return w, nil
}

// ListMigrationWaivers 列出仓库对下的全部豁免项。
func (s *Service) ListMigrationWaivers(ctx context.Context, repoID uint) ([]*model.MigrationWaiver, error) {
	if _, err := s.loadMigrationRepo(ctx, repoID); err != nil {
		return nil, err
	}
	if s.migrationWaivers == nil {
		return nil, errors.New("migration waiver repository is not configured")
	}
	rows, err := s.migrationWaivers.ListByRepo(ctx, repoID)
	if err != nil {
		return nil, errors.Wrap(err, "list migration waivers")
	}
	return rows, nil
}

// DeleteMigrationWaiver 撤销指定豁免(不存在时静默成功)。
func (s *Service) DeleteMigrationWaiver(ctx context.Context, repoID uint, category, key string) error {
	if _, err := s.loadMigrationRepo(ctx, repoID); err != nil {
		return err
	}
	category = strings.ToLower(strings.TrimSpace(category))
	key = strings.TrimSpace(key)
	if category == "" || key == "" {
		return migrationInvalid("category and key are required")
	}
	if s.migrationWaivers == nil {
		return errors.New("migration waiver repository is not configured")
	}
	if err := s.migrationWaivers.Delete(ctx, repoID, category, key); err != nil {
		return errors.Wrap(err, "delete migration waiver")
	}
	return nil
}

// applyRepoWaivers 把仓库豁免的 fail 检查转为 warn(detail 前缀 waived: <reason>;),
// 并用重建报告重算 Blocking/Passed/Unsupported。查询豁免失败返回错误(fail-closed)。
// mapping/iid/refs 类别即使库内被手工塞入也不生效(防御性跳过)。
func (s *Service) applyRepoWaivers(ctx context.Context, repoID uint, rep *migration.ParityReport) (*migration.ParityReport, error) {
	if rep == nil || s.migrationWaivers == nil || repoID == 0 {
		return rep, nil
	}
	rows, err := s.migrationWaivers.ListByRepo(ctx, repoID)
	if err != nil {
		return nil, errors.Wrap(err, "list migration waivers")
	}
	if len(rows) == 0 {
		return rep, nil
	}
	waived := map[string]string{}
	for _, w := range rows {
		if w == nil {
			continue
		}
		category := strings.ToLower(strings.TrimSpace(w.Category))
		if isWaiverForbiddenCategory(category) {
			continue
		}
		waived[category+"|"+w.Key] = w.Reason
	}
	if len(waived) == 0 {
		return rep, nil
	}
	checks := make([]migration.Check, len(rep.Checks))
	copy(checks, rep.Checks)
	changed := false
	for i := range checks {
		if checks[i].Status != migration.CheckFail {
			continue
		}
		category := strings.ToLower(strings.TrimSpace(checks[i].Category))
		if isWaiverForbiddenCategory(category) {
			continue
		}
		reason, ok := waived[category+"|"+checks[i].Key]
		if !ok {
			continue
		}
		checks[i].Status = migration.CheckWarn
		if checks[i].Detail != "" {
			checks[i].Detail = "waived: " + reason + "; " + checks[i].Detail
		} else {
			checks[i].Detail = "waived: " + reason
		}
		changed = true
	}
	if !changed {
		return rep, nil
	}
	return migration.BuildParityReport(checks), nil
}

// --- 元数据 Parity 结果 outbox 事件 ---

// publishMigrationOutbox 落一条搬迁 parity 结果事件(RunID=0,派发按 payload 路由)。
// 落库失败只告警不阻断主流程(结果本身已在 migration_repos.parity / runs 可查)。
func (s *Service) publishMigrationOutbox(ctx context.Context, topic, campaignKey string, payload any) {
	if s.outbox == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		logx.Warn("migration: parity outbox payload marshal failed",
			"topic", topic, "campaign", campaignKey, "error", err)
		return
	}
	status := ""
	switch topic {
	case model.OutboxTopicMigrationParityPassed:
		status = "passed"
	case model.OutboxTopicMigrationParityFailed:
		status = "failed"
	case model.OutboxTopicMigrationDrift:
		status = "drift"
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ev := &model.OutboxEvent{
		Topic: topic, TaskKey: "migration:" + campaignKey, RunID: 0,
		Status: status, Payload: string(raw),
	}
	if cerr := s.outbox.Create(ctx, ev); cerr != nil {
		logx.Warn("migration: parity outbox event persist failed",
			"topic", topic, "campaign", campaignKey, "error", cerr)
	}
}

// --- Cutover 成员角色恢复 ---

// memberRolePlanItem 单个目标成员的角色恢复计划(先规划/校验,再统一执行)。
type memberRolePlanItem struct {
	targetUser  string
	currentPerm string
	desiredPerm string
	exists      bool
}

// restoreTargetMemberRoles 在目标启用前把目标成员角色恢复为源仓实时权限
// (双写期目标统一 read;cutover 后按源权限归一 write/admin/read 回收)。
// 仅恢复存在映射的成员;源侧已消失或未映射成员跳过。
//
// 两阶段执行:先完成整份计划与目标成员存在性校验(任一缺失直接失败,零改动);
// 执行中任一成员变更失败则确定性补偿——把所有计划成员恢复到双写期只读状态
// (缺失的补回 read,已提升的降回 read),保证失败回滚后目标成员既不缺失也不带写权限。
func (s *Service) restoreTargetMemberRoles(ctx context.Context, c *model.MigrationCampaign, policy model.MigrationPolicy, mr *model.MigrationRepo) error {
	e, err := s.loadMetaSync(ctx, c, policy, mr)
	if err != nil {
		return err
	}
	if err := e.requireMeta(); err != nil {
		return err
	}
	srcOwner, srcRepo := e.srcOwnerRepo()
	srcList, err := e.meta.ListCollaborators(ctx, e.srcPlat, srcOwner, srcRepo)
	if err != nil {
		return errors.Wrap(err, "list source collaborators")
	}
	srcByUser := map[string]*sdkmodel.Collaborator{}
	for _, collab := range srcList {
		if collab == nil {
			continue
		}
		u := strings.TrimSpace(collab.Username)
		if u == "" {
			continue
		}
		srcByUser[u] = collab
	}
	mappings, err := e.pairMappings(ctx)
	if err != nil {
		return err
	}
	tgtOwner, tgtRepo := e.tgtOwnerRepo()
	tgtList, err := e.meta.ListCollaborators(ctx, e.tgtPlat, tgtOwner, tgtRepo)
	if err != nil {
		return errors.Wrap(err, "list target collaborators")
	}
	tgtByLower := map[string]*sdkmodel.Collaborator{}
	for _, collab := range tgtList {
		if collab != nil && strings.TrimSpace(collab.Username) != "" {
			tgtByLower[strings.ToLower(strings.TrimSpace(collab.Username))] = collab
		}
	}
	planByLower := map[string]*memberRolePlanItem{}
	for i := range mappings.all {
		m := &mappings.all[i]
		if m.ObjectType != model.MigrationObjectMember {
			continue
		}
		srcUser := strings.TrimSpace(m.SourceNumber)
		src := srcByUser[srcUser]
		if src == nil {
			for u, collab := range srcByUser {
				if strings.EqualFold(u, srcUser) {
					src = collab
					break
				}
			}
		}
		if src == nil {
			continue
		}
		targetUser := strings.TrimSpace(m.TargetNumber)
		if targetUser == "" {
			continue
		}
		desired := migration.NormalizeMemberPermission(src.Permission)
		if desired == "" {
			continue
		}
		lower := strings.ToLower(targetUser)
		if existing, ok := planByLower[lower]; ok {
			if existing.desiredPerm != desired {
				return errors.Newf("conflicting restored roles for target member %s: %s vs %s",
					targetUser, existing.desiredPerm, desired)
			}
			continue
		}
		item := &memberRolePlanItem{targetUser: targetUser, desiredPerm: desired}
		if cur := tgtByLower[lower]; cur != nil {
			item.exists = true
			item.currentPerm = migration.NormalizeMemberPermission(cur.Permission)
			if actual := strings.TrimSpace(cur.Username); actual != "" {
				item.targetUser = actual
			}
		}
		planByLower[lower] = item
	}
	plan := make([]*memberRolePlanItem, 0, len(planByLower))
	for _, item := range planByLower {
		if !item.exists {
			return errors.Newf("target member %q is not a collaborator; refusing partial role restore", item.targetUser)
		}
		plan = append(plan, item)
	}
	// 确定性顺序(按目标用户名小写排序),便于补偿与审计可复现。
	sort.SliceStable(plan, func(i, j int) bool {
		return strings.ToLower(plan[i].targetUser) < strings.ToLower(plan[j].targetUser)
	})
	for _, item := range plan {
		if item.currentPerm == item.desiredPerm {
			continue
		}
		if aerr := e.applyCollaboratorRole(ctx, item.targetUser, item.desiredPerm); aerr != nil {
			// 补偿必须脱钩请求 ctx:客户端断连/超时导致的失败不能让补偿 API
			// 也跑在已取消的 ctx 上,否则成员角色停留在部分提升状态。
			compCtx, cancel := s.migrationCompensationCtx(ctx)
			compErr := restoreMembersReadOnly(compCtx, e, plan)
			cancel()
			if compErr != nil {
				return errors.Wrapf(aerr, "restore target member roles; compensation failed: %v", compErr)
			}
			return aerr
		}
		item.currentPerm = item.desiredPerm
	}
	return nil
}

// resetTargetMembersReadOnly 将目标侧按已收敛 member 映射登记的全部成员
// 确定性地设回双写期只读(read)。用于 cutover 启用失败补偿与人工 rollback:
// 即使源已恢复可写,目标也绝不停留在 write/admin 的 split-brain 状态。
func (s *Service) resetTargetMembersReadOnly(ctx context.Context, c *model.MigrationCampaign, policy model.MigrationPolicy, mr *model.MigrationRepo) error {
	if c == nil || mr == nil || strings.TrimSpace(mr.TargetRepoKey) == "" {
		return nil
	}
	if !model.HasMigrationMetadataType(policy.MetadataTypes, model.MigrationMetadataMember) {
		return nil
	}
	e, err := s.loadMetaSync(ctx, c, policy, mr)
	if err != nil {
		return err
	}
	if err := e.requireMeta(); err != nil {
		return err
	}
	mappings, err := e.pairMappings(ctx)
	if err != nil {
		return err
	}
	var firstErr error
	for i := range mappings.all {
		m := &mappings.all[i]
		if m.ObjectType != model.MigrationObjectMember {
			continue
		}
		targetUser := strings.TrimSpace(m.TargetNumber)
		if targetUser == "" {
			continue
		}
		if rerr := e.setCollaboratorRole(ctx, targetUser, "read"); rerr != nil {
			if firstErr == nil {
				firstErr = errors.Wrapf(rerr, "reset target collaborator %s to read", targetUser)
			}
		}
	}
	return firstErr
}

// restoreMembersReadOnly 失败补偿:把所有计划成员确定性重置回双写期只读状态
// (缺失成员补回 read,已提升成员降回 read,已是 read 的 no-op)。
func restoreMembersReadOnly(ctx context.Context, e *metaSync, plan []*memberRolePlanItem) error {
	var firstErr error
	for _, item := range plan {
		if err := e.setCollaboratorRole(ctx, item.targetUser, "read"); err != nil {
			if firstErr == nil {
				firstErr = errors.Wrapf(err, "restore target collaborator %s to read", item.targetUser)
			}
		}
	}
	return firstErr
}

// applyCollaboratorRole 已确认成员存在且角色需变更:先移除再按期望角色添加。
func (e *metaSync) applyCollaboratorRole(ctx context.Context, username, desired string) error {
	owner, repo := e.tgtOwnerRepo()
	if err := e.meta.RemoveCollaborator(ctx, e.tgtPlat, owner, repo, username); err != nil {
		return errors.Wrapf(err, "remove target collaborator %s", username)
	}
	if err := e.meta.AddCollaborator(ctx, e.tgtPlat, owner, repo, username, sdkprov.AddCollaboratorOptions{Permission: desired}); err != nil {
		return errors.Wrapf(err, "add target collaborator %s", username)
	}
	return nil
}

// setCollaboratorRole 把目标成员角色设为 desired(幂等:同角色 no-op;
// 存在不同角色先移除再添加;不存在直接添加)。
func (e *metaSync) setCollaboratorRole(ctx context.Context, username, desired string) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	owner, repo := e.tgtOwnerRepo()
	list, err := e.meta.ListCollaborators(ctx, e.tgtPlat, owner, repo)
	if err != nil {
		return errors.Wrap(err, "list target collaborators")
	}
	var cur *sdkmodel.Collaborator
	for _, collab := range list {
		if collab != nil && strings.EqualFold(strings.TrimSpace(collab.Username), username) {
			cur = collab
			break
		}
	}
	if cur != nil {
		if migration.NormalizeMemberPermission(cur.Permission) == desired {
			return nil
		}
		if rerr := e.meta.RemoveCollaborator(ctx, e.tgtPlat, owner, repo, cur.Username); rerr != nil {
			return errors.Wrapf(rerr, "remove target collaborator %s", cur.Username)
		}
	}
	if aerr := e.meta.AddCollaborator(ctx, e.tgtPlat, owner, repo, username, sdkprov.AddCollaboratorOptions{Permission: desired}); aerr != nil {
		return errors.Wrapf(aerr, "add target collaborator %s", username)
	}
	return nil
}
