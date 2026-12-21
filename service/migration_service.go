package service

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/oekit/logx"
	"github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/stringx"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/concurrency/syncx"
	"github.com/oekit/redisx/distlock"

	"github.com/yi-nology/git-ferry-core/migration"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

var (
	// ErrMigrationNotFound 搬迁活动不存在。
	ErrMigrationNotFound = errors.New("migration campaign not found")
	// ErrMigrationMetadataUnsupported M1 仅支持 Git 双写(设计 §16);M2 移除该闸门。
	ErrMigrationMetadataUnsupported = errors.New("metadata dual-write is not available in M1: metadata_types must be empty")
)

const (
	// migrationCampaignLockTTL 跨实例搬迁活动锁 TTL(崩溃兜底,自动续期直到 Unlock)。
	migrationCampaignLockTTL = 30 * time.Minute
	// migrationCompensationTimeout 补偿/回滚/收尾写库的脱钩超时上界。
	migrationCompensationTimeout = 30 * time.Second
)

// normalizeMigrationProjectID 把 0 归一化为默认项目(与仓库/活动创建口径一致)。
func normalizeMigrationProjectID(id uint) uint {
	if id == 0 {
		return model.DefaultProjectID
	}
	return id
}

// normalizeMigrationInstanceURL 归一化平台实例 URL:忽略 scheme(同主机 http/https 视为同实例)、
// host 大小写、末尾斜杠,保留路径。用于同实例互斥校验。
func normalizeMigrationInstanceURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	probe := s
	if !strings.Contains(probe, "://") {
		probe = "https://" + probe
	}
	u, err := url.Parse(probe)
	if err != nil {
		return strings.ToLower(strings.TrimRight(s, "/"))
	}
	path := strings.TrimRight(u.Path, "/")
	return strings.ToLower(u.Host) + path
}

func isMigrationTerminalPhase(phase string) bool {
	switch phase {
	case model.MigrationPhaseCompleted, model.MigrationPhaseRolledBack, model.MigrationPhaseFailed:
		return true
	default:
		return false
	}
}

// migrationGate 返回本实例的搬迁活动进程内闸门(懒初始化,支持字面量构造的 Service)。
func (s *Service) migrationGate() *syncx.KeyedGate {
	s.migrationLocksOnce.Do(func() {
		if s.migrationLocks == nil {
			s.migrationLocks = syncx.NewKeyedGate(1)
		}
	})
	return s.migrationLocks
}

// lockMigrationCampaign 按活动串行化 Prepare/Verify/Cutover/Rollback:
// 先取进程内闸门(排队),配 redis 时再抢跨实例锁(被其它实例占用 → 冲突错误)。
// 返回幂等 release,调用方必须 defer 释放(覆盖所有路径)。
func (s *Service) lockMigrationCampaign(ctx context.Context, campaignID uint) (func(), error) {
	key := fmt.Sprintf("migration-campaign-%d", campaignID)
	releaseLocal, err := s.migrationGate().Acquire(ctx, key)
	if err != nil {
		return nil, err
	}
	var ownerID string
	var once sync.Once
	unlock := func() {
		once.Do(func() {
			// 先放跨实例锁再放进程内闸门(与 mirror/history 锁顺序一致)。
			if s.migrationLocker != nil && ownerID != "" {
				if uerr := s.migrationLocker.Unlock(ctx, key, ownerID); uerr != nil {
					logx.Debug("migration: 释放跨实例锁", "campaign", campaignID, "error", uerr)
				}
			}
			releaseLocal()
		})
	}
	if s.migrationLocker != nil {
		id, lerr := s.migrationLocker.TryLock(ctx, key, migrationCampaignLockTTL)
		switch {
		case lerr == nil:
			ownerID = id
		case errors.Is(lerr, distlock.ErrLockNotAcquired):
			releaseLocal()
			return func() {}, errors.Wrapf(ErrMigrationConflict,
				"migration campaign %d is being modified by another instance", campaignID)
		default:
			// redis 抖动:降级为进程内互斥(与 history 单实例可用性口径一致)。
			logx.Warn("migration: 抢跨实例锁失败,降级为进程内互斥", "campaign", campaignID, "error", lerr)
		}
	}
	return unlock, nil
}

// migrationCompensationCtx 返回脱离请求取消/超时但有界的补偿上下文:
// 客户端断连/超时不得让源仓保持归档或让回滚状态半途而废。
func (s *Service) migrationCompensationCtx(parent context.Context) (context.Context, context.CancelFunc) {
	return async.DetachedWithTimeout(parent, migrationCompensationTimeout)
}

func (s *Service) CreateMigrationCampaign(ctx context.Context, req *model.CreateMigrationCampaignRequest) (*model.MigrationCampaign, error) {
	if strings.TrimSpace(req.Name) == "" {
		return nil, migrationInvalid("name is required")
	}
	if req.SourcePlatformID == 0 || req.TargetPlatformID == 0 {
		return nil, migrationInvalid("source_platform_id and target_platform_id are required")
	}
	if req.SourcePlatformID == req.TargetPlatformID {
		return nil, migrationInvalid("source_platform_id and target_platform_id must differ (cross-instance migration)")
	}
	src, err := s.GetPlatformByID(ctx, req.SourcePlatformID)
	if err != nil {
		return nil, errors.Wrap(err, "load source platform")
	}
	tgt, err := s.GetPlatformByID(ctx, req.TargetPlatformID)
	if err != nil {
		return nil, errors.Wrap(err, "load target platform")
	}
	if src.Type != model.PlatformTypeGitLab || tgt.Type != model.PlatformTypeGitLab {
		return nil, migrationInvalid("M1 migration supports GitLab -> GitLab only (got %s -> %s)", src.Type, tgt.Type)
	}
	if normalizeMigrationInstanceURL(src.InstanceURL) == normalizeMigrationInstanceURL(tgt.InstanceURL) {
		return nil, migrationInvalid("source and target are the same GitLab instance; same-instance transfer is out of M1 scope")
	}
	if err := model.ValidateMigrationMetadataTypes(req.MetadataTypes); err != nil {
		return nil, migrationInvalid("%s", err.Error())
	}
	policy := model.DefaultMigrationPolicy()
	policy.MetadataTypes = append([]string(nil), req.MetadataTypes...)
	policy.CallbackURL = req.CallbackURL
	if req.SeedStrategy != "" {
		if req.SeedStrategy != "api_replay" {
			return nil, migrationInvalid("seed_strategy %q is not supported in M1 (only api_replay)", req.SeedStrategy)
		}
		policy.SeedStrategy = req.SeedStrategy
	}
	raw, err := policy.Marshal()
	if err != nil {
		return nil, err
	}
	projectID := normalizeMigrationProjectID(req.ProjectID)
	c := &model.MigrationCampaign{
		ProjectID: projectID, Key: "mig-" + stringx.UUIDv4(), Name: req.Name, Description: req.Description,
		SourcePlatformID: req.SourcePlatformID, TargetPlatformID: req.TargetPlatformID,
		Phase: model.MigrationPhasePrepare, Policy: raw,
	}
	if err := s.migrationCampaigns.Create(ctx, c); err != nil {
		return nil, errors.Wrap(err, "create migration campaign")
	}
	return c, nil
}

func (s *Service) ListMigrationCampaigns(ctx context.Context, projectID uint, offset, limit int) ([]*model.MigrationCampaign, int64, error) {
	return s.migrationCampaigns.List(ctx, projectID, offset, limit)
}

func (s *Service) GetMigrationCampaign(ctx context.Context, id uint) (*model.MigrationCampaign, error) {
	c, err := s.migrationCampaigns.Get(ctx, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrMigrationNotFound
		}
		return nil, err
	}
	return c, nil
}

func (s *Service) UpdateMigrationCampaign(ctx context.Context, id uint, req *model.UpdateMigrationCampaignRequest) (*model.MigrationCampaign, error) {
	release, err := s.lockMigrationCampaign(ctx, id)
	if err != nil {
		return nil, err
	}
	defer release()
	c, err := s.GetMigrationCampaign(ctx, id)
	if err != nil {
		return nil, err
	}
	if isMigrationTerminalPhase(c.Phase) {
		return nil, migrationInvalid("campaign in terminal phase %s cannot be updated", c.Phase)
	}
	fields := map[string]any{"description": req.Description}
	if strings.TrimSpace(req.Name) != "" {
		fields["name"] = req.Name
		c.Name = req.Name
	}
	if err := s.migrationCampaigns.UpdateFields(ctx, c.ID, fields); err != nil {
		return nil, err
	}
	c.Description = req.Description
	return c, nil
}

// ensureMigrationSourceRepoUnbound 校验源仓未被其它非终态搬迁活动绑定:
// 元数据映射身份键 (source_platform, source_repo, object_type, source_number)
// 全局唯一(不含 campaign_id),同一源仓同时绑定多个活动会造成映射互串/目标错配。
// 终态活动(completed/rolled_back/failed)的历史绑定忽略。
func (s *Service) ensureMigrationSourceRepoUnbound(ctx context.Context, campaignID uint, sourceRepoKey string) error {
	if s.migrationRepos == nil || s.migrationCampaigns == nil {
		return nil
	}
	rows, err := s.migrationRepos.ListBySourceRepo(ctx, sourceRepoKey)
	if err != nil {
		return errors.Wrap(err, "list migration repos by source repo")
	}
	for _, row := range rows {
		if row == nil || row.CampaignID == campaignID {
			continue
		}
		other, cerr := s.migrationCampaigns.Get(ctx, row.CampaignID)
		if cerr != nil {
			if errors.Is(cerr, repository.ErrNotFound) {
				continue
			}
			return errors.Wrap(cerr, "load conflicting migration campaign")
		}
		if isMigrationTerminalPhase(other.Phase) {
			continue
		}
		return migrationInvalid("source repo %s is already bound to migration campaign %s (phase=%s)",
			sourceRepoKey, other.Key, other.Phase)
	}
	return nil
}

func (s *Service) AddMigrationRepo(ctx context.Context, campaignID uint, req *model.AddMigrationRepoRequest) (*model.MigrationRepo, error) {
	c, err := s.GetMigrationCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	if c.Phase != model.MigrationPhasePrepare {
		return nil, migrationInvalid("repos can only be added while campaign phase=prepare (got %s)", c.Phase)
	}
	if req.SourceRepoKey == "" || req.TargetOwner == "" || req.TargetName == "" {
		return nil, migrationInvalid("source_repo_key, target_owner and target_name are required")
	}
	src, err := s.GetRepo(ctx, req.SourceRepoKey)
	if err != nil {
		return nil, err
	}
	if src.PlatformID != c.SourcePlatformID {
		return nil, migrationInvalid("source repo does not belong to the campaign source platform")
	}
	if normalizeMigrationProjectID(src.ProjectID) != normalizeMigrationProjectID(c.ProjectID) {
		return nil, migrationInvalid("source repo belongs to project %d, campaign belongs to project %d",
			normalizeMigrationProjectID(src.ProjectID), normalizeMigrationProjectID(c.ProjectID))
	}
	if _, err := s.migrationRepos.FindByCampaignAndSource(ctx, campaignID, req.SourceRepoKey); err == nil {
		return nil, migrationInvalid("source repo already exists in this campaign")
	} else if !errors.Is(err, repository.ErrNotFound) {
		return nil, err
	}
	if err := s.ensureMigrationSourceRepoUnbound(ctx, campaignID, req.SourceRepoKey); err != nil {
		return nil, err
	}
	mr := &model.MigrationRepo{
		CampaignID: campaignID, SourceRepoKey: req.SourceRepoKey,
		TargetOwner: req.TargetOwner, TargetName: req.TargetName,
		State: model.MigrationRepoStatePending,
	}
	if err := s.migrationRepos.Create(ctx, mr); err != nil {
		return nil, errors.Wrap(err, "create migration repo")
	}
	return mr, nil
}

// ListMigrationRepos 列出活动下的全部仓库对(campaign 不存在返回 ErrMigrationNotFound)。
func (s *Service) ListMigrationRepos(ctx context.Context, campaignID uint) ([]*model.MigrationRepo, error) {
	if _, err := s.GetMigrationCampaign(ctx, campaignID); err != nil {
		return nil, err
	}
	return s.migrationRepos.ListByCampaign(ctx, campaignID)
}

// GetMigrationRepo 按 ID 取搬迁仓库对;不存在映射为 ErrMigrationNotFound。
func (s *Service) GetMigrationRepo(ctx context.Context, repoID uint) (*model.MigrationRepo, error) {
	mr, err := s.migrationRepos.Get(ctx, repoID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrMigrationNotFound
		}
		return nil, err
	}
	return mr, nil
}

func (s *Service) ListMigrationRuns(ctx context.Context, campaignID, repoID uint, offset, limit int) ([]*model.MigrationRun, int64, error) {
	return s.migrationRuns.ListByCampaign(ctx, campaignID, repoID, offset, limit)
}

// setCampaignPhase 校验转换并 CAS 持久化阶段(同态幂等跳过;并发改阶段返回冲突)。
func (s *Service) setCampaignPhase(ctx context.Context, c *model.MigrationCampaign, to string) error {
	if c.Phase == to {
		return nil
	}
	if !migration.CanTransition(c.Phase, to) {
		return migrationInvalid("invalid migration phase transition %s -> %s", c.Phase, to)
	}
	now := time.Now()
	fields := map[string]any{}
	setStarted := to == model.MigrationPhaseDualWrite && c.StartedAt == nil
	if setStarted {
		fields["started_at"] = &now
	}
	setCompleted := to == model.MigrationPhaseCompleted
	if setCompleted {
		fields["completed_at"] = &now
	}
	ok, err := s.migrationCampaigns.UpdatePhaseCAS(ctx, c.ID, c.Phase, to, fields)
	if err != nil {
		return err
	}
	if !ok {
		return errors.Wrapf(ErrMigrationConflict,
			"campaign %d phase changed concurrently (expected %s -> %s)", c.ID, c.Phase, to)
	}
	if setStarted {
		c.StartedAt = &now
	}
	if setCompleted {
		c.CompletedAt = &now
	}
	c.Phase = to
	return nil
}

// startMigrationRun 记录一条运行中的 MigrationRun,返回运行记录。
func (s *Service) startMigrationRun(ctx context.Context, campaignID, repoID uint, kind, trigger string, summary string) (*model.MigrationRun, error) {
	now := time.Now()
	run := &model.MigrationRun{
		CampaignID: campaignID, RepoID: repoID, Kind: kind, Trigger: trigger,
		Status: model.MigrationRunStatusRunning, Summary: summary, StartedAt: &now,
	}
	if err := s.migrationRuns.Create(ctx, run); err != nil {
		return nil, errors.Wrap(err, "create migration run")
	}
	return run, nil
}

// finishMigrationRun 落终态与耗时。
func (s *Service) finishMigrationRun(ctx context.Context, run *model.MigrationRun, status, summary string, cause error) {
	now := time.Now()
	run.Status = status
	if summary != "" {
		run.Summary = summary
	}
	if cause != nil {
		run.Error = cause.Error()
	}
	run.FinishedAt = &now
	if run.StartedAt != nil {
		run.DurationMs = now.Sub(*run.StartedAt).Milliseconds()
	}
	_ = s.migrationRuns.Update(ctx, run)
}
