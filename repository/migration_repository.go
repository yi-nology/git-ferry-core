package repository

import (
	"context"
	"time"

	"github.com/oekit/pkg/contextx"
	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type MigrationCampaignRepository struct {
	base[model.MigrationCampaign, uint]
}

func NewMigrationCampaignRepository(db *gorm.DB) *MigrationCampaignRepository {
	return &MigrationCampaignRepository{base: newBase[model.MigrationCampaign, uint](db)}
}

func (r *MigrationCampaignRepository) Create(ctx context.Context, c *model.MigrationCampaign) error {
	return r.create(ctx, c)
}
func (r *MigrationCampaignRepository) Get(ctx context.Context, id uint) (*model.MigrationCampaign, error) {
	return r.getByID(ctx, id)
}
func (r *MigrationCampaignRepository) FindByKey(ctx context.Context, key string) (*model.MigrationCampaign, error) {
	return r.getByCondition(ctx, "`key` = ?", key)
}
func (r *MigrationCampaignRepository) Update(ctx context.Context, c *model.MigrationCampaign) error {
	return r.update(ctx, c)
}
func (r *MigrationCampaignRepository) UpdateFields(ctx context.Context, id uint, fields map[string]any) error {
	_, err := r.updateFields(ctx, id, fields)
	return err
}

// UpdatePhaseCAS 条件更新阶段:只有当前阶段仍为 from 时才写入 to(可附额外字段)。
// 返回 (true,nil) 表示命中 1 行;阶段已被并发修改返回 (false,nil) 由调用方报冲突。
func (r *MigrationCampaignRepository) UpdatePhaseCAS(ctx context.Context, id uint, from, to string, fields map[string]any) (bool, error) {
	updates := make(map[string]any, len(fields)+1)
	for k, v := range fields {
		updates[k] = v
	}
	updates["phase"] = to
	res := r.db.WithContext(contextx.OrBackground(ctx)).Model(&model.MigrationCampaign{}).
		Where("id = ? AND phase = ?", id, from).
		Updates(updates)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}
func (r *MigrationCampaignRepository) List(ctx context.Context, projectID uint, offset, limit int) ([]*model.MigrationCampaign, int64, error) {
	page := DefaultPagination(offset, limit)
	q := r.db.WithContext(ctx).Model(&model.MigrationCampaign{})
	if projectID > 0 {
		q = q.Where("project_id = ?", projectID)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []*model.MigrationCampaign
	if err := q.Order("id DESC").Offset(page.Offset).Limit(page.Limit).Find(&out).Error; err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

type MigrationRepoRepository struct {
	base[model.MigrationRepo, uint]
}

func NewMigrationRepoRepository(db *gorm.DB) *MigrationRepoRepository {
	return &MigrationRepoRepository{base: newBase[model.MigrationRepo, uint](db)}
}

func (r *MigrationRepoRepository) Create(ctx context.Context, m *model.MigrationRepo) error {
	return r.create(ctx, m)
}
func (r *MigrationRepoRepository) Get(ctx context.Context, id uint) (*model.MigrationRepo, error) {
	return r.getByID(ctx, id)
}
func (r *MigrationRepoRepository) FindByCampaignAndSource(ctx context.Context, campaignID uint, sourceRepoKey string) (*model.MigrationRepo, error) {
	return r.getByCondition(ctx, "campaign_id = ? AND source_repo_key = ?", campaignID, sourceRepoKey)
}
func (r *MigrationRepoRepository) ListByCampaign(ctx context.Context, campaignID uint) ([]*model.MigrationRepo, error) {
	var out []*model.MigrationRepo
	err := r.db.WithContext(ctx).Where("campaign_id = ?", campaignID).Order("id ASC").Find(&out).Error
	return out, err
}

// ListActive 列出处于双写/校验/切换阶段的仓库对(M2 事件投递/回扫/门禁候选)。
func (r *MigrationRepoRepository) ListActive(ctx context.Context) ([]*model.MigrationRepo, error) {
	var out []*model.MigrationRepo
	err := r.db.WithContext(contextx.OrBackground(ctx)).
		Where("state IN ?", []string{
			model.MigrationPhaseDualWrite, model.MigrationPhaseVerifying, model.MigrationPhaseCutover,
		}).
		Order("id ASC").Find(&out).Error
	return out, err
}

// ListBySourceRepo 按源仓库键列出全部活动内的仓库对(跨活动查历史/冲突)。
func (r *MigrationRepoRepository) ListBySourceRepo(ctx context.Context, sourceRepoKey string) ([]*model.MigrationRepo, error) {
	var out []*model.MigrationRepo
	err := r.db.WithContext(contextx.OrBackground(ctx)).
		Where("source_repo_key = ?", sourceRepoKey).
		Order("id ASC").Find(&out).Error
	return out, err
}
func (r *MigrationRepoRepository) UpdateFields(ctx context.Context, id uint, fields map[string]any) error {
	_, err := r.updateFields(ctx, id, fields)
	return err
}

type MigrationRunRepository struct {
	base[model.MigrationRun, uint]
}

func NewMigrationRunRepository(db *gorm.DB) *MigrationRunRepository {
	return &MigrationRunRepository{base: newBase[model.MigrationRun, uint](db)}
}

func (r *MigrationRunRepository) Create(ctx context.Context, run *model.MigrationRun) error {
	return r.create(ctx, run)
}
func (r *MigrationRunRepository) Update(ctx context.Context, run *model.MigrationRun) error {
	return r.update(ctx, run)
}
func (r *MigrationRunRepository) ListByCampaign(ctx context.Context, campaignID, repoID uint, offset, limit int) ([]*model.MigrationRun, int64, error) {
	page := DefaultPagination(offset, limit)
	q := r.db.WithContext(ctx).Model(&model.MigrationRun{}).Where("campaign_id = ?", campaignID)
	if repoID > 0 {
		q = q.Where("repo_id = ?", repoID)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []*model.MigrationRun
	if err := q.Order("id DESC").Offset(page.Offset).Limit(page.Limit).Find(&out).Error; err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// MigrationWaiverRepository 元数据豁免仓储(表 migration_waivers)。
// 唯一键 (repo_id, category, key);Upsert 命中冲突时更新 reason/waived_by。
type MigrationWaiverRepository struct {
	base[model.MigrationWaiver, uint]
}

func NewMigrationWaiverRepository(db *gorm.DB) *MigrationWaiverRepository {
	return &MigrationWaiverRepository{base: newBase[model.MigrationWaiver, uint](db)}
}

// Upsert 登记/刷新豁免:同 (repo_id, category, key) 已存在时更新 reason/waived_by。
func (r *MigrationWaiverRepository) Upsert(ctx context.Context, w *model.MigrationWaiver) error {
	return r.db.WithContext(contextx.OrBackground(ctx)).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "repo_id"}, {Name: "category"}, {Name: "key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"reason":    w.Reason,
			"waived_by": w.WaivedBy,
		}),
	}).Create(w).Error
}

// ListByRepo 列出某仓库对下的全部豁免。
func (r *MigrationWaiverRepository) ListByRepo(ctx context.Context, repoID uint) ([]*model.MigrationWaiver, error) {
	var out []*model.MigrationWaiver
	err := r.db.WithContext(contextx.OrBackground(ctx)).
		Where("repo_id = ?", repoID).Order("id ASC").Find(&out).Error
	return out, err
}

// Delete 撤销指定豁免(repo_id, category, key);不存在时静默成功。
func (r *MigrationWaiverRepository) Delete(ctx context.Context, repoID uint, category, key string) error {
	return r.db.WithContext(contextx.OrBackground(ctx)).
		Where("repo_id = ? AND category = ? AND `key` = ?", repoID, category, key).
		Delete(&model.MigrationWaiver{}).Error
}

// MigrationEventJobRepository 元数据增量事件/回扫作业持久队列。
type MigrationEventJobRepository struct {
	base[model.MigrationEventJob, uint]
}

func NewMigrationEventJobRepository(db *gorm.DB) *MigrationEventJobRepository {
	return &MigrationEventJobRepository{base: newBase[model.MigrationEventJob, uint](db)}
}

// EnqueueEvent 事件作业入队:(repo_id, event_id) 冲突 DoNothing,返回是否新插入。
func (r *MigrationEventJobRepository) EnqueueEvent(ctx context.Context, job *model.MigrationEventJob) (bool, error) {
	if job.Status == "" {
		job.Status = model.MigrationEventStatusPending
	}
	res := r.db.WithContext(contextx.OrBackground(ctx)).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "repo_id"}, {Name: "event_id"}},
		DoNothing: true,
	}).Create(job)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// EnqueueSweep 回扫作业入队(无 event_id 唯一约束,允许多条)。
func (r *MigrationEventJobRepository) EnqueueSweep(ctx context.Context, job *model.MigrationEventJob) error {
	if job.Status == "" {
		job.Status = model.MigrationEventStatusPending
	}
	return r.db.WithContext(contextx.OrBackground(ctx)).Create(job).Error
}

// migrationEventClaimCond 可认领判据(需绑定 6 个参数:pending, failed, now, running, now):
//   - pending/failed 且 next_attempt_at 为空或已到点;
//   - running 且 lease_until 已过期(崩溃/驱逐后接管)。
const migrationEventClaimCond = "((status IN (?, ?) AND (next_attempt_at IS NULL OR next_attempt_at <= ?)) OR (status = ? AND lease_until IS NOT NULL AND lease_until < ?))"

// migrationSweepJobLease 回扫作业最小租约:全量元数据回扫可能远超事件作业,
// 避免运行中被其它 worker 误判过期接管。
const migrationSweepJobLease = 30 * time.Minute

// migrationLeaseForKind 按作业类型取租约:回扫至少 30m,事件沿用调用方给定租约。
func migrationLeaseForKind(kind string, base time.Duration) time.Duration {
	if kind == model.MigrationEventKindSweep && base < migrationSweepJobLease {
		return migrationSweepJobLease
	}
	return base
}

// HasActiveSweep 判断仓库对是否已有待执行/执行中的回扫作业(pending/running),
// 避免调度周期重复入队回扫。
func (r *MigrationEventJobRepository) HasActiveSweep(ctx context.Context, repoID uint) (bool, error) {
	var n int64
	err := r.db.WithContext(contextx.OrBackground(ctx)).Model(&model.MigrationEventJob{}).
		Where("repo_id = ? AND kind = ? AND status IN ?", repoID, model.MigrationEventKindSweep,
			[]string{model.MigrationEventStatusPending, model.MigrationEventStatusRunning}).
		Count(&n).Error
	return n > 0, err
}

// ClaimDue 认领到期的元数据事件作业:按 id 顺序取候选,逐条条件 UPDATE CAS
// 成 running + owner + lease_until + attempt+1;CAS 失败(被并发认领/状态已变
// 或租约被续)的跳过。返回本次认领成功的作业(内存态与库内一致)。
func (r *MigrationEventJobRepository) ClaimDue(ctx context.Context, owner string, now time.Time, lease time.Duration, limit int) ([]*model.MigrationEventJob, error) {
	page := DefaultPagination(0, limit)
	db := r.db.WithContext(contextx.OrBackground(ctx))
	var candidates []*model.MigrationEventJob
	if err := db.Where(migrationEventClaimCond,
		model.MigrationEventStatusPending, model.MigrationEventStatusFailed, now,
		model.MigrationEventStatusRunning, now).
		Order("id ASC").Limit(page.Limit).Find(&candidates).Error; err != nil {
		return nil, err
	}
	claimed := make([]*model.MigrationEventJob, 0, len(candidates))
	for _, job := range candidates {
		leaseUntil := now.Add(migrationLeaseForKind(job.Kind, lease))
		res := db.Model(&model.MigrationEventJob{}).
			Where("id = ? AND "+migrationEventClaimCond,
				job.ID,
				model.MigrationEventStatusPending, model.MigrationEventStatusFailed, now,
				model.MigrationEventStatusRunning, now).
			Updates(map[string]any{
				"status":      model.MigrationEventStatusRunning,
				"owner":       owner,
				"lease_until": leaseUntil,
				"attempt":     gorm.Expr("attempt + 1"),
			})
		if res.Error != nil {
			return claimed, res.Error
		}
		if res.RowsAffected != 1 {
			continue
		}
		job.Status = model.MigrationEventStatusRunning
		job.Owner = owner
		job.LeaseUntil = &leaseUntil
		job.Attempt++
		claimed = append(claimed, job)
	}
	return claimed, nil
}

// migrationJobClaimFence 条件更新必须匹配当前认领者与 attempt(每次 ClaimDue
// attempt+1):租约过期被其它 worker 接管后,旧 worker 的 Complete/Requeue/Release
// 因 fence 不匹配成为 no-op,不能覆盖新认领者状态。
const migrationJobClaimFence = "id = ? AND status = ? AND owner = ? AND attempt = ?"

// Complete 完成作业:置 succeeded,清 lease_until 与 last_error。
// fence 不匹配(认领已被接管)时 no-op。
func (r *MigrationEventJobRepository) Complete(ctx context.Context, jobID uint, owner string, attempt int) error {
	return r.db.WithContext(contextx.OrBackground(ctx)).Model(&model.MigrationEventJob{}).
		Where(migrationJobClaimFence, jobID, model.MigrationEventStatusRunning, owner, attempt).
		Updates(map[string]any{
			"status":      model.MigrationEventStatusSucceeded,
			"lease_until": nil,
			"last_error":  "",
		}).Error
}

// ReleaseClaim 归还已认领但未处理完的作业(进程停机/取消):回到 pending、
// 清 owner/lease/next_attempt_at,并回退本次 claim 的 attempt(不消耗重试预算)。
// fence 不匹配时 no-op。
func (r *MigrationEventJobRepository) ReleaseClaim(ctx context.Context, jobID uint, owner string, attempt int) error {
	return r.db.WithContext(contextx.OrBackground(ctx)).Model(&model.MigrationEventJob{}).
		Where(migrationJobClaimFence, jobID, model.MigrationEventStatusRunning, owner, attempt).
		Updates(map[string]any{
			"status":          model.MigrationEventStatusPending,
			"owner":           "",
			"lease_until":     nil,
			"next_attempt_at": nil,
			"attempt":         gorm.Expr("CASE WHEN attempt > 0 THEN attempt - 1 ELSE 0 END"),
		}).Error
}

// RequeueOrExhaust 失败后重排:attempt >= MaxAttempts 进入 exhausted 终态;
// 否则回到 pending,next_attempt_at = now + 30s*2^(attempt-1)(封顶 10m),
// 记录 last_error 并清空 owner/lease_until。fence 不匹配时 no-op。
func (r *MigrationEventJobRepository) RequeueOrExhaust(ctx context.Context, jobID uint, owner string, attempt int, cause error, now time.Time) error {
	db := r.db.WithContext(contextx.OrBackground(ctx))
	msg := ""
	if cause != nil {
		msg = cause.Error()
	}
	if attempt >= model.MigrationEventMaxAttempts {
		return db.Model(&model.MigrationEventJob{}).
			Where(migrationJobClaimFence, jobID, model.MigrationEventStatusRunning, owner, attempt).
			Updates(map[string]any{
				"status":      model.MigrationEventStatusExhausted,
				"last_error":  msg,
				"owner":       "",
				"lease_until": nil,
			}).Error
	}
	return db.Model(&model.MigrationEventJob{}).
		Where(migrationJobClaimFence, jobID, model.MigrationEventStatusRunning, owner, attempt).
		Updates(map[string]any{
			"status":          model.MigrationEventStatusPending,
			"next_attempt_at": now.Add(migrationEventRetryBackoff(attempt)),
			"last_error":      msg,
			"owner":           "",
			"lease_until":     nil,
		}).Error
}

// migrationEventRetryBackoff 指数退避:30s * 2^(attempt-1),上限 10m。
func migrationEventRetryBackoff(attempt int) time.Duration {
	const (
		base = 30 * time.Second
		max  = 10 * time.Minute
	)
	if attempt < 1 {
		attempt = 1
	}
	d := base
	for i := 1; i < attempt; i++ {
		d *= 2
		if d >= max {
			return max
		}
	}
	if d > max {
		return max
	}
	return d
}

// ListByRepo 列出某仓库对的事件作业(按 id 倒序,limit 走统一分页口径)。
func (r *MigrationEventJobRepository) ListByRepo(ctx context.Context, repoID uint, limit int) ([]*model.MigrationEventJob, error) {
	page := DefaultPagination(0, limit)
	var out []*model.MigrationEventJob
	err := r.db.WithContext(contextx.OrBackground(ctx)).
		Where("repo_id = ?", repoID).Order("id DESC").Limit(page.Limit).Find(&out).Error
	return out, err
}
