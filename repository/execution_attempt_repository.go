package repository

import (
	"context"
	"time"

	"github.com/oekit/pkg/errors"
	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ExecutionAttemptRepository 执行队列作业的逐次尝试历史(见 model.ExecutionAttempt)。
//
// 与 ExecutionJobRepository 的分工:作业表保有当前状态与计数;
// 本表只追加「每次认领→收尾」的不可变事实。worker 侧对自己尝试的收尾
// 是权威(无条件覆盖,含被 reaper 先标 lost 后又真实完成的罕见交错);
// reaper 侧只收「finished_at IS NULL」的悬挂行 —— 两类写路径互不抹杀。
type ExecutionAttemptRepository struct {
	base[model.ExecutionAttempt, uint]
}

func NewExecutionAttemptRepository(db *gorm.DB) *ExecutionAttemptRepository {
	return &ExecutionAttemptRepository{base: newBase[model.ExecutionAttempt, uint](db)}
}

// Start 记录一次尝试的开始(队列 Claim 成功后调用)。
// 幂等:(job_id, attempt_no) 唯一索引 + OnConflict DoNothing,
// 同一认领被重复记录时静默跳过。
func (d *ExecutionAttemptRepository) Start(ctx context.Context, jobID uint, attemptNo int, workerID, taskKey string) error {
	if jobID == 0 || attemptNo <= 0 {
		return errors.New("execution attempt: invalid jobID/attemptNo")
	}
	return d.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).
		Create(&model.ExecutionAttempt{
			JobID:     jobID,
			AttemptNo: attemptNo,
			TaskKey:   taskKey,
			WorkerID:  workerID,
			StartedAt: time.Now(),
			Result:    model.AttemptRunning,
		}).Error
}

// Finish 收尾一次尝试(worker 侧权威写,无条件覆盖 result/note):
// Claim 成功后无论走到哪条出口(完成/繁忙退避/失锁),都必须留下终态 ——
// 唯一不收尾的路径是 worker 在执行中崩溃/被杀,那由 reaper 的
// CloseUnfinished 补收(lost)。
func (d *ExecutionAttemptRepository) Finish(ctx context.Context, jobID uint, attemptNo int, result, note string) error {
	now := time.Now()
	return d.db.WithContext(ctx).Model(&model.ExecutionAttempt{}).
		Where("job_id = ? AND attempt_no = ?", jobID, attemptNo).
		Updates(map[string]any{
			"finished_at": now,
			"result":      result,
			"note":        note,
		}).Error
}

// CloseUnfinished 补收悬挂尝试(reaper 路径):作业已被接管放回或判毒丸,
// 原 worker 的尝试行停在 running。只动 finished_at IS NULL 的行 ——
// worker 在接管窗口内真实完成的尝试不被改写。
// poisonedIDs 中的作业标 poisoned,其余标 lost。
func (d *ExecutionAttemptRepository) CloseUnfinished(ctx context.Context, jobIDs, poisonedIDs []uint) error {
	if len(jobIDs) == 0 {
		return nil
	}
	poison := make(map[uint]struct{}, len(poisonedIDs))
	for _, id := range poisonedIDs {
		poison[id] = struct{}{}
	}
	lost := make([]uint, 0, len(jobIDs))
	for _, id := range jobIDs {
		if _, ok := poison[id]; ok {
			continue
		}
		lost = append(lost, id)
	}
	now := time.Now()
	if len(lost) > 0 {
		if err := d.db.WithContext(ctx).Model(&model.ExecutionAttempt{}).
			Where("job_id IN ? AND finished_at IS NULL", lost).
			Updates(map[string]any{
				"finished_at": now,
				"result":      model.AttemptLost,
				"note":        "lease expired: attempt reclaimed by reaper",
			}).Error; err != nil {
			return err
		}
	}
	if len(poison) > 0 {
		if err := d.db.WithContext(ctx).Model(&model.ExecutionAttempt{}).
			Where("job_id IN ? AND finished_at IS NULL", poisonedIDs).
			Updates(map[string]any{
				"finished_at": now,
				"result":      model.AttemptPoisoned,
				"note":        "max attempts exceeded (lease expired repeatedly)",
			}).Error; err != nil {
			return err
		}
	}
	return nil
}

// ListByJob 完整尝试历史(按次序)。验收:任一 job 可列出
// attempt_no / worker / 起止 / 结果(#55)。
func (d *ExecutionAttemptRepository) ListByJob(ctx context.Context, jobID uint) ([]model.ExecutionAttempt, error) {
	var rows []model.ExecutionAttempt
	err := d.db.WithContext(ctx).Where("job_id = ?", jobID).
		Order("attempt_no").Find(&rows).Error
	return rows, err
}

// ListByRun 按 run 反查尝试历史(#77):经 execution_jobs.run_id 两跳定位
// 该 run 的全部尝试行。直跑(非队列)路径无 job ⇒ 空集;毒丸路径
// RunID 为空 ⇒ 同样查不到(已知边界,调用方按「无队列执行记录」呈现)。
func (d *ExecutionAttemptRepository) ListByRun(ctx context.Context, runID uint) ([]model.ExecutionAttempt, error) {
	if runID == 0 {
		return nil, nil
	}
	var rows []model.ExecutionAttempt
	err := d.db.WithContext(ctx).
		Joins("JOIN execution_jobs j ON j.id = execution_attempts.job_id").
		Where("j.run_id = ?", runID).
		Order("execution_attempts.attempt_no").
		Find(&rows).Error
	return rows, err
}

// ListByTask 按任务聚合尝试历史(TD-9):作业本体清理后仍可查。
// limit<=0 按 200 截断(防单任务历史过大拖垮查询)。
func (d *ExecutionAttemptRepository) ListByTask(ctx context.Context, taskKey string, limit int) ([]model.ExecutionAttempt, error) {
	if taskKey == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	var rows []model.ExecutionAttempt
	err := d.db.WithContext(ctx).Where("task_key = ?", taskKey).
		Order("started_at DESC, id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// CleanupOlderThan 清理超过保留期的尝试历史(作业本体 7 天后清理,
// 尝试历史保留更久供审计,默认由调用方给 30 天)。
func (d *ExecutionAttemptRepository) CleanupOlderThan(ctx context.Context, olderThan time.Duration) (int64, error) {
	cutoff := time.Now().Add(-olderThan)
	res := d.db.WithContext(ctx).Where("started_at < ?", cutoff).Limit(1000).
		Delete(&model.ExecutionAttempt{})
	return res.RowsAffected, res.Error
}
