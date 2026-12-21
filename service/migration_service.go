package service

import (
	"context"
	"strings"
	"time"

	"github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/stringx"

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
	if src.InstanceURL == tgt.InstanceURL {
		return nil, migrationInvalid("source and target are the same GitLab instance; same-instance transfer is out of M1 scope")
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
	projectID := req.ProjectID
	if projectID == 0 {
		projectID = model.DefaultProjectID
	}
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
	c, err := s.GetMigrationCampaign(ctx, id)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Name) != "" {
		c.Name = req.Name
	}
	c.Description = req.Description
	if err := s.migrationCampaigns.Update(ctx, c); err != nil {
		return nil, err
	}
	return c, nil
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
	if _, err := s.migrationRepos.FindByCampaignAndSource(ctx, campaignID, req.SourceRepoKey); err == nil {
		return nil, migrationInvalid("source repo already exists in this campaign")
	} else if !errors.Is(err, repository.ErrNotFound) {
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

func (s *Service) ListMigrationRuns(ctx context.Context, campaignID, repoID uint, offset, limit int) ([]*model.MigrationRun, int64, error) {
	return s.migrationRuns.ListByCampaign(ctx, campaignID, repoID, offset, limit)
}

// setCampaignPhase 校验转换并持久化阶段(同态幂等跳过)。
func (s *Service) setCampaignPhase(ctx context.Context, c *model.MigrationCampaign, to string) error {
	if c.Phase == to {
		return nil
	}
	if !migration.CanTransition(c.Phase, to) {
		return migrationInvalid("invalid migration phase transition %s -> %s", c.Phase, to)
	}
	now := time.Now()
	fields := map[string]any{"phase": to}
	if to == model.MigrationPhaseDualWrite && c.StartedAt == nil {
		fields["started_at"] = &now
		c.StartedAt = &now
	}
	if to == model.MigrationPhaseCompleted {
		fields["completed_at"] = &now
		c.CompletedAt = &now
	}
	if err := s.migrationCampaigns.UpdateFields(ctx, c.ID, fields); err != nil {
		return err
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
