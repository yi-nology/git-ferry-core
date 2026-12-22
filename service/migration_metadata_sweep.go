package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
	sdkprov "github.com/yi-nology/go-git-platform/provider"
)

const (
	// migrationDefaultSweepIntervalSec 策略未配置有效回扫周期时的默认间隔(秒)。
	migrationDefaultSweepIntervalSec = 300
)

// migrationSweepSummary 回扫结果摘要(JSON 落 MigrationRun.Summary 并随漂移 outbox 外发)。
type migrationSweepSummary struct {
	RepoID       uint     `json:"repo_id"`
	Created      int      `json:"created"`
	Updated      int      `json:"updated"`
	Deleted      int      `json:"deleted"`
	Warnings     []string `json:"warnings"` // drift/deletion/source_missing/target_drift 告警
	WarningCount int      `json:"warning_count"`
	// Degraded 元数据降级说明(release assets/draft MR/未映射成员等),
	// 与 drift 告警分离,不触发 migration.drift outbox。
	Degraded      []string `json:"degraded"`
	DegradedCount int      `json:"degraded_count"`
}

// sweepMetaCounter 包装 migrationMetadata 统计回扫期间的目标写入次数。
type sweepMetaCounter struct {
	migrationMetadata
	created int
	updated int
	deleted int
}

func (c *sweepMetaCounter) CreateLabel(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateLabelOptions) (*sdkmodel.Label, error) {
	v, err := c.migrationMetadata.CreateLabel(ctx, p, owner, repo, opts)
	if err == nil {
		c.created++
	}
	return v, err
}

func (c *sweepMetaCounter) UpdateLabel(ctx context.Context, p *model.Platform, owner, repo, name string, opts sdkprov.UpdateLabelOptions) (*sdkmodel.Label, error) {
	v, err := c.migrationMetadata.UpdateLabel(ctx, p, owner, repo, name, opts)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) DeleteLabel(ctx context.Context, p *model.Platform, owner, repo, name string) error {
	err := c.migrationMetadata.DeleteLabel(ctx, p, owner, repo, name)
	if err == nil {
		c.deleted++
	}
	return err
}

func (c *sweepMetaCounter) CreateMilestone(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateMilestoneOptions) (*sdkmodel.Milestone, error) {
	v, err := c.migrationMetadata.CreateMilestone(ctx, p, owner, repo, opts)
	if err == nil {
		c.created++
	}
	return v, err
}

func (c *sweepMetaCounter) UpdateMilestone(ctx context.Context, p *model.Platform, owner, repo, number string, opts sdkprov.UpdateMilestoneOptions) (*sdkmodel.Milestone, error) {
	v, err := c.migrationMetadata.UpdateMilestone(ctx, p, owner, repo, number, opts)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) DeleteMilestone(ctx context.Context, p *model.Platform, owner, repo, number string) error {
	err := c.migrationMetadata.DeleteMilestone(ctx, p, owner, repo, number)
	if err == nil {
		c.deleted++
	}
	return err
}

func (c *sweepMetaCounter) CreateIssue(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateIssueOptions) (*sdkmodel.Issue, error) {
	v, err := c.migrationMetadata.CreateIssue(ctx, p, owner, repo, opts)
	if err == nil {
		c.created++
	}
	return v, err
}

func (c *sweepMetaCounter) UpdateIssue(ctx context.Context, p *model.Platform, owner, repo, number string, opts sdkprov.UpdateIssueOptions) (*sdkmodel.Issue, error) {
	v, err := c.migrationMetadata.UpdateIssue(ctx, p, owner, repo, number, opts)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) CloseIssue(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.Issue, error) {
	v, err := c.migrationMetadata.CloseIssue(ctx, p, owner, repo, number)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) ReopenIssue(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.Issue, error) {
	v, err := c.migrationMetadata.ReopenIssue(ctx, p, owner, repo, number)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) CreateIssueComment(ctx context.Context, p *model.Platform, owner, repo, number, body string) (*sdkmodel.IssueComment, error) {
	v, err := c.migrationMetadata.CreateIssueComment(ctx, p, owner, repo, number, body)
	if err == nil {
		c.created++
	}
	return v, err
}

func (c *sweepMetaCounter) UpdateIssueComment(ctx context.Context, p *model.Platform, owner, repo, number string, commentID int64, body string) (*sdkmodel.IssueComment, error) {
	v, err := c.migrationMetadata.UpdateIssueComment(ctx, p, owner, repo, number, commentID, body)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) DeleteIssueComment(ctx context.Context, p *model.Platform, owner, repo, number string, commentID int64) error {
	err := c.migrationMetadata.DeleteIssueComment(ctx, p, owner, repo, number, commentID)
	if err == nil {
		c.deleted++
	}
	return err
}

func (c *sweepMetaCounter) CreateCR(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateCROptions) (*sdkmodel.ChangeRequest, error) {
	v, err := c.migrationMetadata.CreateCR(ctx, p, owner, repo, opts)
	if err == nil {
		c.created++
	}
	return v, err
}

func (c *sweepMetaCounter) UpdateCR(ctx context.Context, p *model.Platform, owner, repo, number string, opts sdkprov.UpdateCROptions) (*sdkmodel.ChangeRequest, error) {
	v, err := c.migrationMetadata.UpdateCR(ctx, p, owner, repo, number, opts)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) UpdateCRLabels(ctx context.Context, p *model.Platform, owner, repo, number string, labels []string) error {
	err := c.migrationMetadata.UpdateCRLabels(ctx, p, owner, repo, number, labels)
	if err == nil {
		c.updated++
	}
	return err
}

func (c *sweepMetaCounter) CloseCR(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.ChangeRequest, error) {
	v, err := c.migrationMetadata.CloseCR(ctx, p, owner, repo, number)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) ReopenCR(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.ChangeRequest, error) {
	v, err := c.migrationMetadata.ReopenCR(ctx, p, owner, repo, number)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) CreateCRNote(ctx context.Context, p *model.Platform, owner, repo, number, body string) (string, error) {
	v, err := c.migrationMetadata.CreateCRNote(ctx, p, owner, repo, number, body)
	if err == nil {
		c.created++
	}
	return v, err
}

func (c *sweepMetaCounter) UpdateCRNote(ctx context.Context, p *model.Platform, owner, repo, number, noteID, body string) (*sdkmodel.IssueComment, error) {
	v, err := c.migrationMetadata.UpdateCRNote(ctx, p, owner, repo, number, noteID, body)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) DeleteCRNote(ctx context.Context, p *model.Platform, owner, repo, number, noteID string) error {
	err := c.migrationMetadata.DeleteCRNote(ctx, p, owner, repo, number, noteID)
	if err == nil {
		c.deleted++
	}
	return err
}

func (c *sweepMetaCounter) CreateRelease(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateReleaseOptions) (*sdkmodel.ReleaseInfo, error) {
	v, err := c.migrationMetadata.CreateRelease(ctx, p, owner, repo, opts)
	if err == nil {
		c.created++
	}
	return v, err
}

func (c *sweepMetaCounter) UpdateRelease(ctx context.Context, p *model.Platform, owner, repo, tag string, opts sdkprov.UpdateReleaseOptions) (*sdkmodel.ReleaseInfo, error) {
	v, err := c.migrationMetadata.UpdateRelease(ctx, p, owner, repo, tag, opts)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) DeleteRelease(ctx context.Context, p *model.Platform, owner, repo, tag string) error {
	err := c.migrationMetadata.DeleteRelease(ctx, p, owner, repo, tag)
	if err == nil {
		c.deleted++
	}
	return err
}

func (c *sweepMetaCounter) UpdateRepo(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.UpdateRepoOptions) (*sdkmodel.PlatformRepo, error) {
	v, err := c.migrationMetadata.UpdateRepo(ctx, p, owner, repo, opts)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) CreateBranchProtection(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateBranchProtectionOptions) (*sdkmodel.BranchProtection, error) {
	v, err := c.migrationMetadata.CreateBranchProtection(ctx, p, owner, repo, opts)
	if err == nil {
		c.created++
	}
	return v, err
}

func (c *sweepMetaCounter) UpdateBranchProtection(ctx context.Context, p *model.Platform, owner, repo, branch string, opts sdkprov.UpdateBranchProtectionOptions) (*sdkmodel.BranchProtection, error) {
	v, err := c.migrationMetadata.UpdateBranchProtection(ctx, p, owner, repo, branch, opts)
	if err == nil {
		c.updated++
	}
	return v, err
}

func (c *sweepMetaCounter) DeleteBranchProtection(ctx context.Context, p *model.Platform, owner, repo, branch string) error {
	err := c.migrationMetadata.DeleteBranchProtection(ctx, p, owner, repo, branch)
	if err == nil {
		c.deleted++
	}
	return err
}

func (c *sweepMetaCounter) AddCollaborator(ctx context.Context, p *model.Platform, owner, repo, username string, opts sdkprov.AddCollaboratorOptions) error {
	err := c.migrationMetadata.AddCollaborator(ctx, p, owner, repo, username, opts)
	if err == nil {
		c.created++
	}
	return err
}

func (c *sweepMetaCounter) RemoveCollaborator(ctx context.Context, p *model.Platform, owner, repo, username string) error {
	err := c.migrationMetadata.RemoveCollaborator(ctx, p, owner, repo, username)
	if err == nil {
		c.deleted++
	}
	return err
}

func setMigrationFirstErr(dst *error, err error) {
	if err != nil && *dst == nil {
		*dst = err
	}
}

// scheduleDueMigrationSweeps 对到期的活动内仓库对入队周期回扫作业:
// 依据 policy.SweepIntervalSec(默认 300s)与 MetadataWatermark 判断到期,
// 且通过 HasActiveSweep 避免已有待执行/执行中回扫时重复入队。
// 检查+入队在活动锁(lockMigrationCampaign,进程闸门+Redis 跨实例)内串行执行,
// 避免多副本同时看到无 active sweep 而重复入队;锁冲突跳过该仓库不中断其它仓库。
func (s *Service) scheduleDueMigrationSweeps(ctx context.Context, now time.Time) (int, error) {
	if s == nil || s.migrationRepos == nil || s.migrationCampaigns == nil || s.migrationJobs == nil {
		return 0, nil
	}
	repos, err := s.migrationRepos.ListActive(ctx)
	if err != nil {
		return 0, errors.Wrap(err, "list active migration repos")
	}
	if now.IsZero() {
		now = time.Now()
	}
	enqueued := 0
	var firstErr error
	for _, mr := range repos {
		if mr == nil {
			continue
		}
		if ctx.Err() != nil {
			setMigrationFirstErr(&firstErr, ctx.Err())
			break
		}
		func() {
			release, lerr := s.lockMigrationCampaign(ctx, mr.CampaignID)
			if lerr != nil {
				if errors.Is(lerr, ErrMigrationConflict) {
					return // 其它实例正在操作该活动:跳过本轮,下轮重试
				}
				setMigrationFirstErr(&firstErr, lerr)
				return
			}
			defer release()

			// 持锁后重新加载最新状态,避免使用加锁前快照。
			freshMR, gerr := s.migrationRepos.Get(ctx, mr.ID)
			if gerr != nil {
				if errors.Is(gerr, repository.ErrNotFound) {
					return
				}
				setMigrationFirstErr(&firstErr, errors.Wrap(gerr, "reload migration repo"))
				return
			}
			c, cerr := s.migrationCampaigns.Get(ctx, freshMR.CampaignID)
			if cerr != nil {
				if errors.Is(cerr, repository.ErrNotFound) {
					return
				}
				setMigrationFirstErr(&firstErr, errors.Wrap(cerr, "load migration campaign"))
				return
			}
			if !migrationPhaseAllowsMetadataSync(c.Phase) || !migrationPhaseAllowsMetadataSync(freshMR.State) {
				return
			}
			policy, perr := model.ParseMigrationPolicy(c.Policy)
			if perr != nil {
				setMigrationFirstErr(&firstErr, perr)
				return
			}
			if len(policy.MetadataTypes) == 0 {
				return
			}
			interval := policy.SweepIntervalSec
			if interval <= 0 {
				interval = migrationDefaultSweepIntervalSec
			}
			if wm := strings.TrimSpace(freshMR.MetadataWatermark); wm != "" {
				if ts, terr := time.Parse(time.RFC3339, wm); terr == nil {
					if now.Sub(ts) < time.Duration(interval)*time.Second {
						return
					}
				}
			}
			active, herr := s.migrationJobs.HasActiveSweep(ctx, freshMR.ID)
			if herr != nil {
				setMigrationFirstErr(&firstErr, errors.Wrap(herr, "check active migration sweep"))
				return
			}
			if active {
				return
			}
			job := &model.MigrationEventJob{
				CampaignID: c.ID,
				RepoID:     freshMR.ID,
				Kind:       model.MigrationEventKindSweep,
				ObjectType: "repo",
				SourceKey:  strconv.FormatUint(uint64(freshMR.ID), 10),
				Status:     model.MigrationEventStatusPending,
			}
			if eerr := s.migrationJobs.EnqueueSweep(ctx, job); eerr != nil {
				setMigrationFirstErr(&firstErr, errors.Wrap(eerr, "enqueue migration sweep job"))
				return
			}
			enqueued++
		}()
	}
	return enqueued, firstErr
}

// applySweepJob 应用单条回扫作业。
func (s *Service) applySweepJob(ctx context.Context, job *model.MigrationEventJob) error {
	if job == nil {
		return nil
	}
	return s.SweepMigrationRepo(ctx, job.RepoID)
}

// SweepMigrationRepo 同步执行一次仓库对全量元数据回扫:
//   - 重新收敛源侧现存对象(修复目标侧人工漂移);
//   - 对源侧已删除对象按 policy.PropagateDeletes 执行删除传播(issue/MR 关闭、
//     评论/备注与 release 删除),不自动删除 label/milestone/protection/member(仅告警);
//   - 记录 MigrationRun(kind=sweep),推进 metadata_watermark,有告警时写
//     migration.drift outbox 事件。
//
// 活动/仓库对不在允许阶段时 no-op 返回 nil。
func (s *Service) SweepMigrationRepo(ctx context.Context, repoID uint) error {
	if s == nil || s.migrationRepos == nil || s.migrationCampaigns == nil {
		return errors.New("migration repositories are not configured")
	}
	mr, err := s.migrationRepos.Get(ctx, repoID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrMigrationNotFound
		}
		return errors.Wrap(err, "load migration repo")
	}
	// 回扫与 Prepare/Verify/Cutover/其它回扫按活动串行:同实例排队,跨实例冲突
	// 返回 ErrMigrationConflict 由 worker 重排重试;重复回扫串行后幂等收敛。
	release, lerr := s.lockMigrationCampaign(ctx, mr.CampaignID)
	if lerr != nil {
		return lerr
	}
	defer release()
	// 持锁后重新加载最新阶段/策略/水位。
	mr, err = s.migrationRepos.Get(ctx, repoID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrMigrationNotFound
		}
		return errors.Wrap(err, "reload migration repo")
	}
	c, err := s.migrationCampaigns.Get(ctx, mr.CampaignID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrMigrationNotFound
		}
		return errors.Wrap(err, "load migration campaign")
	}
	if !migrationPhaseAllowsMetadataSync(c.Phase) || !migrationPhaseAllowsMetadataSync(mr.State) {
		return nil
	}
	policy, err := model.ParseMigrationPolicy(c.Policy)
	if err != nil {
		return err
	}
	if len(policy.MetadataTypes) == 0 {
		return nil
	}
	run, err := s.startMigrationRun(ctx, c.ID, mr.ID, model.MigrationRunKindSweep, "sweep", "")
	if err != nil {
		return err
	}
	ms, err := s.loadMetaSync(ctx, c, policy, mr)
	if err != nil {
		s.finishMigrationRun(ctx, run, model.MigrationRunStatusFailed, "", err)
		return err
	}
	if err := ms.requireMeta(); err != nil {
		s.finishMigrationRun(ctx, run, model.MigrationRunStatusFailed, "", err)
		return err
	}
	counter := &sweepMetaCounter{migrationMetadata: ms.meta}
	ms.meta = counter

	if err := ms.seedAll(ctx); err != nil {
		s.finishMigrationRun(ctx, run, model.MigrationRunStatusFailed, "", err)
		return err
	}
	warnings, err := s.propagateMetadataDeletes(ctx, ms, policy)
	if err != nil {
		s.finishMigrationRun(ctx, run, model.MigrationRunStatusFailed, "", err)
		return err
	}

	summary := migrationSweepSummary{
		RepoID:   mr.ID,
		Created:  counter.created,
		Updated:  counter.updated,
		Deleted:  counter.deleted,
		Warnings: []string{},
		Degraded: []string{},
	}
	if len(warnings) > 0 {
		summary.Warnings = append(summary.Warnings, warnings...)
	}
	if len(ms.drift) > 0 {
		summary.Warnings = append(summary.Warnings, ms.drift...)
	}
	summary.WarningCount = len(summary.Warnings)
	if len(ms.degraded) > 0 {
		summary.Degraded = append(summary.Degraded, ms.degraded...)
	}
	summary.DegradedCount = len(summary.Degraded)
	raw, _ := json.Marshal(summary)

	now := time.Now()
	watermark := now.UTC().Format(time.RFC3339)
	if uerr := s.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{"metadata_watermark": watermark}); uerr != nil {
		s.finishMigrationRun(ctx, run, model.MigrationRunStatusFailed, string(raw), uerr)
		return errors.Wrap(uerr, "update metadata watermark")
	}
	s.finishMigrationRun(ctx, run, model.MigrationRunStatusSuccess, string(raw), nil)

	if summary.WarningCount > 0 {
		s.publishMigrationOutbox(ctx, model.OutboxTopicMigrationDrift, c.Key, map[string]any{
			"campaign_id":        c.ID,
			"campaign_key":       c.Key,
			"repo_id":            mr.ID,
			"source_repo":        mr.SourceRepoKey,
			"target_repo":        mr.TargetRepoKey,
			"created":            summary.Created,
			"updated":            summary.Updated,
			"deleted":            summary.Deleted,
			"warnings":           summary.Warnings,
			"warning_count":      summary.WarningCount,
			"degraded":           summary.Degraded,
			"degraded_count":     summary.DegradedCount,
			"metadata_watermark": watermark,
		})
	}
	return nil
}

// propagateMetadataDeletes 计算源侧已删除对象的删除传播/告警。
func (s *Service) propagateMetadataDeletes(ctx context.Context, ms *metaSync, policy model.MigrationPolicy) ([]string, error) {
	mappings, err := ms.pairMappings(ctx)
	if err != nil {
		return nil, err
	}
	srcOwner, srcRepo := ms.srcOwnerRepo()
	tgtOwner, tgtRepo := ms.tgtOwnerRepo()
	p := &metadataDeletePropagator{
		s:                s,
		ms:               ms,
		policy:           policy,
		mappings:         mappings,
		srcOwner:         srcOwner,
		srcRepo:          srcRepo,
		tgtOwner:         tgtOwner,
		tgtRepo:          tgtRepo,
		tgtIssues:        map[string]*sdkmodel.Issue{},
		tgtCRs:           map[string]*sdkmodel.ChangeRequest{},
		tgtIssueComments: map[string][]*sdkmodel.IssueComment{},
		tgtCRNotes:       map[string][]*sdkmodel.IssueComment{},
	}
	if err := p.propagateIssues(ctx); err != nil {
		return p.warnings, err
	}
	if err := p.propagateChangeRequests(ctx); err != nil {
		return p.warnings, err
	}
	if err := p.propagateIssueComments(ctx); err != nil {
		return p.warnings, err
	}
	if err := p.propagateCRNotes(ctx); err != nil {
		return p.warnings, err
	}
	if err := p.propagateReleases(ctx); err != nil {
		return p.warnings, err
	}
	if err := p.warnMissingLabels(ctx); err != nil {
		return p.warnings, err
	}
	if err := p.warnMissingMilestones(ctx); err != nil {
		return p.warnings, err
	}
	if err := p.warnMissingProtectedBranches(ctx); err != nil {
		return p.warnings, err
	}
	if err := p.warnMissingMembers(ctx); err != nil {
		return p.warnings, err
	}
	return p.warnings, nil
}

// metadataDeletePropagator 单次回扫的删除传播状态(缓存源/目标清单,避免重复拉取)。
type metadataDeletePropagator struct {
	s        *Service
	ms       *metaSync
	policy   model.MigrationPolicy
	mappings *repoMappingIndex
	warnings []string
	srcOwner string
	srcRepo  string
	tgtOwner string
	tgtRepo  string

	srcIssues       []*sdkmodel.Issue
	srcIssuesLoaded bool
	tgtIssues       map[string]*sdkmodel.Issue
	tgtIssuesLoaded bool

	srcCRs       []*sdkmodel.ChangeRequest
	srcCRsLoaded bool
	tgtCRs       map[string]*sdkmodel.ChangeRequest
	tgtCRsLoaded bool

	tgtIssueComments map[string][]*sdkmodel.IssueComment
	tgtCRNotes       map[string][]*sdkmodel.IssueComment
}

func (p *metadataDeletePropagator) warn(format string, args ...any) {
	p.warnings = append(p.warnings, fmt.Sprintf(format, args...))
}

func (p *metadataDeletePropagator) sourceIssues(ctx context.Context) ([]*sdkmodel.Issue, error) {
	if p.srcIssuesLoaded {
		return p.srcIssues, nil
	}
	list, err := p.ms.meta.ListIssues(ctx, p.ms.srcPlat, p.srcOwner, p.srcRepo)
	if err != nil {
		return nil, errors.Wrap(err, "list source issues")
	}
	p.srcIssues = list
	p.srcIssuesLoaded = true
	return list, nil
}

func (p *metadataDeletePropagator) targetIssues(ctx context.Context) (map[string]*sdkmodel.Issue, error) {
	if p.tgtIssuesLoaded {
		return p.tgtIssues, nil
	}
	list, err := p.ms.meta.ListIssues(ctx, p.ms.tgtPlat, p.tgtOwner, p.tgtRepo)
	if err != nil {
		return nil, errors.Wrap(err, "list target issues")
	}
	for _, is := range list {
		if is == nil || is.IsPullRequest {
			continue
		}
		if num := strings.TrimSpace(is.Number); num != "" {
			p.tgtIssues[num] = is
		}
	}
	p.tgtIssuesLoaded = true
	return p.tgtIssues, nil
}

func (p *metadataDeletePropagator) sourceCRs(ctx context.Context) ([]*sdkmodel.ChangeRequest, error) {
	if p.srcCRsLoaded {
		return p.srcCRs, nil
	}
	list, err := p.ms.meta.ListCRs(ctx, p.ms.srcPlat, p.srcOwner, p.srcRepo)
	if err != nil {
		return nil, errors.Wrap(err, "list source change requests")
	}
	p.srcCRs = list
	p.srcCRsLoaded = true
	return list, nil
}

func (p *metadataDeletePropagator) targetCRs(ctx context.Context) (map[string]*sdkmodel.ChangeRequest, error) {
	if p.tgtCRsLoaded {
		return p.tgtCRs, nil
	}
	list, err := p.ms.meta.ListCRs(ctx, p.ms.tgtPlat, p.tgtOwner, p.tgtRepo)
	if err != nil {
		return nil, errors.Wrap(err, "list target change requests")
	}
	for _, cr := range list {
		if cr == nil {
			continue
		}
		if num := strings.TrimSpace(cr.Number); num != "" {
			p.tgtCRs[num] = cr
		}
	}
	p.tgtCRsLoaded = true
	return p.tgtCRs, nil
}

func (p *metadataDeletePropagator) targetIssueComments(ctx context.Context, issueNumber string) ([]*sdkmodel.IssueComment, error) {
	if list, ok := p.tgtIssueComments[issueNumber]; ok {
		return list, nil
	}
	list, err := p.ms.meta.ListIssueComments(ctx, p.ms.tgtPlat, p.tgtOwner, p.tgtRepo, issueNumber)
	if err != nil {
		if isMigrationNotFound(err) {
			// 保留映射可能指向已不存在的目标父对象(陈旧映射):按无评论处理,
			// 不因单个陈旧目标中断整次回扫。
			list = nil
		} else {
			return nil, errors.Wrapf(err, "list target issue comments for #%s", issueNumber)
		}
	}
	p.tgtIssueComments[issueNumber] = list
	return list, nil
}

func (p *metadataDeletePropagator) targetCRNotes(ctx context.Context, crNumber string) ([]*sdkmodel.IssueComment, error) {
	if list, ok := p.tgtCRNotes[crNumber]; ok {
		return list, nil
	}
	list, err := p.ms.meta.ListCRNotes(ctx, p.ms.tgtPlat, p.tgtOwner, p.tgtRepo, crNumber)
	if err != nil {
		if isMigrationNotFound(err) {
			list = nil
		} else {
			return nil, errors.Wrapf(err, "list target change request notes for !%s", crNumber)
		}
	}
	p.tgtCRNotes[crNumber] = list
	return list, nil
}

func sortedMappingKeys(byKey map[string]*model.MigrationMapping) []string {
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (p *metadataDeletePropagator) propagateIssues(ctx context.Context) error {
	if !model.HasMigrationMetadataType(p.policy.MetadataTypes, model.MigrationMetadataIssue) {
		return nil
	}
	byKey := p.mappings.byType[model.MigrationObjectIssue]
	if len(byKey) == 0 {
		return nil
	}
	srcList, err := p.sourceIssues(ctx)
	if err != nil {
		return err
	}
	live := map[string]bool{}
	for _, is := range srcList {
		if is == nil || is.IsPullRequest {
			continue
		}
		if num := strings.TrimSpace(is.Number); num != "" {
			live[num] = true
		}
	}
	var missing []*model.MigrationMapping
	for _, key := range sortedMappingKeys(byKey) {
		if live[key] {
			continue
		}
		if m := byKey[key]; m != nil {
			missing = append(missing, m)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if !p.policy.PropagateDeletes {
		for _, m := range missing {
			p.warn("source_missing issue/%s", m.SourceNumber)
		}
		return nil
	}
	tgtMap, err := p.targetIssues(ctx)
	if err != nil {
		return err
	}
	for _, m := range missing {
		targetNumber := strings.TrimSpace(m.TargetNumber)
		if targetNumber == "" {
			p.warn("source_missing issue/%s has no target", m.SourceNumber)
			continue
		}
		cur := tgtMap[targetNumber]
		if cur == nil || cur.State == sdkmodel.IssueStateClosed {
			continue
		}
		if _, cerr := p.ms.meta.CloseIssue(ctx, p.ms.tgtPlat, p.tgtOwner, p.tgtRepo, targetNumber); cerr != nil {
			if isMigrationNotFound(cerr) {
				continue
			}
			return errors.Wrapf(cerr, "close target issue %s", targetNumber)
		}
	}
	return nil
}

func (p *metadataDeletePropagator) propagateChangeRequests(ctx context.Context) error {
	if !model.HasMigrationMetadataType(p.policy.MetadataTypes, model.MigrationMetadataPullRequest) {
		return nil
	}
	byKey := p.mappings.byType[model.MigrationObjectPR]
	if len(byKey) == 0 {
		return nil
	}
	srcList, err := p.sourceCRs(ctx)
	if err != nil {
		return err
	}
	live := map[string]bool{}
	for _, cr := range srcList {
		if cr == nil {
			continue
		}
		if num := strings.TrimSpace(cr.Number); num != "" {
			live[num] = true
		}
	}
	var missing []*model.MigrationMapping
	for _, key := range sortedMappingKeys(byKey) {
		if live[key] {
			continue
		}
		if m := byKey[key]; m != nil {
			missing = append(missing, m)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if !p.policy.PropagateDeletes {
		for _, m := range missing {
			p.warn("source_missing pull_request/%s", m.SourceNumber)
		}
		return nil
	}
	tgtMap, err := p.targetCRs(ctx)
	if err != nil {
		return err
	}
	for _, m := range missing {
		targetNumber := strings.TrimSpace(m.TargetNumber)
		if targetNumber == "" {
			p.warn("source_missing pull_request/%s has no target", m.SourceNumber)
			continue
		}
		cur := tgtMap[targetNumber]
		if cur == nil || cur.State == sdkmodel.CRStateClosed || cur.State == sdkmodel.CRStateMerged {
			continue
		}
		if _, cerr := p.ms.meta.CloseCR(ctx, p.ms.tgtPlat, p.tgtOwner, p.tgtRepo, targetNumber); cerr != nil {
			if isMigrationNotFound(cerr) {
				continue
			}
			return errors.Wrapf(cerr, "close target change request %s", targetNumber)
		}
	}
	return nil
}

// issueCommentTargetLocation 扫描映射到的目标 issue 评论,返回 target comment id →
// target issue number 位置表;同时为无映射行的目标多余评论发出 target_drift 告警。
func (p *metadataDeletePropagator) issueCommentTargetLocation(ctx context.Context, mappedTargetIDs map[string]bool) (map[string]string, error) {
	location := map[string]string{}
	parentNums := map[string]bool{}
	if issueMappings := p.mappings.byType[model.MigrationObjectIssue]; issueMappings != nil {
		for _, m := range issueMappings {
			if m != nil {
				if num := strings.TrimSpace(m.TargetNumber); num != "" {
					parentNums[num] = true
				}
			}
		}
	}
	parentList := make([]string, 0, len(parentNums))
	for num := range parentNums {
		parentList = append(parentList, num)
	}
	sort.Strings(parentList)
	for _, issueNum := range parentList {
		comments, err := p.targetIssueComments(ctx, issueNum)
		if err != nil {
			return nil, err
		}
		for _, tc := range comments {
			if tc == nil || tc.System || tc.ID == 0 {
				continue
			}
			id := strconv.FormatInt(tc.ID, 10)
			if _, ok := location[id]; !ok {
				location[id] = issueNum
			}
			if !mappedTargetIDs[id] {
				p.warn("target_drift issue_comment/%s:%s", issueNum, id)
			}
		}
	}
	return location, nil
}

func (p *metadataDeletePropagator) propagateIssueComments(ctx context.Context) error {
	if !model.HasMigrationMetadataType(p.policy.MetadataTypes, model.MigrationMetadataIssueComment) {
		return nil
	}
	byKey := p.mappings.byType[model.MigrationObjectIssueComment]
	srcList, err := p.sourceIssues(ctx)
	if err != nil {
		return err
	}
	liveNotes := map[string]bool{}
	for _, is := range srcList {
		if is == nil || is.IsPullRequest {
			continue
		}
		num := strings.TrimSpace(is.Number)
		if num == "" {
			continue
		}
		comments, lerr := p.ms.meta.ListIssueComments(ctx, p.ms.srcPlat, p.srcOwner, p.srcRepo, num)
		if lerr != nil {
			return errors.Wrapf(lerr, "list source comments for issue #%s", num)
		}
		for _, cm := range comments {
			if cm != nil && !cm.System && cm.ID != 0 {
				liveNotes[strconv.FormatInt(cm.ID, 10)] = true
			}
		}
	}
	mappedTargetIDs := map[string]bool{}
	for _, m := range byKey {
		if m != nil {
			if id := strings.TrimSpace(m.TargetNumber); id != "" {
				mappedTargetIDs[id] = true
			}
		}
	}
	location, err := p.issueCommentTargetLocation(ctx, mappedTargetIDs)
	if err != nil {
		return err
	}
	for _, key := range sortedMappingKeys(byKey) {
		if liveNotes[key] {
			continue
		}
		m := byKey[key]
		if m == nil {
			continue
		}
		if !p.policy.PropagateDeletes {
			p.warn("source_missing issue_comment/%s", key)
			continue
		}
		targetID := strings.TrimSpace(m.TargetNumber)
		if targetID == "" {
			p.warn("source_missing issue_comment/%s has no target", key)
			continue
		}
		issueNum, ok := location[targetID]
		if !ok {
			continue // 目标评论已不存在
		}
		tid, perr := strconv.ParseInt(targetID, 10, 64)
		if perr != nil {
			p.warn("target_drift issue_comment/%s invalid target id %q", key, targetID)
			continue
		}
		if derr := p.ms.meta.DeleteIssueComment(ctx, p.ms.tgtPlat, p.tgtOwner, p.tgtRepo, issueNum, tid); derr != nil {
			if isMigrationNotFound(derr) {
				continue
			}
			return errors.Wrapf(derr, "delete target issue comment %s", targetID)
		}
	}
	return nil
}

func isGeneratedMirrorNoteBody(body string) bool {
	return strings.HasPrefix(strings.TrimSpace(body), "Mirrored from source merged MR ")
}

// crNoteTargetLocation 扫描映射到的目标 MR 备注,返回 target note id →
// target MR number 位置表;无映射行的目标多余备注(排除自动生成的合并说明)告警 target_drift。
func (p *metadataDeletePropagator) crNoteTargetLocation(ctx context.Context, mappedTargetIDs map[string]bool) (map[string]string, error) {
	location := map[string]string{}
	parentNums := map[string]bool{}
	if prMappings := p.mappings.byType[model.MigrationObjectPR]; prMappings != nil {
		for _, m := range prMappings {
			if m != nil {
				if num := strings.TrimSpace(m.TargetNumber); num != "" {
					parentNums[num] = true
				}
			}
		}
	}
	parentList := make([]string, 0, len(parentNums))
	for num := range parentNums {
		parentList = append(parentList, num)
	}
	sort.Strings(parentList)
	for _, crNum := range parentList {
		notes, err := p.targetCRNotes(ctx, crNum)
		if err != nil {
			return nil, err
		}
		for _, tc := range notes {
			if tc == nil || tc.System || tc.ID == 0 {
				continue
			}
			if isGeneratedMirrorNoteBody(tc.Body) {
				continue
			}
			id := strconv.FormatInt(tc.ID, 10)
			if _, ok := location[id]; !ok {
				location[id] = crNum
			}
			if !mappedTargetIDs[id] {
				p.warn("target_drift cr_comment/%s:%s", crNum, id)
			}
		}
	}
	return location, nil
}

func (p *metadataDeletePropagator) propagateCRNotes(ctx context.Context) error {
	if !model.HasMigrationMetadataType(p.policy.MetadataTypes, model.MigrationMetadataCRComment) {
		return nil
	}
	byKey := p.mappings.byType[model.MigrationObjectCRComment]
	srcList, err := p.sourceCRs(ctx)
	if err != nil {
		return err
	}
	liveNotes := map[string]bool{}
	for _, cr := range srcList {
		if cr == nil {
			continue
		}
		num := strings.TrimSpace(cr.Number)
		if num == "" {
			continue
		}
		notes, lerr := p.ms.meta.ListCRNotes(ctx, p.ms.srcPlat, p.srcOwner, p.srcRepo, num)
		if lerr != nil {
			return errors.Wrapf(lerr, "list source notes for change request !%s", num)
		}
		for _, n := range notes {
			if n != nil && !n.System && n.ID != 0 {
				liveNotes[strconv.FormatInt(n.ID, 10)] = true
			}
		}
	}
	mappedTargetIDs := map[string]bool{}
	for _, m := range byKey {
		if m != nil {
			if id := strings.TrimSpace(m.TargetNumber); id != "" {
				mappedTargetIDs[id] = true
			}
		}
	}
	location, err := p.crNoteTargetLocation(ctx, mappedTargetIDs)
	if err != nil {
		return err
	}
	for _, key := range sortedMappingKeys(byKey) {
		if liveNotes[key] {
			continue
		}
		m := byKey[key]
		if m == nil {
			continue
		}
		if !p.policy.PropagateDeletes {
			p.warn("source_missing cr_comment/%s", key)
			continue
		}
		targetID := strings.TrimSpace(m.TargetNumber)
		if targetID == "" {
			p.warn("source_missing cr_comment/%s has no target", key)
			continue
		}
		crNum, ok := location[targetID]
		if !ok {
			continue // 目标备注已不存在
		}
		if derr := p.ms.meta.DeleteCRNote(ctx, p.ms.tgtPlat, p.tgtOwner, p.tgtRepo, crNum, targetID); derr != nil {
			if isMigrationNotFound(derr) {
				continue
			}
			return errors.Wrapf(derr, "delete target change request note %s", targetID)
		}
	}
	return nil
}

func (p *metadataDeletePropagator) propagateReleases(ctx context.Context) error {
	if !model.HasMigrationMetadataType(p.policy.MetadataTypes, model.MigrationMetadataRelease) {
		return nil
	}
	byKey := p.mappings.byType[model.MigrationObjectRelease]
	srcList, err := p.ms.meta.ListReleases(ctx, p.ms.srcPlat, p.srcOwner, p.srcRepo)
	if err != nil {
		return errors.Wrap(err, "list source releases")
	}
	live := map[string]bool{}
	expectedTarget := map[string]bool{}
	for _, rel := range srcList {
		if rel == nil {
			continue
		}
		tag := strings.TrimSpace(rel.TagName)
		if tag == "" {
			continue
		}
		live[tag] = true
		targetTag := tag
		if m := byKey[tag]; m != nil && strings.TrimSpace(m.TargetNumber) != "" {
			targetTag = strings.TrimSpace(m.TargetNumber)
		}
		expectedTarget[targetTag] = true
	}
	tgtList, err := p.ms.meta.ListReleases(ctx, p.ms.tgtPlat, p.tgtOwner, p.tgtRepo)
	if err != nil {
		return errors.Wrap(err, "list target releases")
	}
	tgtByTag := map[string]*sdkmodel.ReleaseInfo{}
	for _, rel := range tgtList {
		if rel == nil {
			continue
		}
		if tag := strings.TrimSpace(rel.TagName); tag != "" {
			tgtByTag[tag] = rel
		}
	}
	mappedTargetTags := map[string]bool{}
	for _, m := range byKey {
		if m == nil {
			continue
		}
		targetTag := strings.TrimSpace(m.TargetNumber)
		if targetTag == "" {
			targetTag = strings.TrimSpace(m.SourceNumber)
		}
		if targetTag != "" {
			mappedTargetTags[targetTag] = true
		}
	}
	for tag := range tgtByTag {
		if expectedTarget[tag] || mappedTargetTags[tag] {
			continue
		}
		p.warn("target_drift release/%s", tag)
	}
	for _, key := range sortedMappingKeys(byKey) {
		if live[key] {
			continue
		}
		m := byKey[key]
		if m == nil {
			continue
		}
		if !p.policy.PropagateDeletes {
			p.warn("source_missing release/%s", key)
			continue
		}
		targetTag := strings.TrimSpace(m.TargetNumber)
		if targetTag == "" {
			targetTag = key
		}
		if _, ok := tgtByTag[targetTag]; !ok {
			continue // 目标 release 已不存在
		}
		if derr := p.ms.meta.DeleteRelease(ctx, p.ms.tgtPlat, p.tgtOwner, p.tgtRepo, targetTag); derr != nil {
			if isMigrationNotFound(derr) {
				continue
			}
			return errors.Wrapf(derr, "delete target release %s", targetTag)
		}
	}
	return nil
}

func (p *metadataDeletePropagator) warnMissingLabels(ctx context.Context) error {
	if !model.HasMigrationMetadataType(p.policy.MetadataTypes, model.MigrationMetadataLabel) {
		return nil
	}
	byKey := p.mappings.byType[model.MigrationObjectLabel]
	if len(byKey) == 0 {
		return nil
	}
	list, err := p.ms.meta.ListLabels(ctx, p.ms.srcPlat, p.srcOwner, p.srcRepo)
	if err != nil {
		return errors.Wrap(err, "list source labels")
	}
	live := map[string]bool{}
	for _, l := range list {
		if l != nil {
			if name := strings.TrimSpace(l.Name); name != "" {
				live[name] = true
			}
		}
	}
	for _, key := range sortedMappingKeys(byKey) {
		if !live[key] {
			p.warn("source_missing label/%s", key)
		}
	}
	return nil
}

func (p *metadataDeletePropagator) warnMissingMilestones(ctx context.Context) error {
	if !model.HasMigrationMetadataType(p.policy.MetadataTypes, model.MigrationMetadataMilestone) {
		return nil
	}
	byKey := p.mappings.byType[model.MigrationObjectMilestone]
	if len(byKey) == 0 {
		return nil
	}
	list, err := p.ms.meta.ListMilestones(ctx, p.ms.srcPlat, p.srcOwner, p.srcRepo)
	if err != nil {
		return errors.Wrap(err, "list source milestones")
	}
	live := map[string]bool{}
	for _, m := range list {
		if title := strings.TrimSpace(m.Title); title != "" {
			live[title] = true
		}
	}
	for _, key := range sortedMappingKeys(byKey) {
		if !live[key] {
			p.warn("source_missing milestone/%s", key)
		}
	}
	return nil
}

func (p *metadataDeletePropagator) warnMissingProtectedBranches(ctx context.Context) error {
	if !model.HasMigrationMetadataType(p.policy.MetadataTypes, model.MigrationMetadataProtectedBranch) {
		return nil
	}
	byKey := p.mappings.byType[model.MigrationObjectProtectedBranch]
	if len(byKey) == 0 {
		return nil
	}
	list, err := p.ms.meta.ListBranchProtections(ctx, p.ms.srcPlat, p.srcOwner, p.srcRepo)
	if err != nil {
		return errors.Wrap(err, "list source branch protections")
	}
	live := map[string]bool{}
	for _, bp := range list {
		if key := branchProtectionKey(bp); key != "" {
			live[key] = true
		}
	}
	for _, key := range sortedMappingKeys(byKey) {
		if !live[key] {
			p.warn("source_missing protected_branch/%s", key)
		}
	}
	return nil
}

func (p *metadataDeletePropagator) warnMissingMembers(ctx context.Context) error {
	if !model.HasMigrationMetadataType(p.policy.MetadataTypes, model.MigrationMetadataMember) {
		return nil
	}
	byKey := p.mappings.byType[model.MigrationObjectMember]
	if len(byKey) == 0 {
		return nil
	}
	list, err := p.ms.meta.ListCollaborators(ctx, p.ms.srcPlat, p.srcOwner, p.srcRepo)
	if err != nil {
		return errors.Wrap(err, "list source collaborators")
	}
	live := map[string]bool{}
	for _, c := range list {
		if c != nil {
			if u := strings.TrimSpace(c.Username); u != "" {
				live[u] = true
			}
		}
	}
	for _, key := range sortedMappingKeys(byKey) {
		if !live[key] {
			p.warn("source_missing member/%s", key)
		}
	}
	return nil
}
