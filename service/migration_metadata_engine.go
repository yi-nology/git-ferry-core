package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/git-ferry-core/migration"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
	sdkprov "github.com/yi-nology/go-git-platform/provider"
)

// metaSync 单个仓库对的元数据双写/种子收敛执行器。
// 生命周期:每次种子/事件/回扫运行时新建;缓存源/目标清单与目标成员集,避免重复列取。
type metaSync struct {
	svc     *Service
	meta    migrationMetadata
	c       *model.MigrationCampaign
	policy  model.MigrationPolicy
	mr      *model.MigrationRepo
	srcRepo *model.Repo
	tgtRepo *model.Repo
	srcPlat *model.Platform
	tgtPlat *model.Platform
	// members policy.MemberMap 的副本(源用户名 → 目标用户名)。
	members map[string]string
	// targetMembers 目标侧已有成员集合(username → username);nil 表示未成功加载。
	targetMembers map[string]string
	degraded      []string
	drift         []string

	srcLabels     map[string]*sdkmodel.Label
	tgtLabels     map[string]*sdkmodel.Label
	srcMilestones *milestoneCatalog
	tgtMilestones map[string]sdkmodel.Milestone
	membersLoaded bool
}

type milestoneCatalog struct {
	byTitle  map[string]sdkmodel.Milestone
	byNumber map[string]sdkmodel.Milestone
}

func newMetaSync(svc *Service, c *model.MigrationCampaign, policy model.MigrationPolicy, mr *model.MigrationRepo,
	srcRepo, tgtRepo *model.Repo, srcPlat, tgtPlat *model.Platform) *metaSync {
	e := &metaSync{
		svc: svc, c: c, policy: policy, mr: mr,
		srcRepo: srcRepo, tgtRepo: tgtRepo, srcPlat: srcPlat, tgtPlat: tgtPlat,
		members: map[string]string{},
	}
	if svc != nil {
		e.meta = svc.migMeta
	}
	for src, tgt := range policy.MemberMap {
		e.members[src] = tgt
	}
	return e
}

func (e *metaSync) noteDegraded(format string, args ...any) {
	e.degraded = append(e.degraded, fmt.Sprintf(format, args...))
}

// noteTargetDrift 记录目标侧真实漂移:仅当源自上次收敛以来未变化
// (mapping.ContentFingerprint == 当前源指纹)而目标内容已偏离期望时告警。
// 若源本身已变化,目标差异可能只是尚未收敛的源变更,不误报 target_drift。
func (e *metaSync) noteTargetDrift(objectType, key string, m *model.MigrationMapping, sourceFP string, diffs []string) {
	if m == nil || len(diffs) == 0 || sourceFP == "" {
		return
	}
	if m.ContentFingerprint == "" || m.ContentFingerprint != sourceFP {
		return
	}
	e.drift = append(e.drift, fmt.Sprintf("target_drift %s/%s: %s", objectType, key, strings.Join(diffs, "; ")))
}

func (e *metaSync) campaignID() uint {
	if e.c != nil {
		return e.c.ID
	}
	return 0
}

func (e *metaSync) srcPlatformType() string {
	if e.srcPlat != nil {
		return e.srcPlat.Type
	}
	return ""
}

func (e *metaSync) tgtPlatformType() string {
	if e.tgtPlat != nil {
		return e.tgtPlat.Type
	}
	return ""
}

func (e *metaSync) srcOwnerRepo() (string, string) {
	if e.srcRepo != nil {
		return e.srcRepo.PlatformOwner, e.srcRepo.PlatformRepo
	}
	if e.mr != nil {
		if owner, repo, ok := strings.Cut(e.mr.SourceRepoKey, "/"); ok {
			return owner, repo
		}
		return "", e.mr.SourceRepoKey
	}
	return "", ""
}

func (e *metaSync) tgtOwnerRepo() (string, string) {
	if e.tgtRepo != nil {
		return e.tgtRepo.PlatformOwner, e.tgtRepo.PlatformRepo
	}
	if e.mr != nil {
		return e.mr.TargetOwner, e.mr.TargetName
	}
	return "", ""
}

func (e *metaSync) srcRepoKey() string {
	owner, repo := e.srcOwnerRepo()
	return owner + "/" + repo
}

func (e *metaSync) tgtRepoKey() string {
	owner, repo := e.tgtOwnerRepo()
	return owner + "/" + repo
}

func (e *metaSync) requireMeta() error {
	if e.meta == nil {
		return errors.New("migration metadata adapter is not configured")
	}
	return nil
}

// --- 映射持久化 helper ---
//
// 身份键 = (SourcePlatform=源平台类型, SourceRepo=owner/repo, ObjectType, SourceNumber);
// 先写 pending 再创建目标对象,成功后回填 TargetNumber 并置 converged。

func (e *metaSync) findMapping(ctx context.Context, objectType, key string) (*model.MigrationMapping, error) {
	if e.svc == nil || e.svc.migrationMappings == nil {
		return nil, errors.New("migration mapping repository is not configured")
	}
	m, err := e.svc.migrationMappings.Find(e.campaignID(), e.srcPlatformType(), e.srcRepoKey(), objectType, key)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return m, nil
}

// claimedTargetSet 返回同活动同目标仓/对象类型下已被其它映射占用的目标编号集合。
// 模糊失败收养必须先排除这些目标,避免把两个源对象(例如同正文的两条评论)
// 合并到同一个已映射目标对象而静默丢失一个源对象。
func (e *metaSync) claimedTargetSet(ctx context.Context, objectType string, excludeID uint) (map[string]bool, error) {
	set := map[string]bool{}
	if e.svc == nil || e.svc.migrationMappings == nil {
		return set, nil
	}
	rows, err := e.svc.migrationMappings.ListByCampaign(ctx, e.campaignID())
	if err != nil {
		return nil, errors.Wrap(err, "list migration mappings")
	}
	tgtRepo := e.tgtRepoKey()
	for i := range rows {
		row := &rows[i]
		if row.ObjectType != objectType || row.ID == excludeID {
			continue
		}
		if row.TargetRepo != "" && row.TargetRepo != tgtRepo {
			continue
		}
		if n := strings.TrimSpace(row.TargetNumber); n != "" {
			set[n] = true
		}
	}
	return set, nil
}

// beginMapping 登记 pending 映射;已存在则返回现有映射(旧 failed 重置为 pending 可重试)。
func (e *metaSync) beginMapping(ctx context.Context, objectType, key string) (*model.MigrationMapping, error) {
	if e.svc == nil || e.svc.migrationMappings == nil {
		return nil, errors.New("migration mapping repository is not configured")
	}
	existing, err := e.findMapping(ctx, objectType, key)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if existing.Status == model.MigrationMappingFailed {
			existing.Status = model.MigrationMappingPending
			existing.LastError = ""
			if existing.CampaignID == 0 {
				existing.CampaignID = e.campaignID()
			}
			if existing.SourcePlatform == "" {
				existing.SourcePlatform = e.srcPlatformType()
			}
			if existing.SourceRepo == "" {
				existing.SourceRepo = e.srcRepoKey()
			}
			if existing.TargetPlatform == "" {
				existing.TargetPlatform = e.tgtPlatformType()
			}
			if existing.TargetRepo == "" {
				existing.TargetRepo = e.tgtRepoKey()
			}
			if serr := e.svc.migrationMappings.Save(existing); serr != nil {
				return nil, serr
			}
		}
		return existing, nil
	}
	m := &model.MigrationMapping{
		CampaignID:     e.campaignID(),
		SourcePlatform: e.srcPlatformType(),
		SourceRepo:     e.srcRepoKey(),
		ObjectType:     objectType,
		SourceNumber:   key,
		TargetPlatform: e.tgtPlatformType(),
		TargetRepo:     e.tgtRepoKey(),
		Status:         model.MigrationMappingPending,
	}
	placed, err := e.svc.migrationMappings.CreatePending(m)
	if err != nil {
		return nil, err
	}
	if !placed {
		again, ferr := e.findMapping(ctx, objectType, key)
		if ferr != nil {
			return nil, ferr
		}
		if again != nil {
			return again, nil
		}
		return nil, errors.Newf("migration mapping %s/%s exists but could not be loaded", objectType, key)
	}
	return m, nil
}

func (e *metaSync) saveConverged(_ context.Context, m *model.MigrationMapping, fp string) error {
	if m == nil {
		return errors.New("migration mapping is nil")
	}
	if e.svc == nil || e.svc.migrationMappings == nil {
		return errors.New("migration mapping repository is not configured")
	}
	now := time.Now()
	m.CampaignID = e.campaignID()
	m.SourcePlatform = e.srcPlatformType()
	m.SourceRepo = e.srcRepoKey()
	m.TargetPlatform = e.tgtPlatformType()
	m.TargetRepo = e.tgtRepoKey()
	m.ContentFingerprint = fp
	m.Status = model.MigrationMappingConverged
	m.LastError = ""
	m.MigratedAt = &now
	return e.svc.migrationMappings.Save(m)
}

// persistMapping 以整行 upsert 持久化映射当前状态(含 target_number)。
func (e *metaSync) persistMapping(_ context.Context, m *model.MigrationMapping) error {
	if m == nil {
		return errors.New("migration mapping is nil")
	}
	if e.svc == nil || e.svc.migrationMappings == nil {
		return errors.New("migration mapping repository is not configured")
	}
	m.CampaignID = e.campaignID()
	m.SourcePlatform = e.srcPlatformType()
	m.SourceRepo = e.srcRepoKey()
	m.TargetPlatform = e.tgtPlatformType()
	m.TargetRepo = e.tgtRepoKey()
	return e.svc.migrationMappings.Save(m)
}

func (e *metaSync) markMappingFailed(ctx context.Context, m *model.MigrationMapping, cause error) {
	if m == nil || e.svc == nil || e.svc.migrationMappings == nil {
		return
	}
	m.Status = model.MigrationMappingFailed
	if cause != nil {
		m.LastError = cause.Error()
	} else {
		m.LastError = ""
	}
	merr := e.svc.migrationMappings.MarkFailed(e.campaignID(), e.srcPlatformType(), e.srcRepoKey(), m.ObjectType, m.SourceNumber, cause)
	if merr != nil || m.TargetNumber != "" {
		// MarkFailed 只写 status/last_error;已回填目标编号(采纳/创建后收敛失败)或
		// MarkFailed 自身失败时走整行 upsert 兜底,确保 target_number 不丢,重试不重复创建。
		_ = e.persistMapping(ctx, m)
	}
}

func (e *metaSync) mappingTargetNumber(ctx context.Context, objectType, key string) (string, error) {
	m, err := e.findMapping(ctx, objectType, key)
	if err != nil {
		return "", err
	}
	if m == nil {
		return "", nil
	}
	return m.TargetNumber, nil
}

// --- 源/目标清单加载(单次运行内缓存) ---

func (e *metaSync) ensureSourceLabels(ctx context.Context) (map[string]*sdkmodel.Label, error) {
	if e.srcLabels != nil {
		return e.srcLabels, nil
	}
	if err := e.requireMeta(); err != nil {
		return nil, err
	}
	owner, repo := e.srcOwnerRepo()
	labels, err := e.meta.ListLabels(ctx, e.srcPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list source labels")
	}
	m := make(map[string]*sdkmodel.Label, len(labels))
	for _, l := range labels {
		if l != nil && l.Name != "" {
			m[l.Name] = l
		}
	}
	e.srcLabels = m
	return m, nil
}

func (e *metaSync) targetLabels(ctx context.Context) (map[string]*sdkmodel.Label, error) {
	if e.tgtLabels != nil {
		return e.tgtLabels, nil
	}
	if err := e.requireMeta(); err != nil {
		return nil, err
	}
	owner, repo := e.tgtOwnerRepo()
	labels, err := e.meta.ListLabels(ctx, e.tgtPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list target labels")
	}
	m := make(map[string]*sdkmodel.Label, len(labels))
	for _, l := range labels {
		if l != nil && l.Name != "" {
			m[l.Name] = l
		}
	}
	e.tgtLabels = m
	return m, nil
}

func (e *metaSync) ensureSourceMilestones(ctx context.Context) (*milestoneCatalog, error) {
	if e.srcMilestones != nil {
		return e.srcMilestones, nil
	}
	if err := e.requireMeta(); err != nil {
		return nil, err
	}
	owner, repo := e.srcOwnerRepo()
	list, err := e.meta.ListMilestones(ctx, e.srcPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list source milestones")
	}
	cat := &milestoneCatalog{
		byTitle:  make(map[string]sdkmodel.Milestone, len(list)),
		byNumber: make(map[string]sdkmodel.Milestone, len(list)),
	}
	for _, m := range list {
		if m.Number != "" {
			cat.byNumber[m.Number] = m
		}
		if m.Title != "" {
			cat.byTitle[m.Title] = m
		}
	}
	e.srcMilestones = cat
	return cat, nil
}

func (e *metaSync) targetMilestones(ctx context.Context) (map[string]sdkmodel.Milestone, error) {
	if e.tgtMilestones != nil {
		return e.tgtMilestones, nil
	}
	if err := e.requireMeta(); err != nil {
		return nil, err
	}
	owner, repo := e.tgtOwnerRepo()
	list, err := e.meta.ListMilestones(ctx, e.tgtPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list target milestones")
	}
	m := make(map[string]sdkmodel.Milestone, len(list))
	for _, ms := range list {
		if ms.Number != "" {
			m[ms.Number] = ms
		}
	}
	e.tgtMilestones = m
	return m, nil
}

// loadTargetMembers 拉取目标仓成员集合;不可用属于软失败(记录 degraded,
// 后续 assignee 映射降级为跳过而非报错,避免未知用户写入失败)。
func (e *metaSync) loadTargetMembers(ctx context.Context) {
	if e.membersLoaded {
		return
	}
	e.membersLoaded = true
	if e.meta == nil {
		return
	}
	owner, repo := e.tgtOwnerRepo()
	list, err := e.meta.ListCollaborators(ctx, e.tgtPlat, owner, repo)
	if err != nil {
		e.targetMembers = nil
		e.noteDegraded("target member set unavailable: %v", err)
		return
	}
	set := make(map[string]string, len(list))
	for _, c := range list {
		if c != nil && strings.TrimSpace(c.Username) != "" {
			set[c.Username] = c.Username
		}
	}
	e.targetMembers = set
}

func (e *metaSync) lookupTargetMember(username string) (string, bool) {
	if e.targetMembers == nil {
		return "", false
	}
	if actual, ok := e.targetMembers[username]; ok {
		return actual, true
	}
	for name := range e.targetMembers {
		if strings.EqualFold(name, username) {
			return name, true
		}
	}
	return "", false
}

// mapAssignees 映射 issue 指派人:policy.MemberMap 优先;否则源用户名必须存在于
// 目标成员集合(同名映射)。未命中省略并记 degraded。
func (e *metaSync) mapAssignees(ctx context.Context, src []string) []string {
	if len(src) == 0 {
		return nil
	}
	out := make([]string, 0, len(src))
	seen := make(map[string]bool, len(src))
	for _, raw := range src {
		username := strings.TrimSpace(raw)
		if username == "" {
			continue
		}
		target := strings.TrimSpace(e.members[username])
		if target == "" {
			// 仅在同名兜底需要时才拉取目标成员集(MemberMap 已覆盖时零额外调用)。
			e.loadTargetMembers(ctx)
			actual, ok := e.lookupTargetMember(username)
			if !ok {
				reason := "not a target member"
				if e.targetMembers == nil {
					reason = "target member set unavailable"
				}
				e.noteDegraded("issue assignee %q skipped (%s)", username, reason)
				continue
			}
			target = actual
		}
		if !seen[target] {
			seen[target] = true
			out = append(out, target)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// --- Label / Milestone ensure ---

func (e *metaSync) ensureLabel(ctx context.Context, name, color, desc string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	if err := e.requireMeta(); err != nil {
		return err
	}
	m, err := e.beginMapping(ctx, model.MigrationObjectLabel, name)
	if err != nil {
		return err
	}
	labels, err := e.targetLabels(ctx)
	if err != nil {
		return err
	}
	targetName := name
	if m.TargetNumber != "" {
		targetName = m.TargetNumber
	}
	cur, ok := labels[targetName]
	if !ok && targetName != name {
		if alt, has := labels[name]; has {
			cur, ok = alt, true
			targetName = name
		}
	}
	src := &sdkmodel.Label{Name: name, Color: color, Description: desc}
	srcFP := migration.LabelFingerprint(src)
	if ok && cur != nil {
		opts := sdkprov.UpdateLabelOptions{}
		changed := false
		var driftDiffs []string
		if cur.Color != color {
			c := color
			opts.Color = &c
			changed = true
			driftDiffs = append(driftDiffs, fmt.Sprintf("color source=%q target=%q", color, cur.Color))
		}
		if cur.Description != desc {
			d := desc
			opts.Description = &d
			changed = true
			driftDiffs = append(driftDiffs, fmt.Sprintf("description source=%q target=%q", desc, cur.Description))
		}
		if changed {
			e.noteTargetDrift(model.MigrationObjectLabel, name, m, srcFP, driftDiffs)
			owner, repo := e.tgtOwnerRepo()
			updated, uerr := e.meta.UpdateLabel(ctx, e.tgtPlat, owner, repo, targetName, opts)
			if uerr != nil {
				e.markMappingFailed(ctx, m, uerr)
				return errors.Wrapf(uerr, "update label %s", name)
			}
			if updated != nil {
				labels[targetName] = updated
			} else {
				applied := *cur
				applied.Color = color
				applied.Description = desc
				labels[targetName] = &applied
			}
		}
		m.TargetNumber = targetName
		m.SourceUpdatedAt = time.Time{}
		return e.saveConverged(ctx, m, srcFP)
	}
	owner, repo := e.tgtOwnerRepo()
	created, cerr := e.meta.CreateLabel(ctx, e.tgtPlat, owner, repo, sdkprov.CreateLabelOptions{
		Name: name, Color: color, Description: desc,
	})
	if cerr != nil {
		e.markMappingFailed(ctx, m, cerr)
		return errors.Wrapf(cerr, "create label %s", name)
	}
	if created != nil && created.Name != "" {
		targetName = created.Name
	}
	if created == nil {
		created = src
	}
	labels[targetName] = created
	m.TargetNumber = targetName
	m.SourceUpdatedAt = time.Time{}
	return e.saveConverged(ctx, m, srcFP)
}

func findTargetMilestone(list map[string]sdkmodel.Milestone, number, title string) (sdkmodel.Milestone, bool) {
	if number != "" {
		if m, ok := list[number]; ok {
			return m, true
		}
	}
	if title != "" {
		keys := make([]string, 0, len(list))
		for k := range list {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if list[k].Title == title {
				return list[k], true
			}
		}
	}
	return sdkmodel.Milestone{}, false
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func (e *metaSync) ensureMilestone(ctx context.Context, src sdkmodel.Milestone, targetNumber string) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	key := strings.TrimSpace(src.Title)
	if key == "" {
		return errors.New("source milestone title is empty")
	}
	src.Title = key
	if src.State == "" {
		src.State = sdkmodel.MilestoneStateOpen
	}
	m, err := e.beginMapping(ctx, model.MigrationObjectMilestone, key)
	if err != nil {
		return err
	}
	list, err := e.targetMilestones(ctx)
	if err != nil {
		return err
	}
	lookupNumber := targetNumber
	if lookupNumber == "" {
		lookupNumber = m.TargetNumber
	}
	srcFP := migration.MilestoneFingerprint(&src)
	if cur, ok := findTargetMilestone(list, lookupNumber, src.Title); ok {
		opts := sdkprov.UpdateMilestoneOptions{}
		changed := false
		var driftDiffs []string
		if cur.Title != src.Title {
			t := src.Title
			opts.Title = &t
			changed = true
			driftDiffs = append(driftDiffs, fmt.Sprintf("title source=%q target=%q", src.Title, cur.Title))
		}
		if cur.Description != src.Description {
			d := src.Description
			opts.Description = &d
			changed = true
			driftDiffs = append(driftDiffs, fmt.Sprintf("description source=%q target=%q", src.Description, cur.Description))
		}
		if cur.State != src.State {
			opts.State = src.State
			changed = true
			driftDiffs = append(driftDiffs, fmt.Sprintf("state source=%q target=%q", src.State, cur.State))
		}
		if src.DueOn != nil && !sameTime(cur.DueOn, src.DueOn) {
			t := *src.DueOn
			opts.DueOn = &t
			changed = true
			driftDiffs = append(driftDiffs, "due_on differs")
		}
		if src.DueOn == nil && cur.DueOn != nil {
			e.noteDegraded("milestone %q due date cannot be cleared on target", key)
		}
		if changed {
			e.noteTargetDrift(model.MigrationObjectMilestone, key, m, srcFP, driftDiffs)
			owner, repo := e.tgtOwnerRepo()
			updated, uerr := e.meta.UpdateMilestone(ctx, e.tgtPlat, owner, repo, cur.Number, opts)
			if uerr != nil {
				e.markMappingFailed(ctx, m, uerr)
				return errors.Wrapf(uerr, "update milestone %s", key)
			}
			if updated != nil {
				if updated.Number == "" {
					updated.Number = cur.Number
				}
				list[updated.Number] = *updated
			} else {
				applied := cur
				if opts.Title != nil {
					applied.Title = *opts.Title
				}
				if opts.Description != nil {
					applied.Description = *opts.Description
				}
				if opts.State != "" {
					applied.State = opts.State
				}
				if opts.DueOn != nil {
					t := *opts.DueOn
					applied.DueOn = &t
				}
				list[applied.Number] = applied
			}
		}
		m.TargetNumber = cur.Number
		m.SourceUpdatedAt = time.Time{}
		return e.saveConverged(ctx, m, srcFP)
	}
	owner, repo := e.tgtOwnerRepo()
	created, cerr := e.meta.CreateMilestone(ctx, e.tgtPlat, owner, repo, sdkprov.CreateMilestoneOptions{
		Title: src.Title, Description: src.Description, DueOn: src.DueOn,
	})
	if cerr != nil {
		e.markMappingFailed(ctx, m, cerr)
		return errors.Wrapf(cerr, "create milestone %s", key)
	}
	if created == nil || strings.TrimSpace(created.Number) == "" {
		err := errors.Newf("created milestone %q has no number", key)
		e.markMappingFailed(ctx, m, err)
		return err
	}
	list[created.Number] = *created
	m.TargetNumber = created.Number
	if err := e.saveConverged(ctx, m, srcFP); err != nil {
		return err
	}
	if created.State != src.State {
		opts := sdkprov.UpdateMilestoneOptions{State: src.State}
		updated, uerr := e.meta.UpdateMilestone(ctx, e.tgtPlat, owner, repo, created.Number, opts)
		if uerr != nil {
			e.markMappingFailed(ctx, m, uerr)
			return errors.Wrapf(uerr, "converge milestone %s state", key)
		}
		if updated != nil {
			if updated.Number == "" {
				updated.Number = created.Number
			}
			list[updated.Number] = *updated
		} else {
			applied := *created
			applied.State = src.State
			list[applied.Number] = applied
		}
	}
	return nil
}

// --- Issue ensure ---

func sortedUniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func sameStringSet(a, b []string) bool {
	sa, sb := sortedUniqueStrings(a), sortedUniqueStrings(b)
	if len(sa) != len(sb) {
		return false
	}
	for i := range sa {
		if sa[i] != sb[i] {
			return false
		}
	}
	return true
}

func milestoneNumberValue(ref *sdkmodel.MilestoneRef) string {
	if ref == nil {
		return ""
	}
	return strings.TrimSpace(ref.Number)
}

func (e *metaSync) ensureIssueLabels(ctx context.Context, labels []string) error {
	if len(labels) == 0 {
		return nil
	}
	catalog, err := e.ensureSourceLabels(ctx)
	if err != nil {
		return err
	}
	for _, name := range labels {
		color, desc := "", ""
		if l, ok := catalog[name]; ok && l != nil {
			color, desc = l.Color, l.Description
		}
		if err := e.ensureLabel(ctx, name, color, desc); err != nil {
			return err
		}
	}
	return nil
}

func (e *metaSync) resolveIssueMilestone(ctx context.Context, ref *sdkmodel.MilestoneRef) (string, error) {
	if ref == nil {
		return "", nil
	}
	title := strings.TrimSpace(ref.Title)
	catalog, err := e.ensureSourceMilestones(ctx)
	if err != nil {
		return "", err
	}
	var srcMs sdkmodel.Milestone
	found := false
	if title != "" {
		srcMs, found = catalog.byTitle[title]
	}
	if !found && ref.Number != "" {
		if m, ok := catalog.byNumber[ref.Number]; ok {
			srcMs, found = m, true
			if title == "" {
				title = m.Title
			}
		}
	}
	if !found {
		if title == "" {
			e.noteDegraded("issue milestone reference %q unresolved on target, skipped", ref.Number)
			return "", nil
		}
		srcMs = sdkmodel.Milestone{Title: title}
	}
	key := strings.TrimSpace(srcMs.Title)
	if key == "" {
		e.noteDegraded("issue milestone reference %q has no title, skipped", ref.Number)
		return "", nil
	}
	targetNumber, err := e.mappingTargetNumber(ctx, model.MigrationObjectMilestone, key)
	if err != nil {
		return "", err
	}
	if targetNumber == "" {
		e.noteDegraded("issue milestone %q has no target mapping, skipped", key)
		return "", nil
	}
	return targetNumber, nil
}

func (e *metaSync) buildDesiredIssue(ctx context.Context, src *sdkmodel.Issue) (*sdkmodel.Issue, error) {
	if src == nil {
		return nil, errors.New("source issue is nil")
	}
	if strings.TrimSpace(src.Number) == "" {
		return nil, errors.New("source issue number is empty")
	}
	labels := append([]string(nil), src.Labels...)
	if err := e.ensureIssueLabels(ctx, labels); err != nil {
		return nil, err
	}
	milestoneNumber, err := e.resolveIssueMilestone(ctx, src.Milestone)
	if err != nil {
		return nil, err
	}
	assignees := e.mapAssignees(ctx, src.Assignees)
	state := src.State
	if state != sdkmodel.IssueStateClosed {
		state = sdkmodel.IssueStateOpen
	}
	desired := &sdkmodel.Issue{
		Number: src.Number, Title: src.Title, Body: src.Body, State: state,
		Labels: labels, Assignees: assignees,
	}
	if milestoneNumber != "" {
		title := ""
		if src.Milestone != nil {
			title = src.Milestone.Title
		}
		desired.Milestone = &sdkmodel.MilestoneRef{Number: milestoneNumber, Title: title}
	}
	return desired, nil
}

// ensureIssue 幂等创建/收敛源 Issue,返回目标 Issue 编号。
func (e *metaSync) ensureIssue(ctx context.Context, src *sdkmodel.Issue) (string, error) {
	if err := e.requireMeta(); err != nil {
		return "", err
	}
	desired, err := e.buildDesiredIssue(ctx, src)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(src.Number)
	srcFP := migration.IssueFingerprint(src)
	existing, err := e.findMapping(ctx, model.MigrationObjectIssue, key)
	if err != nil {
		return "", err
	}
	// 断点/模糊失败续迁:映射已存在但目标编号为空(pending,或上次 CreateIssue
	// 返回错误但平台侧其实已创建导致 failed)时,先收养目标侧同内容对象,绝不重复创建。
	adoptable := existing != nil && existing.TargetNumber == "" &&
		(existing.Status == model.MigrationMappingPending || existing.Status == model.MigrationMappingFailed)
	if existing != nil && existing.TargetNumber != "" {
		targetNumber, cerr := e.convergeIssue(ctx, existing, desired, srcFP)
		if cerr != nil {
			e.markMappingFailed(ctx, existing, cerr)
			return "", cerr
		}
		existing.SourceUpdatedAt = src.UpdatedAt
		if serr := e.saveConverged(ctx, existing, migration.IssueFingerprint(src)); serr != nil {
			return "", serr
		}
		return targetNumber, nil
	}
	m, err := e.beginMapping(ctx, model.MigrationObjectIssue, key)
	if err != nil {
		return "", err
	}
	if adoptable && m.TargetNumber == "" {
		claimed, cerr := e.claimedTargetSet(ctx, model.MigrationObjectIssue, m.ID)
		if cerr != nil {
			return "", cerr
		}
		tgt, ferr := e.findTargetIssueCandidate(ctx, desired, claimed)
		if ferr != nil {
			return "", ferr
		}
		if tgt != nil && strings.TrimSpace(tgt.Number) != "" {
			m.TargetNumber = tgt.Number
			// 先持久化采纳的目标编号:后续收敛失败时 markMappingFailed 仍保留
			// target_number,重试走收敛分支而不是再次创建。
			if serr := e.persistMapping(ctx, m); serr != nil {
				return "", serr
			}
			targetNumber, cerr := e.convergeIssue(ctx, m, desired, srcFP)
			if cerr != nil {
				e.markMappingFailed(ctx, m, cerr)
				return "", cerr
			}
			m.SourceUpdatedAt = src.UpdatedAt
			if serr := e.saveConverged(ctx, m, migration.IssueFingerprint(src)); serr != nil {
				return "", serr
			}
			return targetNumber, nil
		}
	}
	if m.TargetNumber != "" {
		targetNumber, cerr := e.convergeIssue(ctx, m, desired, srcFP)
		if cerr != nil {
			e.markMappingFailed(ctx, m, cerr)
			return "", cerr
		}
		m.SourceUpdatedAt = src.UpdatedAt
		if serr := e.saveConverged(ctx, m, migration.IssueFingerprint(src)); serr != nil {
			return "", serr
		}
		return targetNumber, nil
	}
	owner, repo := e.tgtOwnerRepo()
	created, cerr := e.meta.CreateIssue(ctx, e.tgtPlat, owner, repo, sdkprov.CreateIssueOptions{
		Owner: owner, Repo: repo,
		Title: desired.Title, Body: desired.Body,
		Labels: desired.Labels, Assignees: desired.Assignees,
		Milestone: milestoneNumberValue(desired.Milestone),
	})
	if cerr != nil {
		e.markMappingFailed(ctx, m, cerr)
		return "", errors.Wrapf(cerr, "create issue #%s", key)
	}
	if created == nil || strings.TrimSpace(created.Number) == "" {
		err := errors.Newf("created issue #%s has no target number", key)
		e.markMappingFailed(ctx, m, err)
		return "", err
	}
	m.TargetNumber = created.Number
	m.SourceUpdatedAt = src.UpdatedAt
	fp := migration.IssueFingerprint(src)
	// 先落目标编号:后续状态收敛失败时重跑走收敛路径,不会重复创建。
	if serr := e.saveConverged(ctx, m, fp); serr != nil {
		return "", serr
	}
	if serr := e.convergeIssueState(ctx, created.Number, created, desired.State); serr != nil {
		e.markMappingFailed(ctx, m, serr)
		return "", serr
	}
	return created.Number, nil
}

func (e *metaSync) findTargetIssueCandidate(ctx context.Context, desired *sdkmodel.Issue, claimed map[string]bool) (*sdkmodel.Issue, error) {
	owner, repo := e.tgtOwnerRepo()
	list, err := e.meta.ListIssues(ctx, e.tgtPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list target issues")
	}
	var match *sdkmodel.Issue
	count := 0
	for _, is := range list {
		if is == nil || is.IsPullRequest {
			continue
		}
		if claimed[strings.TrimSpace(is.Number)] {
			continue
		}
		if is.Title == desired.Title && is.Body == desired.Body {
			match = is
			count++
		}
	}
	if count == 1 {
		return match, nil
	}
	return nil, nil
}

func (e *metaSync) convergeIssueState(ctx context.Context, targetNumber string, cur *sdkmodel.Issue, want sdkmodel.IssueState) error {
	if want != sdkmodel.IssueStateClosed {
		want = sdkmodel.IssueStateOpen
	}
	curState := sdkmodel.IssueStateOpen
	if cur != nil && cur.State == sdkmodel.IssueStateClosed {
		curState = sdkmodel.IssueStateClosed
	}
	if curState == want {
		if cur != nil {
			cur.State = want
		}
		return nil
	}
	owner, repo := e.tgtOwnerRepo()
	var (
		updated *sdkmodel.Issue
		err     error
	)
	if want == sdkmodel.IssueStateClosed {
		updated, err = e.meta.CloseIssue(ctx, e.tgtPlat, owner, repo, targetNumber)
		if err != nil {
			return errors.Wrapf(err, "close target issue %s", targetNumber)
		}
	} else {
		updated, err = e.meta.ReopenIssue(ctx, e.tgtPlat, owner, repo, targetNumber)
		if err != nil {
			return errors.Wrapf(err, "reopen target issue %s", targetNumber)
		}
	}
	if cur != nil {
		if updated != nil && updated.State != "" {
			cur.State = updated.State
		} else {
			cur.State = want
		}
	}
	return nil
}

func (e *metaSync) convergeIssue(ctx context.Context, m *model.MigrationMapping, desired *sdkmodel.Issue, srcFP string) (string, error) {
	targetNumber := m.TargetNumber
	owner, repo := e.tgtOwnerRepo()
	cur, err := e.meta.GetIssue(ctx, e.tgtPlat, owner, repo, targetNumber)
	if err != nil {
		return targetNumber, errors.Wrapf(err, "get target issue %s", targetNumber)
	}
	diffs := []string{}
	if desired.Title != cur.Title {
		diffs = append(diffs, fmt.Sprintf("title source=%q target=%q", desired.Title, cur.Title))
	}
	if desired.Body != cur.Body {
		diffs = append(diffs, "body differs")
	}
	if !sameStringSet(desired.Labels, cur.Labels) {
		diffs = append(diffs, fmt.Sprintf("labels source=%v target=%v", desired.Labels, cur.Labels))
	}
	if !sameStringSet(desired.Assignees, cur.Assignees) {
		diffs = append(diffs, fmt.Sprintf("assignees source=%v target=%v", desired.Assignees, cur.Assignees))
	}
	if milestoneNumberValue(desired.Milestone) != milestoneNumberValue(cur.Milestone) {
		diffs = append(diffs, "milestone differs")
	}
	if cur.State != desired.State {
		diffs = append(diffs, fmt.Sprintf("state source=%q target=%q", desired.State, cur.State))
	}
	if err := e.convergeIssueState(ctx, targetNumber, cur, desired.State); err != nil {
		return targetNumber, err
	}
	opts := sdkprov.UpdateIssueOptions{}
	changed := false
	if desired.Title != cur.Title {
		opts.Title = desired.Title
		changed = true
	}
	if desired.Body != cur.Body {
		body := desired.Body
		opts.BodyPatch = &body
		changed = true
	}
	if !sameStringSet(desired.Labels, cur.Labels) {
		labels := make([]string, len(desired.Labels))
		copy(labels, desired.Labels)
		opts.LabelsPatch = &labels
		changed = true
	}
	if !sameStringSet(desired.Assignees, cur.Assignees) {
		assignees := make([]string, len(desired.Assignees))
		copy(assignees, desired.Assignees)
		opts.AssigneesPatch = &assignees
		changed = true
	}
	desMs := milestoneNumberValue(desired.Milestone)
	curMs := milestoneNumberValue(cur.Milestone)
	if desMs != curMs {
		ms := desMs
		opts.MilestonePatch = &ms
		changed = true
	}
	if len(diffs) > 0 {
		e.noteTargetDrift(model.MigrationObjectIssue, m.SourceNumber, m, srcFP, diffs)
	}
	if changed {
		if _, uerr := e.meta.UpdateIssue(ctx, e.tgtPlat, owner, repo, targetNumber, opts); uerr != nil {
			return targetNumber, errors.Wrapf(uerr, "update target issue %s", targetNumber)
		}
	}
	return targetNumber, nil
}

// --- Issue comment ensure ---

func (e *metaSync) ensureIssueComment(ctx context.Context, targetIssueNumber string, c *sdkmodel.IssueComment) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	if c == nil || c.System {
		return nil
	}
	key := strconv.FormatInt(c.ID, 10)
	if c.ID == 0 {
		return errors.New("source issue comment id is empty")
	}
	owner, repo := e.tgtOwnerRepo()
	existing, err := e.findMapping(ctx, model.MigrationObjectIssueComment, key)
	if err != nil {
		return err
	}
	// 断点/模糊失败续迁:映射已存在但目标编号为空(pending 或 CreateIssueComment
	// 返回错误但平台侧已创建导致 failed)时,先收养目标侧同正文评论,绝不重复创建。
	adoptable := existing != nil && existing.TargetNumber == "" &&
		(existing.Status == model.MigrationMappingPending || existing.Status == model.MigrationMappingFailed)
	if existing != nil && existing.TargetNumber != "" {
		handled, cerr := e.convergeIssueComment(ctx, existing, targetIssueNumber, c)
		if cerr != nil {
			e.markMappingFailed(ctx, existing, cerr)
			return cerr
		}
		if handled {
			return nil
		}
		// 目标评论已不存在:清空编号重置 pending 后重建。
		existing.TargetNumber = ""
		existing.Status = model.MigrationMappingPending
		existing.LastError = ""
		existing.MigratedAt = nil
		if serr := e.persistMapping(ctx, existing); serr != nil {
			return serr
		}
	}
	m, err := e.beginMapping(ctx, model.MigrationObjectIssueComment, key)
	if err != nil {
		return err
	}
	if adoptable && m.TargetNumber == "" {
		comments, lerr := e.meta.ListIssueComments(ctx, e.tgtPlat, owner, repo, targetIssueNumber)
		if lerr != nil {
			return errors.Wrap(lerr, "list target issue comments")
		}
		claimed, cerr := e.claimedTargetSet(ctx, model.MigrationObjectIssueComment, m.ID)
		if cerr != nil {
			return cerr
		}
		candidates := make([]*sdkmodel.IssueComment, 0, len(comments))
		for _, tc := range comments {
			if tc == nil || tc.ID == 0 || claimed[strconv.FormatInt(tc.ID, 10)] {
				continue
			}
			candidates = append(candidates, tc)
		}
		if match := findTargetCommentCandidate(candidates, c); match != nil && match.ID != 0 {
			m.TargetNumber = strconv.FormatInt(match.ID, 10)
			m.SourceUpdatedAt = c.UpdatedAt
			return e.saveConverged(ctx, m, migration.IssueCommentFingerprint(c))
		}
	}
	if m.TargetNumber != "" {
		handled, cerr := e.convergeIssueComment(ctx, m, targetIssueNumber, c)
		if cerr != nil {
			e.markMappingFailed(ctx, m, cerr)
			return cerr
		}
		if handled {
			return nil
		}
	}
	created, cerr := e.meta.CreateIssueComment(ctx, e.tgtPlat, owner, repo, targetIssueNumber, c.Body)
	if cerr != nil {
		e.markMappingFailed(ctx, m, cerr)
		return errors.Wrapf(cerr, "create issue comment %s", key)
	}
	if created == nil || created.ID == 0 {
		err := errors.Newf("created issue comment %s has no target id", key)
		e.markMappingFailed(ctx, m, err)
		return err
	}
	m.TargetNumber = strconv.FormatInt(created.ID, 10)
	m.SourceUpdatedAt = c.UpdatedAt
	return e.saveConverged(ctx, m, migration.IssueCommentFingerprint(c))
}

// findTargetCommentCandidate 在目标评论中查找源评论的收养候选:
// 先按正文唯一匹配;同正文多条时再用作者用户名消歧。System 评论不参与。
func findTargetCommentCandidate(comments []*sdkmodel.IssueComment, src *sdkmodel.IssueComment) *sdkmodel.IssueComment {
	var matches []*sdkmodel.IssueComment
	for _, tc := range comments {
		if tc == nil || tc.System {
			continue
		}
		if tc.Body == src.Body {
			matches = append(matches, tc)
		}
	}
	if len(matches) == 1 {
		return matches[0]
	}
	if len(matches) > 1 && src.Author != nil && strings.TrimSpace(src.Author.Username) != "" {
		srcAuthor := strings.TrimSpace(src.Author.Username)
		var byAuthor []*sdkmodel.IssueComment
		for _, tc := range matches {
			if tc.Author != nil && strings.EqualFold(strings.TrimSpace(tc.Author.Username), srcAuthor) {
				byAuthor = append(byAuthor, tc)
			}
		}
		if len(byAuthor) == 1 {
			return byAuthor[0]
		}
	}
	return nil
}

// convergeIssueComment 收敛已映射评论。返回 handled=false 表示目标评论不存在(调用方重建)。
func (e *metaSync) convergeIssueComment(ctx context.Context, m *model.MigrationMapping, targetIssueNumber string, c *sdkmodel.IssueComment) (bool, error) {
	targetID, err := strconv.ParseInt(m.TargetNumber, 10, 64)
	if err != nil {
		return true, errors.Newf("invalid target comment id %q", m.TargetNumber)
	}
	owner, repo := e.tgtOwnerRepo()
	comments, err := e.meta.ListIssueComments(ctx, e.tgtPlat, owner, repo, targetIssueNumber)
	if err != nil {
		return true, errors.Wrap(err, "list target issue comments")
	}
	var target *sdkmodel.IssueComment
	for _, tc := range comments {
		if tc != nil && tc.ID == targetID {
			target = tc
			break
		}
	}
	if target == nil {
		return false, nil
	}
	srcFP := migration.IssueCommentFingerprint(c)
	if target.Body != c.Body {
		e.noteTargetDrift(model.MigrationObjectIssueComment, m.SourceNumber, m, srcFP,
			[]string{"body differs"})
		if _, uerr := e.meta.UpdateIssueComment(ctx, e.tgtPlat, owner, repo, targetIssueNumber, targetID, c.Body); uerr != nil {
			return true, errors.Wrapf(uerr, "update issue comment %d", targetID)
		}
	}
	m.SourceUpdatedAt = c.UpdatedAt
	if serr := e.saveConverged(ctx, m, srcFP); serr != nil {
		return true, serr
	}
	return true, nil
}

// --- 种子入口(按对象类别) ---

func (e *metaSync) seedLabels(ctx context.Context) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	owner, repo := e.srcOwnerRepo()
	labels, err := e.meta.ListLabels(ctx, e.srcPlat, owner, repo)
	if err != nil {
		return errors.Wrap(err, "list source labels")
	}
	sorted := make([]*sdkmodel.Label, 0, len(labels))
	for _, l := range labels {
		if l != nil && strings.TrimSpace(l.Name) != "" {
			sorted = append(sorted, l)
		}
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	for _, l := range sorted {
		if err := e.ensureLabel(ctx, l.Name, l.Color, l.Description); err != nil {
			return err
		}
	}
	return nil
}

func (e *metaSync) seedMilestones(ctx context.Context) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	owner, repo := e.srcOwnerRepo()
	list, err := e.meta.ListMilestones(ctx, e.srcPlat, owner, repo)
	if err != nil {
		return errors.Wrap(err, "list source milestones")
	}
	sorted := make([]sdkmodel.Milestone, 0, len(list))
	for _, m := range list {
		if strings.TrimSpace(m.Title) != "" {
			sorted = append(sorted, m)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Title != sorted[j].Title {
			return sorted[i].Title < sorted[j].Title
		}
		return sorted[i].Number < sorted[j].Number
	})
	for _, m := range sorted {
		if err := e.ensureMilestone(ctx, m, ""); err != nil {
			return err
		}
	}
	return nil
}

func metaIIDLess(a, b string) bool {
	ai, aErr := strconv.ParseInt(strings.TrimSpace(a), 10, 64)
	bi, bErr := strconv.ParseInt(strings.TrimSpace(b), 10, 64)
	if aErr == nil && bErr == nil {
		if ai != bi {
			return ai < bi
		}
		return a < b
	}
	if aErr == nil {
		return true
	}
	if bErr == nil {
		return false
	}
	return a < b
}

// seedWorkItem 交错种子时的单个工作项(issue 或 change request)。
type seedWorkItem struct {
	number string
	issue  *sdkmodel.Issue
	cr     *sdkmodel.ChangeRequest
}

// seedIssuesAndCRs 按源编号(IID)升序交错创建/收敛 issue 与 change request,
// 尽量保持目标侧编号顺序;仅请求单一类型时只排对应列表。
func (e *metaSync) seedIssuesAndCRs(ctx context.Context, needIssues, needPRs, needIssueComments, needCRComments bool) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	if !needIssues && !needPRs {
		return nil
	}
	owner, repo := e.srcOwnerRepo()
	items := make([]seedWorkItem, 0)
	if needIssues {
		issues, err := e.meta.ListIssues(ctx, e.srcPlat, owner, repo)
		if err != nil {
			return errors.Wrap(err, "list source issues")
		}
		for _, is := range issues {
			if is == nil || is.IsPullRequest || strings.TrimSpace(is.Number) == "" {
				continue
			}
			items = append(items, seedWorkItem{number: is.Number, issue: is})
		}
	}
	if needPRs {
		crs, err := e.meta.ListCRs(ctx, e.srcPlat, owner, repo)
		if err != nil {
			return errors.Wrap(err, "list source change requests")
		}
		for _, cr := range crs {
			if cr == nil || strings.TrimSpace(cr.Number) == "" {
				continue
			}
			items = append(items, seedWorkItem{number: cr.Number, cr: cr})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.number != b.number {
			if metaIIDLess(a.number, b.number) {
				return true
			}
			if metaIIDLess(b.number, a.number) {
				return false
			}
		}
		if (a.issue != nil) != (b.issue != nil) {
			return a.issue != nil
		}
		return false
	})
	for _, it := range items {
		if it.issue != nil {
			targetNumber, err := e.ensureIssue(ctx, it.issue)
			if err != nil {
				return err
			}
			if !needIssueComments {
				continue
			}
			if err := e.seedIssueCommentsFor(ctx, it.issue.Number, targetNumber); err != nil {
				return err
			}
			continue
		}
		targetNumber, err := e.ensureCR(ctx, it.cr)
		if err != nil {
			return err
		}
		if !needCRComments {
			continue
		}
		if err := e.seedCRComments(ctx, it.cr.Number, targetNumber); err != nil {
			return err
		}
	}
	return nil
}

func (e *metaSync) seedIssueCommentsFor(ctx context.Context, srcIssueNumber, targetIssueNumber string) error {
	owner, repo := e.srcOwnerRepo()
	comments, err := e.meta.ListIssueComments(ctx, e.srcPlat, owner, repo, srcIssueNumber)
	if err != nil {
		return errors.Wrapf(err, "list source comments for issue #%s", srcIssueNumber)
	}
	sorted := make([]*sdkmodel.IssueComment, 0, len(comments))
	for _, c := range comments {
		if c != nil && !c.System {
			sorted = append(sorted, c)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	for _, c := range sorted {
		if err := e.ensureIssueComment(ctx, targetIssueNumber, c); err != nil {
			return err
		}
	}
	return nil
}

// --- Change request ensure ---

func (e *metaSync) ensureCR(ctx context.Context, src *sdkmodel.ChangeRequest) (string, error) {
	if err := e.requireMeta(); err != nil {
		return "", err
	}
	if src == nil {
		return "", errors.New("source change request is nil")
	}
	key := strings.TrimSpace(src.Number)
	if key == "" {
		return "", errors.New("source change request number is empty")
	}
	if src.Draft {
		e.noteDegraded("change request !%s is draft; mirrored as non-draft", key)
	}
	if err := e.ensureIssueLabels(ctx, src.Labels); err != nil {
		return "", err
	}
	existing, err := e.findMapping(ctx, model.MigrationObjectPR, key)
	if err != nil {
		return "", err
	}
	// 断点/模糊失败续迁:映射已存在但目标编号为空(pending,或上次 CreateCR
	// 返回错误但平台侧其实已创建导致 failed)时,先收养目标侧同分支+标题对象,绝不重复创建。
	adoptable := existing != nil && existing.TargetNumber == "" &&
		(existing.Status == model.MigrationMappingPending || existing.Status == model.MigrationMappingFailed)
	if existing != nil && existing.TargetNumber != "" {
		targetNumber, cerr := e.convergeCR(ctx, existing, src)
		if cerr != nil {
			e.markMappingFailed(ctx, existing, cerr)
			return "", cerr
		}
		existing.SourceUpdatedAt = src.UpdatedAt
		if serr := e.saveConverged(ctx, existing, migration.CRFingerprint(src)); serr != nil {
			return "", serr
		}
		return targetNumber, nil
	}
	m, err := e.beginMapping(ctx, model.MigrationObjectPR, key)
	if err != nil {
		return "", err
	}
	// 合并/关闭的 MR 可能已删除 source branch(GitLab CreateMergeRequest 需要该分支存在)。
	// 不为此类 MR 让整个 prepare 永久失败:记录 iid_mismatch 降级并留下 failed 映射,
	// prepare 可继续进入 dual_write,由 Parity 的 mapping/iid 门禁显式阻塞 cutover。
	if missing, berr := e.crSourceBranchMissing(ctx, src); berr != nil {
		return "", berr
	} else if missing {
		e.noteDegraded("change request !%s iid_mismatch: source branch %s is missing", key, src.SourceBranch)
		e.markMappingFailed(ctx, m, errors.Newf("iid_mismatch: source branch %s missing", src.SourceBranch))
		return "", nil
	}
	if adoptable && m.TargetNumber == "" {
		claimed, cerr := e.claimedTargetSet(ctx, model.MigrationObjectPR, m.ID)
		if cerr != nil {
			return "", cerr
		}
		tgt, ferr := e.findTargetCRCandidate(ctx, src, claimed)
		if ferr != nil {
			return "", ferr
		}
		if tgt != nil && strings.TrimSpace(tgt.Number) != "" {
			m.TargetNumber = tgt.Number
			// 先持久化采纳的目标编号:后续收敛失败时 markMappingFailed 仍保留
			// target_number,重试走收敛分支而不是再次创建。
			if serr := e.persistMapping(ctx, m); serr != nil {
				return "", serr
			}
			targetNumber, cerr := e.convergeCR(ctx, m, src)
			if cerr != nil {
				e.markMappingFailed(ctx, m, cerr)
				return "", cerr
			}
			m.SourceUpdatedAt = src.UpdatedAt
			if serr := e.saveConverged(ctx, m, migration.CRFingerprint(src)); serr != nil {
				return "", serr
			}
			return targetNumber, nil
		}
	}
	if m.TargetNumber != "" {
		targetNumber, cerr := e.convergeCR(ctx, m, src)
		if cerr != nil {
			e.markMappingFailed(ctx, m, cerr)
			return "", cerr
		}
		m.SourceUpdatedAt = src.UpdatedAt
		if serr := e.saveConverged(ctx, m, migration.CRFingerprint(src)); serr != nil {
			return "", serr
		}
		return targetNumber, nil
	}
	owner, repo := e.tgtOwnerRepo()
	labels := append([]string(nil), src.Labels...)
	// 不向目标传 Draft=true:部分平台创建面无草稿参数(SDK ErrDraftNotSupported),
	// 源草稿状态已记录为 degraded 警告,目标按普通 MR 创建。
	created, cerr := e.meta.CreateCR(ctx, e.tgtPlat, owner, repo, sdkprov.CreateCROptions{
		Owner: owner, Repo: repo,
		Title: src.Title, Description: src.Description,
		SourceBranch: src.SourceBranch, TargetBranch: src.TargetBranch,
		Labels: labels, Draft: false,
	})
	if cerr != nil {
		e.markMappingFailed(ctx, m, cerr)
		return "", errors.Wrapf(cerr, "create change request !%s", key)
	}
	if created == nil || strings.TrimSpace(created.Number) == "" {
		err := errors.Newf("created change request !%s has no target number", key)
		e.markMappingFailed(ctx, m, err)
		return "", err
	}
	m.TargetNumber = created.Number
	m.SourceUpdatedAt = src.UpdatedAt
	fp := migration.CRFingerprint(src)
	// 先落目标编号与收敛指纹:后续状态收敛失败重跑走收敛分支,不重复创建。
	if serr := e.saveConverged(ctx, m, fp); serr != nil {
		return "", serr
	}
	if serr := e.convergeCRState(ctx, created.Number, created, migration.NormalizeCRStateForTarget(src.State)); serr != nil {
		e.markMappingFailed(ctx, m, serr)
		return "", serr
	}
	if serr := e.ensureMergedMirrorNote(ctx, created.Number, src); serr != nil {
		e.markMappingFailed(ctx, m, serr)
		return "", serr
	}
	return created.Number, nil
}

// crSourceBranchMissing 判断已合并/关闭的源 MR 的 source branch 是否已不存在
// (源仓为空/无分支信息时保守返回 false,避免把无法判定误判为缺失)。
func (e *metaSync) crSourceBranchMissing(ctx context.Context, src *sdkmodel.ChangeRequest) (bool, error) {
	if e.svc == nil || e.svc.migPlatform == nil || e.srcPlat == nil || src == nil {
		return false, nil
	}
	if src.State != sdkmodel.CRStateMerged && src.State != sdkmodel.CRStateClosed {
		return false, nil
	}
	branch := strings.TrimSpace(src.SourceBranch)
	if branch == "" {
		return false, nil
	}
	owner, repo := e.srcOwnerRepo()
	branches, err := e.svc.migPlatform.ListBranches(ctx, e.srcPlat, owner, repo)
	if err != nil {
		return false, errors.Wrap(err, "list source branches for CR")
	}
	if len(branches) == 0 {
		return false, nil
	}
	for _, b := range branches {
		if b != nil && strings.TrimSpace(b.Name) == branch {
			return false, nil
		}
	}
	return true, nil
}

// findTargetCRCandidate 在目标 CR 中查找收养候选:源/目标分支与标题同时唯一匹配,
// 且目标编号未被其它映射占用。
func (e *metaSync) findTargetCRCandidate(ctx context.Context, src *sdkmodel.ChangeRequest, claimed map[string]bool) (*sdkmodel.ChangeRequest, error) {
	owner, repo := e.tgtOwnerRepo()
	list, err := e.meta.ListCRs(ctx, e.tgtPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list target change requests")
	}
	var match *sdkmodel.ChangeRequest
	count := 0
	for _, cr := range list {
		if cr == nil || strings.TrimSpace(cr.Number) == "" {
			continue
		}
		if claimed[strings.TrimSpace(cr.Number)] {
			continue
		}
		if cr.SourceBranch == src.SourceBranch && cr.TargetBranch == src.TargetBranch && cr.Title == src.Title {
			match = cr
			count++
		}
	}
	if count == 1 {
		return match, nil
	}
	return nil, nil
}

func (e *metaSync) convergeCR(ctx context.Context, m *model.MigrationMapping, src *sdkmodel.ChangeRequest) (string, error) {
	targetNumber := m.TargetNumber
	owner, repo := e.tgtOwnerRepo()
	cur, err := e.meta.GetCR(ctx, e.tgtPlat, owner, repo, targetNumber)
	if err != nil {
		return targetNumber, errors.Wrapf(err, "get target change request %s", targetNumber)
	}
	srcFP := migration.CRFingerprint(src)
	wantState := migration.NormalizeCRStateForTarget(src.State)
	var diffs []string
	if src.Title != cur.Title {
		diffs = append(diffs, fmt.Sprintf("title source=%q target=%q", src.Title, cur.Title))
	}
	if src.Description != cur.Description {
		diffs = append(diffs, "description differs")
	}
	if src.TargetBranch != "" && src.TargetBranch != cur.TargetBranch {
		diffs = append(diffs, fmt.Sprintf("target_branch source=%q target=%q", src.TargetBranch, cur.TargetBranch))
	}
	if cur.State != wantState {
		diffs = append(diffs, fmt.Sprintf("state source=%q target=%q", wantState, cur.State))
	}
	if !sameStringSet(src.Labels, cur.Labels) {
		diffs = append(diffs, fmt.Sprintf("labels source=%v target=%v", src.Labels, cur.Labels))
	}
	if err := e.convergeCRState(ctx, targetNumber, cur, wantState); err != nil {
		return targetNumber, err
	}
	opts := sdkprov.UpdateCROptions{}
	changed := false
	if src.Title != cur.Title {
		opts.Title = src.Title
		changed = true
	}
	if src.Description != cur.Description {
		d := src.Description
		opts.DescriptionPatch = &d
		changed = true
	}
	if src.TargetBranch != "" && src.TargetBranch != cur.TargetBranch {
		opts.TargetBranch = src.TargetBranch
		changed = true
	}
	if len(diffs) > 0 {
		e.noteTargetDrift(model.MigrationObjectPR, m.SourceNumber, m, srcFP, diffs)
	}
	if changed {
		if _, uerr := e.meta.UpdateCR(ctx, e.tgtPlat, owner, repo, targetNumber, opts); uerr != nil {
			return targetNumber, errors.Wrapf(uerr, "update target change request %s", targetNumber)
		}
	}
	if !sameStringSet(src.Labels, cur.Labels) {
		labels := append([]string(nil), src.Labels...)
		if lerr := e.meta.UpdateCRLabels(ctx, e.tgtPlat, owner, repo, targetNumber, labels); lerr != nil {
			return targetNumber, errors.Wrapf(lerr, "update target change request %s labels", targetNumber)
		}
	}
	if serr := e.ensureMergedMirrorNote(ctx, targetNumber, src); serr != nil {
		return targetNumber, serr
	}
	return targetNumber, nil
}

func (e *metaSync) convergeCRState(ctx context.Context, targetNumber string, cur *sdkmodel.ChangeRequest, want sdkmodel.CRState) error {
	want = migration.NormalizeCRStateForTarget(want)
	if want == "" {
		want = sdkmodel.CRStateOpened
	}
	curState := sdkmodel.CRStateOpened
	if cur != nil {
		curState = migration.NormalizeCRStateForTarget(cur.State)
		if curState == "" {
			curState = sdkmodel.CRStateOpened
		}
	}
	if curState == want {
		if cur != nil {
			cur.State = want
		}
		return nil
	}
	owner, repo := e.tgtOwnerRepo()
	var (
		updated *sdkmodel.ChangeRequest
		err     error
	)
	if want == sdkmodel.CRStateClosed {
		updated, err = e.meta.CloseCR(ctx, e.tgtPlat, owner, repo, targetNumber)
		if err != nil {
			return errors.Wrapf(err, "close target change request %s", targetNumber)
		}
	} else {
		updated, err = e.meta.ReopenCR(ctx, e.tgtPlat, owner, repo, targetNumber)
		if err != nil {
			return errors.Wrapf(err, "reopen target change request %s", targetNumber)
		}
	}
	if cur != nil {
		if updated != nil && updated.State != "" {
			cur.State = updated.State
		} else {
			cur.State = want
		}
	}
	return nil
}

// mergedMirrorNoteBody 源已合并 MR 在目标侧补的合并说明正文(幂等判据,
// 也供 parity 把该生成备注排除在「目标多出备注」之外)。
func mergedMirrorNoteBody(src *sdkmodel.ChangeRequest) string {
	if src == nil {
		return ""
	}
	srcNumber := strings.TrimSpace(src.Number)
	body := fmt.Sprintf("Mirrored from source merged MR !%s", srcNumber)
	if sha := strings.TrimSpace(src.HeadSHA); sha != "" {
		body = fmt.Sprintf("Mirrored from source merged MR !%s (%s)", srcNumber, sha)
	}
	return body
}

// ensureMergedMirrorNote 为源已合并 MR 在目标 MR 上补一条合并说明(幂等:
// 目标已有同正文备注时跳过,绝不重复追加)。
func (e *metaSync) ensureMergedMirrorNote(ctx context.Context, targetNumber string, src *sdkmodel.ChangeRequest) error {
	if src == nil || src.State != sdkmodel.CRStateMerged {
		return nil
	}
	srcNumber := strings.TrimSpace(src.Number)
	body := mergedMirrorNoteBody(src)
	owner, repo := e.tgtOwnerRepo()
	notes, err := e.meta.ListCRNotes(ctx, e.tgtPlat, owner, repo, targetNumber)
	if err != nil {
		return errors.Wrap(err, "list target change request notes")
	}
	for _, n := range notes {
		if n != nil && !n.System && n.Body == body {
			return nil
		}
	}
	if _, cerr := e.meta.CreateCRNote(ctx, e.tgtPlat, owner, repo, targetNumber, body); cerr != nil {
		return errors.Wrapf(cerr, "create merged mirror note on change request !%s", srcNumber)
	}
	return nil
}

// --- Change request notes ensure ---

func (e *metaSync) seedCRComments(ctx context.Context, srcCRNumber, targetCRNumber string) error {
	owner, repo := e.srcOwnerRepo()
	notes, err := e.meta.ListCRNotes(ctx, e.srcPlat, owner, repo, srcCRNumber)
	if err != nil {
		return errors.Wrapf(err, "list source notes for change request !%s", srcCRNumber)
	}
	sorted := make([]*sdkmodel.IssueComment, 0, len(notes))
	for _, n := range notes {
		if n != nil && !n.System {
			sorted = append(sorted, n)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	for _, n := range sorted {
		if err := e.ensureCRComment(ctx, targetCRNumber, n); err != nil {
			return err
		}
	}
	return nil
}

func (e *metaSync) ensureCRComment(ctx context.Context, targetCRNumber string, c *sdkmodel.IssueComment) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	if c == nil || c.System {
		return nil
	}
	if c.ID == 0 {
		return errors.New("source change request note id is empty")
	}
	key := strconv.FormatInt(c.ID, 10)
	owner, repo := e.tgtOwnerRepo()
	existing, err := e.findMapping(ctx, model.MigrationObjectCRComment, key)
	if err != nil {
		return err
	}
	// 断点/模糊失败续迁:映射已存在但目标编号为空(pending 或 CreateCRNote
	// 返回错误但平台侧已创建导致 failed)时,先收养目标侧同正文备注,绝不重复创建。
	adoptable := existing != nil && existing.TargetNumber == "" &&
		(existing.Status == model.MigrationMappingPending || existing.Status == model.MigrationMappingFailed)
	if existing != nil && existing.TargetNumber != "" {
		handled, cerr := e.convergeCRComment(ctx, existing, targetCRNumber, c)
		if cerr != nil {
			e.markMappingFailed(ctx, existing, cerr)
			return cerr
		}
		if handled {
			return nil
		}
		// 目标备注已不存在:清空编号重置 pending 并持久化,重建失败时不会残留旧编号。
		existing.TargetNumber = ""
		existing.Status = model.MigrationMappingPending
		existing.LastError = ""
		existing.MigratedAt = nil
		if serr := e.persistMapping(ctx, existing); serr != nil {
			return serr
		}
	}
	m, err := e.beginMapping(ctx, model.MigrationObjectCRComment, key)
	if err != nil {
		return err
	}
	if adoptable && m.TargetNumber == "" {
		notes, lerr := e.meta.ListCRNotes(ctx, e.tgtPlat, owner, repo, targetCRNumber)
		if lerr != nil {
			return errors.Wrap(lerr, "list target change request notes")
		}
		if match := findTargetCommentCandidate(notes, c); match != nil && match.ID != 0 {
			m.TargetNumber = strconv.FormatInt(match.ID, 10)
			m.SourceUpdatedAt = c.UpdatedAt
			return e.saveConverged(ctx, m, migration.CRCommentFingerprint(c))
		}
	}
	if m.TargetNumber != "" {
		handled, cerr := e.convergeCRComment(ctx, m, targetCRNumber, c)
		if cerr != nil {
			e.markMappingFailed(ctx, m, cerr)
			return cerr
		}
		if handled {
			return nil
		}
	}
	noteID, cerr := e.meta.CreateCRNote(ctx, e.tgtPlat, owner, repo, targetCRNumber, c.Body)
	if cerr != nil {
		e.markMappingFailed(ctx, m, cerr)
		return errors.Wrapf(cerr, "create change request note %s", key)
	}
	noteID = strings.TrimSpace(noteID)
	if noteID == "" {
		err := errors.Newf("created change request note %s has no target id", key)
		e.markMappingFailed(ctx, m, err)
		return err
	}
	m.TargetNumber = noteID
	m.SourceUpdatedAt = c.UpdatedAt
	return e.saveConverged(ctx, m, migration.CRCommentFingerprint(c))
}

// convergeCRComment 收敛已映射的 CR 备注;返回 handled=false 表示目标备注不存在(调用方重建)。
func (e *metaSync) convergeCRComment(ctx context.Context, m *model.MigrationMapping, targetCRNumber string, c *sdkmodel.IssueComment) (bool, error) {
	owner, repo := e.tgtOwnerRepo()
	notes, err := e.meta.ListCRNotes(ctx, e.tgtPlat, owner, repo, targetCRNumber)
	if err != nil {
		return true, errors.Wrap(err, "list target change request notes")
	}
	var target *sdkmodel.IssueComment
	for _, n := range notes {
		if n != nil && strconv.FormatInt(n.ID, 10) == m.TargetNumber {
			target = n
			break
		}
	}
	if target == nil {
		return false, nil
	}
	srcFP := migration.CRCommentFingerprint(c)
	if target.Body != c.Body {
		e.noteTargetDrift(model.MigrationObjectCRComment, m.SourceNumber, m, srcFP,
			[]string{"body differs"})
		if _, uerr := e.meta.UpdateCRNote(ctx, e.tgtPlat, owner, repo, targetCRNumber, m.TargetNumber, c.Body); uerr != nil {
			return true, errors.Wrapf(uerr, "update change request note %s", m.TargetNumber)
		}
	}
	m.SourceUpdatedAt = c.UpdatedAt
	if serr := e.saveConverged(ctx, m, srcFP); serr != nil {
		return true, serr
	}
	return true, nil
}

// --- Release ensure ---

func (e *metaSync) seedReleases(ctx context.Context) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	owner, repo := e.srcOwnerRepo()
	list, err := e.meta.ListReleases(ctx, e.srcPlat, owner, repo)
	if err != nil {
		return errors.Wrap(err, "list source releases")
	}
	filtered := make([]*sdkmodel.ReleaseInfo, 0, len(list))
	for _, r := range list {
		if r == nil || strings.TrimSpace(r.TagName) == "" {
			continue
		}
		filtered = append(filtered, r)
	}
	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].TagName < filtered[j].TagName })
	for _, src := range filtered {
		if err := e.ensureRelease(ctx, src); err != nil {
			return err
		}
	}
	return nil
}

func (e *metaSync) ensureRelease(ctx context.Context, src *sdkmodel.ReleaseInfo) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	if src == nil {
		return nil
	}
	key := strings.TrimSpace(src.TagName)
	if key == "" {
		return nil
	}
	if len(src.Assets) > 0 {
		e.noteDegraded("release assets not replicated: %s (%d assets)", key, len(src.Assets))
	}
	m, err := e.beginMapping(ctx, model.MigrationObjectRelease, key)
	if err != nil {
		return err
	}
	owner, repo := e.tgtOwnerRepo()
	cur, gerr := e.meta.GetReleaseByTag(ctx, e.tgtPlat, owner, repo, key)
	if gerr != nil && !errors.Is(gerr, sdkprov.ErrNotFound) {
		e.markMappingFailed(ctx, m, gerr)
		return errors.Wrapf(gerr, "get target release %s", key)
	}
	srcFP := migration.ReleaseFingerprint(src)
	if gerr == nil && cur != nil {
		opts := sdkprov.UpdateReleaseOptions{}
		changed := false
		var diffs []string
		if cur.Title != src.Title {
			t := src.Title
			opts.Name = &t
			changed = true
			diffs = append(diffs, fmt.Sprintf("title source=%q target=%q", src.Title, cur.Title))
		}
		if cur.Body != src.Body {
			b := src.Body
			opts.Body = &b
			changed = true
			diffs = append(diffs, "body differs")
		}
		if cur.Draft != src.Draft {
			d := src.Draft
			opts.Draft = &d
			changed = true
			diffs = append(diffs, "draft differs")
		}
		if cur.Prerelease != src.Prerelease {
			p := src.Prerelease
			opts.Prerelease = &p
			changed = true
			diffs = append(diffs, "prerelease differs")
		}
		if changed {
			e.noteTargetDrift(model.MigrationObjectRelease, key, m, srcFP, diffs)
			if _, uerr := e.meta.UpdateRelease(ctx, e.tgtPlat, owner, repo, key, opts); uerr != nil {
				e.markMappingFailed(ctx, m, uerr)
				return errors.Wrapf(uerr, "update release %s", key)
			}
		}
		m.TargetNumber = key
		return e.saveConverged(ctx, m, srcFP)
	}
	created, cerr := e.meta.CreateRelease(ctx, e.tgtPlat, owner, repo, sdkprov.CreateReleaseOptions{
		TagName: key, Title: src.Title, Body: src.Body, Draft: src.Draft, Prerelease: src.Prerelease,
	})
	if cerr != nil {
		e.markMappingFailed(ctx, m, cerr)
		return errors.Wrapf(cerr, "create release %s", key)
	}
	targetTag := key
	if created != nil && strings.TrimSpace(created.TagName) != "" {
		targetTag = created.TagName
	}
	m.TargetNumber = targetTag
	return e.saveConverged(ctx, m, srcFP)
}

// --- Repository settings ensure ---

func (e *metaSync) seedSettings(ctx context.Context) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	srcOwner, srcRepo := e.srcOwnerRepo()
	tgtOwner, tgtRepo := e.tgtOwnerRepo()
	src, err := e.meta.GetRepo(ctx, e.srcPlat, srcOwner, srcRepo)
	if err != nil {
		return errors.Wrap(err, "get source repo settings")
	}
	tgt, err := e.meta.GetRepo(ctx, e.tgtPlat, tgtOwner, tgtRepo)
	if err != nil {
		return errors.Wrap(err, "get target repo settings")
	}
	if src == nil || tgt == nil {
		return errors.New("repository settings unavailable for comparison")
	}
	opts := sdkprov.UpdateRepoOptions{}
	changed := false
	if src.Description != tgt.Description {
		if src.Description == "" {
			e.noteDegraded("target repository description cannot be cleared")
		} else {
			opts.Description = src.Description
			changed = true
		}
	}
	if src.DefaultBranch != "" && src.DefaultBranch != tgt.DefaultBranch {
		opts.DefaultBranch = src.DefaultBranch
		changed = true
	}
	if src.Private != tgt.Private {
		p := src.Private
		opts.Private = &p
		changed = true
	}
	if !changed {
		return nil
	}
	if _, uerr := e.meta.UpdateRepo(ctx, e.tgtPlat, tgtOwner, tgtRepo, opts); uerr != nil {
		return errors.Wrap(uerr, "update target repo settings")
	}
	return nil
}

// --- Branch protections ensure ---

func branchProtectionKey(bp *sdkmodel.BranchProtection) string {
	if bp == nil {
		return ""
	}
	if bp.RuleName != "" {
		return bp.RuleName
	}
	return bp.BranchName
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	b := *v
	return &b
}

func boolPtrEqual(a, b *bool) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func copyStrings(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func branchProtectionCreateOptions(src *sdkmodel.BranchProtection) sdkprov.CreateBranchProtectionOptions {
	return sdkprov.CreateBranchProtectionOptions{
		BranchName:               src.BranchName,
		RuleName:                 src.RuleName,
		RequiredApprovingReviews: src.RequiredApprovingReviews,
		RequiredStatusChecks:     src.RequiredStatusChecks,
		AllowForcePushes:         src.AllowForcePushes,
		AllowDeletions:           src.AllowDeletions,
		Contexts:                 copyStrings(src.Contexts),
		RequireCodeOwnerReviews:  cloneBoolPtr(src.RequireCodeOwnerReviews),
		EnforceAdmins:            cloneBoolPtr(src.EnforceAdmins),
		EnablePush:               src.EnablePush,
		EnablePushWhitelist:      src.EnablePushWhitelist,
		PushWhitelistUsernames:   copyStrings(src.PushWhitelistUsernames),
		PushWhitelistTeams:       copyStrings(src.PushWhitelistTeams),
		PushWhitelistDeployKeys:  src.PushWhitelistDeployKeys,
		RequireSignedCommits:     src.RequireSignedCommits,
		ProtectedFilePatterns:    src.ProtectedFilePatterns,
	}
}

// branchProtectionUpdateOptions 按字段差异构造指针更新选项;返回 changed=false
// 表示指纹差异不在目标可表达字段内(仅记 degraded,不发空更新)。
func (e *metaSync) branchProtectionUpdateOptions(src, cur *sdkmodel.BranchProtection, key string) (sdkprov.UpdateBranchProtectionOptions, bool) {
	opts := sdkprov.UpdateBranchProtectionOptions{}
	changed := false
	if src.RequiredApprovingReviews != cur.RequiredApprovingReviews {
		v := src.RequiredApprovingReviews
		opts.RequiredApprovingReviews = &v
		changed = true
	}
	if src.RequiredStatusChecks != cur.RequiredStatusChecks {
		v := src.RequiredStatusChecks
		opts.RequiredStatusChecks = &v
		changed = true
	}
	if src.AllowForcePushes != cur.AllowForcePushes {
		v := src.AllowForcePushes
		opts.AllowForcePushes = &v
		changed = true
	}
	if src.AllowDeletions != cur.AllowDeletions {
		v := src.AllowDeletions
		opts.AllowDeletions = &v
		changed = true
	}
	if !sameStringSet(src.Contexts, cur.Contexts) {
		list := copyStrings(src.Contexts)
		opts.Contexts = &list
		changed = true
	}
	if !boolPtrEqual(src.RequireCodeOwnerReviews, cur.RequireCodeOwnerReviews) {
		if src.RequireCodeOwnerReviews == nil {
			e.noteDegraded("branch protection %s require_code_owner_reviews cannot be cleared on target", key)
		} else {
			opts.RequireCodeOwnerReviews = cloneBoolPtr(src.RequireCodeOwnerReviews)
			changed = true
		}
	}
	if !boolPtrEqual(src.EnforceAdmins, cur.EnforceAdmins) {
		if src.EnforceAdmins == nil {
			e.noteDegraded("branch protection %s enforce_admins cannot be cleared on target", key)
		} else {
			opts.EnforceAdmins = cloneBoolPtr(src.EnforceAdmins)
			changed = true
		}
	}
	if src.EnablePush != cur.EnablePush {
		v := src.EnablePush
		opts.EnablePush = &v
		changed = true
	}
	if src.EnablePushWhitelist != cur.EnablePushWhitelist {
		v := src.EnablePushWhitelist
		opts.EnablePushWhitelist = &v
		changed = true
	}
	if !sameStringSet(src.PushWhitelistUsernames, cur.PushWhitelistUsernames) {
		opts.PushWhitelistUsernames = copyStrings(src.PushWhitelistUsernames)
		changed = true
	}
	if !sameStringSet(src.PushWhitelistTeams, cur.PushWhitelistTeams) {
		opts.PushWhitelistTeams = copyStrings(src.PushWhitelistTeams)
		changed = true
	}
	if src.PushWhitelistDeployKeys != cur.PushWhitelistDeployKeys {
		v := src.PushWhitelistDeployKeys
		opts.PushWhitelistDeployKeys = &v
		changed = true
	}
	if src.RequireSignedCommits != cur.RequireSignedCommits {
		v := src.RequireSignedCommits
		opts.RequireSignedCommits = &v
		changed = true
	}
	if src.ProtectedFilePatterns != cur.ProtectedFilePatterns {
		v := src.ProtectedFilePatterns
		opts.ProtectedFilePatterns = &v
		changed = true
	}
	return opts, changed
}

func (e *metaSync) seedProtectedBranches(ctx context.Context) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	srcOwner, srcRepo := e.srcOwnerRepo()
	tgtOwner, tgtRepo := e.tgtOwnerRepo()
	srcList, err := e.meta.ListBranchProtections(ctx, e.srcPlat, srcOwner, srcRepo)
	if err != nil {
		return errors.Wrap(err, "list source branch protections")
	}
	tgtList, err := e.meta.ListBranchProtections(ctx, e.tgtPlat, tgtOwner, tgtRepo)
	if err != nil {
		return errors.Wrap(err, "list target branch protections")
	}
	tgtByKey := make(map[string]*sdkmodel.BranchProtection, len(tgtList))
	for _, bp := range tgtList {
		if key := branchProtectionKey(bp); key != "" {
			tgtByKey[key] = bp
		}
	}
	filtered := make([]*sdkmodel.BranchProtection, 0, len(srcList))
	for _, bp := range srcList {
		if branchProtectionKey(bp) != "" {
			filtered = append(filtered, bp)
		}
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		return branchProtectionKey(filtered[i]) < branchProtectionKey(filtered[j])
	})
	for _, src := range filtered {
		key := branchProtectionKey(src)
		m, merr := e.beginMapping(ctx, model.MigrationObjectProtectedBranch, key)
		if merr != nil {
			return merr
		}
		srcFP := migration.BranchProtectionFingerprint(src)
		if cur, ok := tgtByKey[key]; ok && cur != nil {
			if srcFP != migration.BranchProtectionFingerprint(cur) {
				opts, changed := e.branchProtectionUpdateOptions(src, cur, key)
				if changed {
					e.noteTargetDrift(model.MigrationObjectProtectedBranch, key, m, srcFP,
						[]string{"branch protection differs from source"})
					updated, uerr := e.meta.UpdateBranchProtection(ctx, e.tgtPlat, tgtOwner, tgtRepo, key, opts)
					if uerr != nil {
						e.markMappingFailed(ctx, m, uerr)
						return errors.Wrapf(uerr, "update branch protection %s", key)
					}
					if updated != nil {
						tgtByKey[key] = updated
					}
				}
			}
			m.TargetNumber = key
			if serr := e.saveConverged(ctx, m, srcFP); serr != nil {
				return serr
			}
			continue
		}
		created, cerr := e.meta.CreateBranchProtection(ctx, e.tgtPlat, tgtOwner, tgtRepo, branchProtectionCreateOptions(src))
		if cerr != nil {
			e.markMappingFailed(ctx, m, cerr)
			return errors.Wrapf(cerr, "create branch protection %s", key)
		}
		if created != nil {
			tgtByKey[key] = created
		}
		m.TargetNumber = key
		if serr := e.saveConverged(ctx, m, srcFP); serr != nil {
			return serr
		}
	}
	return nil
}

// --- Collaborators ensure ---

func (e *metaSync) saveMemberMapping(ctx context.Context, srcUser, targetUser string) error {
	m, err := e.beginMapping(ctx, model.MigrationObjectMember, srcUser)
	if err != nil {
		return err
	}
	m.TargetNumber = targetUser
	m.SourceUpdatedAt = time.Time{}
	return e.saveConverged(ctx, m, memberMappingFingerprint(targetUser))
}

// dropSkippedMemberMapping 清理该成员残留的 pending/failed 占位映射;
// 已收敛映射(目标成员曾存在)不删除,避免掩盖历史迁移记录。
func (e *metaSync) dropSkippedMemberMapping(ctx context.Context, srcUser string) error {
	if e.svc == nil || e.svc.migrationMappings == nil {
		return nil
	}
	existing, err := e.findMapping(ctx, model.MigrationObjectMember, srcUser)
	if err != nil {
		return err
	}
	if existing == nil || (existing.Status != model.MigrationMappingPending && existing.Status != model.MigrationMappingFailed) {
		return nil
	}
	if derr := e.svc.migrationMappings.DeleteBySource(e.campaignID(), e.srcPlatformType(), e.srcRepoKey(), model.MigrationObjectMember, srcUser); derr != nil {
		return errors.Wrapf(derr, "drop skipped member mapping %s", srcUser)
	}
	return nil
}

func memberMappingFingerprint(targetUser string) string {
	sum := sha256.Sum256([]byte("member:" + targetUser + ":read"))
	return hex.EncodeToString(sum[:])
}

func (e *metaSync) seedMembers(ctx context.Context) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	srcOwner, srcRepo := e.srcOwnerRepo()
	tgtOwner, tgtRepo := e.tgtOwnerRepo()
	srcList, err := e.meta.ListCollaborators(ctx, e.srcPlat, srcOwner, srcRepo)
	if err != nil {
		return errors.Wrap(err, "list source collaborators")
	}
	tgtList, err := e.meta.ListCollaborators(ctx, e.tgtPlat, tgtOwner, tgtRepo)
	if err != nil {
		return errors.Wrap(err, "list target collaborators")
	}
	tgtByLower := make(map[string]*sdkmodel.Collaborator, len(tgtList))
	for _, c := range tgtList {
		if c != nil && strings.TrimSpace(c.Username) != "" {
			tgtByLower[strings.ToLower(strings.TrimSpace(c.Username))] = c
		}
	}
	sorted := make([]*sdkmodel.Collaborator, 0, len(srcList))
	for _, c := range srcList {
		if c != nil {
			sorted = append(sorted, c)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Username < sorted[j].Username })
	for _, src := range sorted {
		srcUser := strings.TrimSpace(src.Username)
		if srcUser == "" {
			e.noteDegraded("member with empty username skipped")
			continue
		}
		targetUser := srcUser
		if mapped, ok := e.members[srcUser]; ok {
			targetUser = strings.TrimSpace(mapped)
		}
		if targetUser == "" {
			e.noteDegraded("member %q unmapped, skipped", srcUser)
			continue
		}
		cur := tgtByLower[strings.ToLower(targetUser)]
		if cur != nil && migration.NormalizeMemberPermission(cur.Permission) == "read" {
			if serr := e.saveMemberMapping(ctx, srcUser, targetUser); serr != nil {
				return serr
			}
			continue
		}
		if cur != nil {
			if existing, ferr := e.findMapping(ctx, model.MigrationObjectMember, srcUser); ferr == nil && existing != nil {
				e.noteTargetDrift(model.MigrationObjectMember, srcUser, existing,
					memberMappingFingerprint(targetUser),
					[]string{fmt.Sprintf("permission target=%q want=read", cur.Permission)})
			}
			if rerr := e.meta.RemoveCollaborator(ctx, e.tgtPlat, tgtOwner, tgtRepo, cur.Username); rerr != nil {
				return errors.Wrapf(rerr, "remove target collaborator %s", cur.Username)
			}
			delete(tgtByLower, strings.ToLower(cur.Username))
		}
		if aerr := e.meta.AddCollaborator(ctx, e.tgtPlat, tgtOwner, tgtRepo, targetUser, sdkprov.AddCollaboratorOptions{Permission: "read"}); aerr != nil {
			if errors.Is(aerr, sdkprov.ErrNotFound) || sdkprov.IsNotFound(aerr) {
				// 跨实例迁移时源用户常不存在于目标平台:降级跳过,不产生失败映射行。
				e.noteDegraded("member %q not found on target, skipped", srcUser)
				if ferr := e.dropSkippedMemberMapping(ctx, srcUser); ferr != nil {
					return ferr
				}
				continue
			}
			return errors.Wrapf(aerr, "add target collaborator %s", targetUser)
		}
		tgtByLower[strings.ToLower(targetUser)] = &sdkmodel.Collaborator{Username: targetUser, Permission: "read"}
		if serr := e.saveMemberMapping(ctx, srcUser, targetUser); serr != nil {
			return serr
		}
	}
	return nil
}
