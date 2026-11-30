package repository

import (
	"context"
	"time"

	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DrillScheduleRepository DR 演练排程存储(见 model.DrillSchedule)。
//
// 触发推进与 sync_tasks 完全同型(#40):SeedNextFire 播种、
// ClaimDueFire 条件更新抢占(RowsAffected=1 者触发,多实例单胜者),
// 持有者退出后其它实例下一轮接手,不需要 leader election。
type DrillScheduleRepository struct {
	base[model.DrillSchedule, uint]
}

func NewDrillScheduleRepository(db *gorm.DB) *DrillScheduleRepository {
	return &DrillScheduleRepository{base: newBase[model.DrillSchedule, uint](db)}
}

// DB 暴露底层句柄(测试/事务用)。
func (d *DrillScheduleRepository) DB() *gorm.DB { return d.db }

// Upsert 创建或更新排程(cron 变更后重置 next_fire_at 重新播种)。
// TaskKey 为空串 = 全局计划(唯一键兜底并发创建)。
func (d *DrillScheduleRepository) Upsert(ctx context.Context, taskKey, cron string) error {
	now := time.Now()
	return d.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "task_key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"cron":          cron,
			"enabled":       true,
			"next_fire_at":  nil, // cron 变了,旧播种作废,调度器按新表达式重播种
			"last_error":    "",
			"updated_at":    now,
		}),
	}).Create(&model.DrillSchedule{TaskKey: taskKey, Cron: cron, Enabled: true}).Error
}

// SetEnabled 启停排程(停用后调度器不再触发,排程保留)。
func (d *DrillScheduleRepository) SetEnabled(ctx context.Context, taskKey string, enabled bool) error {
	updates := map[string]any{"enabled": enabled, "updated_at": time.Now()}
	if !enabled {
		updates["next_fire_at"] = nil
	}
	return d.db.WithContext(ctx).Model(&model.DrillSchedule{}).
		Where("task_key = ?", taskKey).Updates(updates).Error
}

// DeleteByTask 删除排程。
func (d *DrillScheduleRepository) DeleteByTask(ctx context.Context, taskKey string) error {
	return d.db.WithContext(ctx).Where("task_key = ?", taskKey).
		Delete(&model.DrillSchedule{}).Error
}

// List 全部排程(调度器扫描用,表小全量)。
func (d *DrillScheduleRepository) List(ctx context.Context) ([]model.DrillSchedule, error) {
	var rows []model.DrillSchedule
	err := d.db.WithContext(ctx).Order("task_key").Find(&rows).Error
	return rows, err
}

// SeedNextFire 播种下一次触发时间(仅当尚未播种,幂等)。
func (d *DrillScheduleRepository) SeedNextFire(ctx context.Context, id uint, next time.Time) (bool, error) {
	res := d.db.WithContext(ctx).Model(&model.DrillSchedule{}).
		Where("id = ? AND enabled = ? AND next_fire_at IS NULL", id, true).
		Update("next_fire_at", next)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// ClaimDueFire 抢占一次到点触发:条件更新 next_fire_at 推进到下一次,
// RowsAffected=1 的实例负责触发(多实例单胜者,持有者退出可接手)。
func (d *DrillScheduleRepository) ClaimDueFire(ctx context.Context, id uint, now, next time.Time) (bool, error) {
	res := d.db.WithContext(ctx).Model(&model.DrillSchedule{}).
		Where("id = ? AND enabled = ? AND next_fire_at IS NOT NULL AND next_fire_at <= ?",
			id, true, now).
		Update("next_fire_at", next)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// MarkResult 写最近一轮演练结果(观测面;失败摘要供 DR Dashboard 直显)。
func (d *DrillScheduleRepository) MarkResult(ctx context.Context, id uint, status, errMsg string) error {
	return d.db.WithContext(ctx).Model(&model.DrillSchedule{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"last_run_at": time.Now(),
			"last_status": status,
			"last_error":  errMsg,
		}).Error
}
