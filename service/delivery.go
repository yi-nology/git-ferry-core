package service

import (
	"context"
	"time"

	"github.com/oekit/concurrency/retry"
	"github.com/oekit/logx"
	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/git-ferry-core/model"
)

const (
	deliveryBackoffInitial = 30 * time.Second // 首次重试延迟
	deliveryBackoffMax     = 10 * time.Minute // 封顶
)

// ===== 持久消费者与 consumer 级投递确认(#55) =====
//
// outbox 的「已投递」此前是事件级标记:多消费者/多渠道无法独立确认,
// 通知渠道失败没有独立重试闭环。本文件引入**具名持久消费者**:
//
//	SubscribeRunsDurable("notify:octopus", func(RunEvent) error)
//
// 每个消费者对每条事件在 event_deliveries 里有一行独立确认
// (status/attempt/next_attempt_at),失败按退避延迟重试直至终态
// (成功或 exhausted 人工可见);行落库 ⇒ 进程重启后重试仍生效。
//
// 语义边界(与 outbox 既有契约一致):
//   - at-least-once:claim(记账)与投递回调两步分离,回调成功后、
//     确认落库前崩溃 ⇒ backoff 到点重投,消费方必须幂等;
//   - 多实例并发重试同一投递:CAS(attempt 相等性)单胜者,败者本轮跳过;
//   - 消费者未注册(进程重启窗口):不消耗预算、不推进 next_attempt_at,
//     停滞由 DeliveryCounts(stalled)与健康度捕获,注册恢复后自动续投。

// deliveryBackoff 重试退避:30s 起指数增长,封顶 10 分钟。
// 8 次预算(MaxDeliveryAttempts)覆盖 ~40 分钟的渠道抖动,
// 仍不成功 ⇒ exhausted 人工可见(继续盲重只放大渠道压力)。
// 收敛到 oekit retry.SaturatedBackoff(单源:指数公式+封顶+溢出护栏只有一份),
// attempt 语义与旧手写版逐位一致(1-based:第 attempt 次失败的退避)。
func deliveryBackoff(attempt int) time.Duration {
	return retry.SaturatedBackoff(deliveryBackoffInitial, deliveryBackoffMax, attempt)
}

// deliveryStalledFor 「投递停滞」判定阈值:pending 且 updated_at 早于该值
// = 无进展(消费者长期未注册 / 一直失败未到 exhausted)。健康度与
// OpsTodo 捕获(#55:次数超预算、投递停滞可被 runwatch/健康度捕获)。
const deliveryStalledFor = 15 * time.Minute

// durableConsumer 具名持久消费者:回调返回 error = 本次投递失败
// (进退避重试),nil = 已确认。
type durableConsumer struct {
	name string
	fn   func(RunEvent) error
}

// SubscribeRunsDurable 注册具名持久消费者,返回取消函数(幂等)。
// 与 SubscribeRuns 的差异:
//   - 回调签名带 error:失败会进 event_deliveries 的延迟重试闭环;
//   - 投递可跨进程重启恢复(行落库),不依赖订阅者始终在线;
//   - 每消费者独立确认:某渠道失败不影响其它渠道的事件闭环。
//
// 回调在派发方 goroutine 内**同步**执行(要异步就自己起 worker),
// 慢回调会拖慢派发轮 —— 通知类回调请保持快速失败(带超时)。
func (s *Service) SubscribeRunsDurable(name string, fn func(RunEvent) error) (cancel func()) {
	if name == "" || fn == nil {
		return func() {}
	}
	s.durableMu.Lock()
	s.durableConsumers[name] = fn
	s.durableMu.Unlock()
	return func() {
		s.durableMu.Lock()
		delete(s.durableConsumers, name)
		s.durableMu.Unlock()
	}
}

// snapshotDurableConsumers 快照当前具名消费者(持锁最短化)。
func (s *Service) snapshotDurableConsumers() []durableConsumer {
	s.durableMu.Lock()
	defer s.durableMu.Unlock()
	if len(s.durableConsumers) == 0 {
		return nil
	}
	out := make([]durableConsumer, 0, len(s.durableConsumers))
	for name, fn := range s.durableConsumers {
		out = append(out, durableConsumer{name: name, fn: fn})
	}
	return out
}

// deliverDurableOnEvent 对一条 outbox 事件做 consumer 级投递:
//   - 为当前注册的消费者补建确认行(首次接触);
//   - 对到期 pending 行 claim → 同步投递 → MarkResult;
//   - 返回 (audience, allTerminal):audience=消费者行数(含历史 pending),
//     allTerminal=没有 pending 行(全部 succeeded/exhausted)。
//
// payload 是投给消费者的 RunEvent:快速路径带执行内存快照;派发器重投
// 路径带按 RunID 从库恢复的 run 快照(run 已清理时用 outbox 冗余字段
// 构造的最小快照)—— 两条路径都必须带完成态,不得发空通知。
//
// fn 缺失(消费者未注册)的 pending 行跳过:不消耗预算、不动时间,
// 注册恢复后自动续投;长时间停滞由 DeliveryCounts 捕获。
func (s *Service) deliverDurableOnEvent(ctx context.Context, ev model.OutboxEvent, payload RunEvent) (audience int, allTerminal bool, err error) {
	if s.deliveries == nil || ev.Topic != model.OutboxTopicRunCompleted {
		return 0, true, nil
	}
	consumers := s.snapshotDurableConsumers()
	names := make([]string, 0, len(consumers))
	fns := make(map[string]func(RunEvent) error, len(consumers))
	for _, c := range consumers {
		names = append(names, c.name)
		fns[c.name] = c.fn
	}
	if err := s.deliveries.EnsureRows(ctx, ev.ID, names); err != nil {
		return 0, false, err
	}
	rows, err := s.deliveries.ListByEvent(ctx, ev.ID)
	if err != nil {
		return 0, false, err
	}
	audience = len(rows)
	allTerminal = true
	deliveredAny := false
	now := time.Now()
	for i := range rows {
		row := &rows[i]
		if row.Status != model.DeliveryPending {
			continue
		}
		allTerminal = false
		fn, registered := fns[row.ConsumerName]
		if !registered {
			continue // 未注册:不消耗预算,注册恢复后续投
		}
		claimed, cerr := s.deliveries.ClaimDue(ctx, row.ID, now, deliveryBackoff(row.Attempt+1))
		if cerr != nil {
			logx.Warn("delivery: 认领重试失败", "event", ev.ID, "consumer", row.ConsumerName, "error", cerr)
			continue
		}
		if !claimed {
			continue // 未到点 / 被其它实例抢先
		}
		s.deliverOnce(ctx, row.ID, ev.ID, row.ConsumerName, row.Attempt+1, fn, payload)
		deliveredAny = true
	}
	// 本轮处理过的行可能已到终态:重读收口判定(行数小,代价可忽略)。
	if deliveredAny {
		fresh, ferr := s.deliveries.ListByEvent(ctx, ev.ID)
		if ferr == nil {
			allTerminal = true
			for i := range fresh {
				if fresh[i].Status == model.DeliveryPending {
					allTerminal = false
					break
				}
			}
		}
	}
	return audience, allTerminal, nil
}

// deliverOnce 执行一次投递并写结果。attempt 为本次(claim 后)的尝试序号。
// deliveryID 是 event_deliveries.id(结果确认的 CAS 定位),eventID 仅用于日志。
// 回调 panic 视为投递失败(派发循环必须存活)。
func (s *Service) deliverOnce(ctx context.Context, deliveryID, eventID uint, consumer string, attempt int, fn func(RunEvent) error, payload RunEvent) {
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				logx.Error("delivery: 消费回调 panic,按投递失败处理", "consumer", consumer, "panic", r)
				err = errPanicInConsumer
			}
		}()
		if payload.At.IsZero() {
			payload.At = time.Now()
		}
		return fn(payload)
	}()
	if err == nil {
		if merr := s.deliveries.MarkResult(ctx, deliveryID, attempt, true, ""); merr != nil {
			logx.Warn("delivery: 确认落库失败(下轮可能重复投递,消费方需幂等)",
				"event", eventID, "delivery", deliveryID, "consumer", consumer, "error", merr)
		}
		return
	}
	if merr := s.deliveries.MarkResult(ctx, deliveryID, attempt, false, err.Error()); merr != nil {
		logx.Warn("delivery: 失败结果落库失败",
			"event", eventID, "delivery", deliveryID, "consumer", consumer, "error", merr)
	}
	if attempt >= model.MaxDeliveryAttempts {
		logx.Error("delivery: 投递超预算,进入人工可见终态(exhausted)",
			"event", eventID, "consumer", consumer, "error", err)
	} else {
		logx.Warn("delivery: 投递失败,按退避重试", "event", eventID, "consumer", consumer,
			"attempt", attempt, "error", err)
	}
}

// errPanicInConsumer 消费回调 panic 的替代错误(panic 值可能非 error,
// 统一包一层以便进 last_error 落库)。
var errPanicInConsumer = oekiterrors.New("consumer callback panicked")

// DispatchDurableOnRun 快速路径(finishDirectRun)入口:按 run 定位事件,
// 做 consumer 级投递(带完整 RunEvent 快照)。返回 (audience, allTerminal)。
// 事件行不存在/查询失败:按「本轮不可发布」处理并留痕,派发器下轮重试。
func (s *Service) DispatchDurableOnRun(ctx context.Context, runID uint, ev RunEvent) (audience int, allTerminal bool) {
	if s.deliveries == nil {
		return 0, true
	}
	eventID, err := s.outbox.FindIDByRun(ctx, runID)
	if err != nil {
		// 事件不存在/查询失败:不阻塞收尾主链路,交给派发器下轮判定
		// (派发器对未发布事件会再次尝试 consumer 投递)。
		logx.Warn("delivery: 按 run 定位事件失败,留待派发器", "run_id", runID, "error", err)
		return 0, false
	}
	audience, allTerminal, derr := s.deliverDurableOnEvent(ctx, model.OutboxEvent{
		ID: eventID, Topic: model.OutboxTopicRunCompleted, TaskKey: ev.TaskKey, RunID: runID, Trigger: ev.Trigger,
	}, ev)
	if derr != nil {
		logx.Warn("delivery: consumer 投递失败,留待派发器", "run_id", runID, "error", derr)
		return audience, false
	}
	return audience, allTerminal
}

// DeliveryHealth 投递闭环观测(健康度/OpsTodo/壳层消费,#55):
// pending 未终态 / exhausted 超预算人工可见 / stalled 停滞(无进展)。
func (s *Service) DeliveryHealth() (pending, exhausted, stalled int64, err error) {
	if s.deliveries == nil {
		return 0, 0, 0, nil
	}
	return s.deliveries.DeliveryCounts(s.bgCtx, deliveryStalledFor)
}

// ResetExhaustedDeliveries 人工处置后重置全部超预算投递(回到 pending 重试)。
func (s *Service) ResetExhaustedDeliveries() (int64, error) {
	if s.deliveries == nil {
		return 0, nil
	}
	return s.deliveries.ResetExhausted(s.bgCtx)
}
