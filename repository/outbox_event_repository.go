package repository

import (
	"context"
	"time"

	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
)

// OutboxEventRepository 事务外发盒存储(见 model.OutboxEvent)。
type OutboxEventRepository struct {
	base[model.OutboxEvent, uint]
}

func NewOutboxEventRepository(db *gorm.DB) *OutboxEventRepository {
	return &OutboxEventRepository{base: newBase[model.OutboxEvent, uint](db)}
}

// DB 暴露底层句柄(测试/事务用)。
func (d *OutboxEventRepository) DB() *gorm.DB { return d.db }

// CreateInTx 在既有事务里写事件 —— **必须与业务写入同事务**,
// 否则 outbox 就退化成「先写库再写事件」的两阶段,崩溃窗口原样存在。
func (d *OutboxEventRepository) CreateInTx(ctx context.Context, tx *gorm.DB, ev *model.OutboxEvent) error {
	return tx.Create(ev).Error
}

// Create 独立落一条事件(无事务上下文的告警类事件用;崩溃在落库前的
// 窗口由业务侧的事实行兜底可见,调用方注释需声明兜底)。
func (d *OutboxEventRepository) Create(ctx context.Context, ev *model.OutboxEvent) error {
	return d.db.WithContext(ctx).Create(ev).Error
}

// ListDue 取待派发事件:未标记已发布且 created_at <= before(宽限截止)。
// 按 ID 升序(落库序=因果序),limit 防一次性吞太多。
func (d *OutboxEventRepository) ListDue(ctx context.Context, limit int, before time.Time) ([]model.OutboxEvent, error) {
	var evs []model.OutboxEvent
	err := d.db.WithContext(ctx).Where("published_at IS NULL AND created_at <= ?", before).
		Order("id").Limit(limit).Find(&evs).Error
	return evs, err
}

// MarkPublished 批量标记已投递(派发成功后调用)。
func (d *OutboxEventRepository) MarkPublished(ctx context.Context, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	return d.db.WithContext(ctx).Model(&model.OutboxEvent{}).
		Where("id IN ?", ids).
		Update("published_at", time.Now()).Error
}

// MarkPublishedByRun 按 run_id 标记已投递 —— 快速路径(进程内订阅已投)
// 用它把 outbox 行闭环,避免派发器宽限期后重复投递。
// 一个 run 只完成一次 ⇒ run_id 唯一定位一条事件。
func (d *OutboxEventRepository) MarkPublishedByRun(ctx context.Context, runID uint) error {
	return d.db.WithContext(ctx).Model(&model.OutboxEvent{}).
		Where("run_id = ? AND published_at IS NULL", runID).
		Update("published_at", time.Now()).Error
}

// FindIDByRun 按 run_id 定位事件 ID(run.completed 每事件恰一条)。
// consumer 级投递确认(event_deliveries,#55)以事件 ID 为外键,
// 快速路径只有 run_id ⇒ 先换 ID。找不到返回 ErrNotFound。
func (d *OutboxEventRepository) FindIDByRun(ctx context.Context, runID uint) (uint, error) {
	var ev model.OutboxEvent
	if err := d.db.WithContext(ctx).Select("id").
		Where("run_id = ?", runID).First(&ev).Error; err != nil {
		return 0, err
	}
	return ev.ID, nil
}

// ExistsRecentTopicTask 去重查询:同 topic+task_key 在窗口内是否已有事件
// (RPO 告警节流用,#76——同一任务一个窗口最多告警一次;at-least-once 下
// 两实例并发首报可能双发,窗口查询把概率压到忽略不计)。
func (d *OutboxEventRepository) ExistsRecentTopicTask(ctx context.Context, topic, taskKey string, window time.Duration) (bool, error) {
	var n int64
	err := d.db.WithContext(ctx).Model(&model.OutboxEvent{}).
		Where("topic = ? AND task_key = ? AND created_at > ?", topic, taskKey, time.Now().Add(-window)).
		Count(&n).Error
	return n > 0, err
}

// CleanupPublished 删除已发布且超过保留期的事件,防表无限增长。
func (d *OutboxEventRepository) CleanupPublished(ctx context.Context, olderThan time.Duration) (int64, error) {
	cutoff := time.Now().Add(-olderThan)
	res := d.db.WithContext(ctx).
		Where("published_at IS NOT NULL AND published_at < ?", cutoff).
		Limit(1000).Delete(&model.OutboxEvent{})
	return res.RowsAffected, res.Error
}

// CountUnpublished 未发布事件数(健康观测用)。
func (d *OutboxEventRepository) CountUnpublished(ctx context.Context) (int64, error) {
	var n int64
	err := d.db.WithContext(ctx).Model(&model.OutboxEvent{}).
		Where("published_at IS NULL").Count(&n).Error
	return n, err
}
