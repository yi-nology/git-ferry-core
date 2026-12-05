package repository

import (
	"context"
	"time"

	"github.com/oekit/pkg/errors"
	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrDeliveryResultConflict 结果写入未命中预期行:行不存在 / 已终态 /
// attempt 已被更新的认领推进(过期回调)。调用方据此留痕 —— 不得当作
// 成功,否则事件可能永远停在 pending。
var ErrDeliveryResultConflict = errors.New("event delivery result conflict: row not pending at expected attempt")

// EventDeliveryRepository outbox 事件的 consumer 级投递确认(见 model.EventDelivery)。
//
// 重试协议(两步,CAS 单胜者):
//  1. ClaimDue —— 条件记账:status=pending 且到点(next_attempt_at)且预算
//     未耗尽,attempt+1 并按调用方给的退避预写下次时间。attempt 相等性
//     (乐观锁)保证多实例并发重试只有一个胜者;
//  2. MarkResult —— 投递回调返回后写结果:成功 ⇒ succeeded;
//     失败 ⇒ last_error,预算耗尽(第 MaxDeliveryAttempts 次)⇒ exhausted
//     (人工可见终态,不再自动重试)。
//
// claim 与 mark 之间崩溃 ⇒ 该次投递结果未知,backoff 到点后重投
// (at-least-once,消费方幂等 —— 与 outbox 既有契约一致)。
type EventDeliveryRepository struct {
	base[model.EventDelivery, uint]
}

func NewEventDeliveryRepository(db *gorm.DB) *EventDeliveryRepository {
	return &EventDeliveryRepository{base: newBase[model.EventDelivery, uint](db)}
}

// DB 暴露底层句柄(测试/事务用)。
func (d *EventDeliveryRepository) DB() *gorm.DB { return d.db }

// EnsureRows 为事件的当前消费者集合补建投递行(幂等,OnConflict DoNothing):
// 首次接触该事件的消费者在这里获得自己的确认行。
func (d *EventDeliveryRepository) EnsureRows(ctx context.Context, eventID uint, consumers []string) error {
	if eventID == 0 || len(consumers) == 0 {
		return nil
	}
	rows := make([]model.EventDelivery, 0, len(consumers))
	for _, name := range consumers {
		if name == "" {
			continue
		}
		rows = append(rows, model.EventDelivery{EventID: eventID, ConsumerName: name, Status: model.DeliveryPending})
	}
	if len(rows) == 0 {
		return nil
	}
	return d.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}

// ClaimDue 认领一次到期重试:返回是否抢到(多实例单胜者)。
// 抢到时 attempt 已 +1,next_attempt_at 已按 nextDelay 预写。
// 未抢到的情形:已是终态 / 未到点 / 预算耗尽 / 被其它实例抢先。
func (d *EventDeliveryRepository) ClaimDue(ctx context.Context, id uint, now time.Time, nextDelay time.Duration) (bool, error) {
	var row model.EventDelivery
	if err := d.db.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	if row.Status != model.DeliveryPending || row.Attempt >= model.MaxDeliveryAttempts {
		return false, nil
	}
	if row.NextAttemptAt != nil && row.NextAttemptAt.After(now) {
		return false, nil
	}
	res := d.db.WithContext(ctx).Model(&model.EventDelivery{}).
		Where("id = ? AND status = ? AND attempt = ?", id, model.DeliveryPending, row.Attempt).
		Updates(map[string]any{
			"attempt":         row.Attempt + 1,
			"next_attempt_at": now.Add(nextDelay),
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// MarkResult 写投递结果。success ⇒ succeeded;失败 ⇒ last_error,
// 且本次是最后一次预算(attempt 已达 Max)⇒ exhausted。
//
// id 是 **event_deliveries.id**(不是 outbox_events.id)。CAS 条件 =
// id + attempt + status=pending:
//   - attempt 相等性拦截过期回调(上一轮 claim 的结果不得覆盖新一轮);
//   - RowsAffected==0 返回 ErrDeliveryResultConflict —— 静默更新 0 行
//     会让调用方误以为结果已落库,事件却永远停在 pending。
func (d *EventDeliveryRepository) MarkResult(ctx context.Context, id uint, attempt int, success bool, errMsg string) error {
	updates := map[string]any{"updated_at": time.Now()}
	if success {
		updates["status"] = model.DeliverySucceeded
		updates["last_error"] = ""
	} else {
		updates["last_error"] = errMsg
		if attempt >= model.MaxDeliveryAttempts {
			updates["status"] = model.DeliveryExhausted
		}
	}
	res := d.db.WithContext(ctx).Model(&model.EventDelivery{}).
		Where("id = ? AND attempt = ? AND status = ?", id, attempt, model.DeliveryPending).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.Wrapf(ErrDeliveryResultConflict, "id=%d attempt=%d", id, attempt)
	}
	return nil
}

// ListByEvent 事件的全部消费者投递行。
func (d *EventDeliveryRepository) ListByEvent(ctx context.Context, eventID uint) ([]model.EventDelivery, error) {
	var rows []model.EventDelivery
	err := d.db.WithContext(ctx).Where("event_id = ?", eventID).Order("id").Find(&rows).Error
	return rows, err
}

// DeliveryCounts 投递观测计数:pending(未终态)/ exhausted(超预算人工可见)/
// stalled(停滞:pending 且 updated_at 早于 stalledFor —— 消费者长期未注册
// 或重试连续失败,均属「无进展」,健康度捕获,#55)。
func (d *EventDeliveryRepository) DeliveryCounts(ctx context.Context, stalledFor time.Duration) (pending, exhausted, stalled int64, err error) {
	now := time.Now()
	if err = d.db.WithContext(ctx).Model(&model.EventDelivery{}).
		Where("status = ?", model.DeliveryPending).Count(&pending).Error; err != nil {
		return
	}
	if err = d.db.WithContext(ctx).Model(&model.EventDelivery{}).
		Where("status = ?", model.DeliveryExhausted).Count(&exhausted).Error; err != nil {
		return
	}
	err = d.db.WithContext(ctx).Model(&model.EventDelivery{}).
		Where("status = ? AND updated_at < ?", model.DeliveryPending, now.Add(-stalledFor)).
		Count(&stalled).Error
	return
}

// ResetExhausted 人工处置后重置超预算投递(回到 pending,预算重新计)。
// 返回重置条数。
func (d *EventDeliveryRepository) ResetExhausted(ctx context.Context) (int64, error) {
	res := d.db.WithContext(ctx).Model(&model.EventDelivery{}).
		Where("status = ?", model.DeliveryExhausted).
		Updates(map[string]any{
			"status":          model.DeliveryPending,
			"attempt":         0,
			"next_attempt_at": nil,
			"last_error":      "",
		})
	return res.RowsAffected, res.Error
}

// CleanupTerminal 清理超过保留期的终态投递行(事件本体 24h 后清理,
// 确认行跟随,防表无限增长)。
func (d *EventDeliveryRepository) CleanupTerminal(ctx context.Context, olderThan time.Duration) (int64, error) {
	cutoff := time.Now().Add(-olderThan)
	res := d.db.WithContext(ctx).
		Where("status IN (?, ?) AND updated_at < ?", model.DeliverySucceeded, model.DeliveryExhausted, cutoff).
		Limit(1000).Delete(&model.EventDelivery{})
	return res.RowsAffected, res.Error
}
