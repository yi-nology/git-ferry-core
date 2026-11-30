package model

import "time"

// 事件投递(event_deliveries)状态常量。
//
// outbox 的「已投递」此前是**事件级**标记:无法表达多消费者/多渠道的
// 独立确认与重试(#55)。升级为 consumer 级投递记录后:
//   - pending   未到终态:按 next_attempt_at 延迟重试(重启后仍生效);
//   - succeeded 该消费者已确认;
//   - exhausted 重试超预算,进入**人工可见终态**(不再自动重试,健康度
//     /OpsTodo 捕获,人工处置后可重置)。
const (
	DeliveryPending   = "pending"
	DeliverySucceeded = "succeeded"
	DeliveryExhausted = "exhausted"
)

// EventDelivery outbox 事件的 consumer 级投递确认
// (ROADMAP §3: event_deliveries(event_id, consumer_name, status, attempt, next_attempt_at))。
//
// 语义仍是 **at-least-once**:投递与「claim(记账)」两步分离,两个实例
// 同时重试同一投递时,CAS(attempt 计数)只放行一个,另一个本轮跳过;
// 但 claim 之后、确认之前崩溃 ⇒ 该次投递结果未知,backoff 到点后重投,
// 消费方必须幂等(与 outbox 既有契约一致)。
type EventDelivery struct {
	ID uint `json:"id" gorm:"primaryKey"`
	// EventID 对应 outbox_events.id。
	EventID uint `json:"eventId" gorm:"not null;uniqueIndex:uk_event_deliveries_event_consumer,priority:1;index"`
	// ConsumerName 消费者名(壳层注册的持久消费者身份,如 notify:octopus)。
	ConsumerName string `json:"consumerName" gorm:"size:128;not null;uniqueIndex:uk_event_deliveries_event_consumer,priority:2"`
	// Status ∈ Delivery* 常量。
	Status string `json:"status" gorm:"size:20;not null;default:pending;index"`
	// Attempt 已尝试次数(claim 成功即 +1,含进行中的那次)。
	Attempt int `json:"attempt" gorm:"not null;default:0"`
	// NextAttemptAt 最早可重试时间(not-before);nil = 立即可投。
	NextAttemptAt *time.Time `json:"nextAttemptAt" gorm:"index:idx_event_deliveries_due,priority:2"`
	// LastError 最近一次投递失败原因(观测面)。
	LastError string    `json:"lastError" gorm:"type:text"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (EventDelivery) TableName() string { return TableEventDeliveries }

// MaxDeliveryAttempts 单个消费者的投递重试预算:超过即 exhausted
// (人工可见终态)。预算只在「真的调用过消费回调且失败」时消耗;
// 消费者未注册(fn 缺失)不消耗预算,也不推进 next_attempt_at ——
// 进程重启窗口里投递暂停属正常态,由健康度的「停滞」观测捕获。
const MaxDeliveryAttempts = 8
