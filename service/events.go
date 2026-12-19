package service

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/oekit/logx"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/concurrency/loop"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

// ===== 运行完成事件 =====
//
// 此前壳层只能用 ListHistory 轮询当事件源（runwatch 自述「core 不暴露完成回调」）；
// 本文件提供进程内订阅：RunTaskAsync / RunTaskWithTrigger 执行收尾时广播。

// RunEvent 一次运行结束的事件。
type RunEvent struct {
	TaskKey string
	// Run 完成态快照（CreateRun 失败时为 nil）。
	Run     *model.SyncRun
	Trigger string
	// Err Execute 返回的错误（结果本身以 Run.Status 为准）。
	Err error
	At  time.Time
}

// runSubscriber 订阅者：每订阅者独立 goroutine 分发，慢回调不阻塞同步主流程。
type runSubscriber struct {
	id uint64
	fn func(RunEvent)
}

// SubscribeRuns 注册运行完成回调，返回取消函数（幂等）。
// 回调在独立 goroutine 中执行并 recover panic；调用方需自行保证非阻塞语义
// （要串行处理就自己起 worker）。Stop/进程退出不等待订阅者。
func (s *Service) SubscribeRuns(fn func(RunEvent)) (cancel func()) {
	if fn == nil {
		return func() {}
	}
	s.runSubMu.Lock()
	s.runSubID++
	id := s.runSubID
	s.runSubs = append(s.runSubs, runSubscriber{id: id, fn: fn})
	s.runSubMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.runSubMu.Lock()
			defer s.runSubMu.Unlock()
			for i := range s.runSubs {
				if s.runSubs[i].id == id {
					s.runSubs = append(s.runSubs[:i], s.runSubs[i+1:]...)
					break
				}
			}
		})
	}
}

// emitRunCompleted 广播一次运行结束（快照订阅者后异步分发）。
//
// 这是**快速路径**:outbox 行已在 CompleteRun*(同一事务)落库,
// 这里投递进程内订阅,投递成功才由 finishRun 标记已发布;
// 崩溃在标记之前 ⇒ 后台派发器/启动扫描重投(at-least-once)。
//
// 返回是否真的投递了(有订阅者):无订阅者时**不得标记已发布**,
// 事件留在 outbox 由派发器在订阅者注册后重投 —— 否则就是
// 「标记已发布却从未投递」,at-least-once 退化成 at-most-once。
func (s *Service) emitRunCompleted(taskKey, trigger string, run *model.SyncRun, err error) (delivered bool) {
	subs := s.snapshotRunSubs()
	if len(subs) == 0 {
		return false
	}
	s.dispatchRunEvent(subs, RunEvent{TaskKey: taskKey, Run: run, Trigger: trigger, Err: err, At: time.Now()})
	return true
}

// snapshotRunSubs 快照当前订阅者列表(持锁时间最短化)。
func (s *Service) snapshotRunSubs() []runSubscriber {
	s.runSubMu.Lock()
	defer s.runSubMu.Unlock()
	if len(s.runSubs) == 0 {
		return nil
	}
	subs := make([]runSubscriber, len(s.runSubs))
	copy(subs, s.runSubs)
	return subs
}

// dispatchRunEvent 把事件分发给给定订阅者(每订阅者独立 goroutine,
// 慢回调不阻塞派发;panic 由 GoSafe recover)。
func (s *Service) dispatchRunEvent(subs []runSubscriber, ev RunEvent) {
	for _, sub := range subs {
		fn := sub.fn
		async.GoSafe(func() { fn(ev) })
	}
}

// deliverOutboxEvent 把一条 outbox 事件重投给当前订阅者(legacy 进程内
// 订阅 + 具名持久消费者两路,#55)。
// run 从 DB 重新加载(状态以库为准,不用事件里的快照);
// 重投事件的 Err 恒为 nil —— 错误信息已落在 run.ErrorMessage,
// 订阅方应以 Run.Status / Run.ErrorMessage 为准。
//
// 返回 (publishable, err):publishable=true 表示全部受众已闭环
// (legacy 已投/已废弃 且 持久消费者全部终态),可标记事件已发布;
// publishable=false 且 err=nil 表示仍有受众未送达(无订阅者 /
// 消费者重试中/未到点),**不得**标记,留待下一轮扫描(at-least-once);
// err!=nil:查询失败(DB 瞬断/超时),保留事件下一轮重试。
func (s *Service) deliverOutboxEvent(ev model.OutboxEvent) (publishable bool, err error) {
	// 按主题分发:对账事件(漂移/无法判断)不走 run 查找
	// (RunID=0,查不到会被误判废弃);订阅方按 payload.status 区分告警级别。
	if ev.Topic == model.OutboxTopicReconcileDrift || ev.Topic == model.OutboxTopicReconcileUnknown {
		d, a := s.deliverDriftEvent(ev)
		return d || a, nil
	}
	// DR 演练失败告警(#58):与漂移事件同构,payload 路由,不走 run 查找。
	if ev.Topic == model.OutboxTopicDrillFailed {
		d, a := s.deliverDrillFailureEvent(ev)
		return d || a, nil
	}
	// RPO 违约告警(#76):同构。
	if ev.Topic == model.OutboxTopicRPOViolated {
		d, a := s.deliverRPOViolationEvent(ev)
		return d || a, nil
	}
	subs := s.snapshotRunSubs()
	// run 快照对两路受众同等重要:持久消费者重投也必须带
	// status/run_id/error —— 否则崩溃恢复后的通知没有完成态(P0)。
	// 先按 RunID 从库恢复;run 过保留期被清理时,用 outbox 行持久化的
	// 冗余字段构造最小快照兜底。
	run, gerr := s.tasks.runRepository.FindRunSummary(context.Background(), ev.TaskKey, ev.RunID)
	if gerr != nil && !errors.Is(gerr, repository.ErrNotFound) {
		// 查询失败(DB 瞬断/超时):本轮不投递,事件保留下一轮 ——
		// 不拿空快照发通知。
		return false, gerr
	}
	payloadRun := run
	if payloadRun == nil {
		payloadRun = runSnapshotFromOutbox(ev)
	}
	// 持久消费者投递(与 legacy 并行,互不阻塞):payload 带完整快照。
	audience, durableTerminal, derr := s.deliverDurableOnEvent(context.Background(), ev,
		RunEvent{TaskKey: ev.TaskKey, Run: payloadRun, Trigger: ev.Trigger, At: time.Now()})
	if derr != nil {
		// 确认行操作失败:本轮按「不可发布」处理,事件保留重试。
		logx.Warn("outbox: consumer 投递失败,事件保留待下轮", "event_id", ev.ID, "error", derr)
		return false, nil
	}
	if len(subs) == 0 {
		if audience == 0 {
			return false, nil // 无任何受众:留待订阅者/消费者注册(at-least-once)
		}
		return durableTerminal, nil // 仅持久消费者:由其终态决定
	}
	if run == nil {
		// legacy 侧原契约:run 记录不在库 ⇒ 视为失去意义(不重复告警);
		// 持久消费者已用事件快照投递。
		logx.Warn("outbox: 重投时 run 记录不存在,legacy 跳过并闭环", "run_id", ev.RunID, "task", ev.TaskKey)
		return durableTerminal, nil
	}
	s.dispatchRunEvent(subs, RunEvent{TaskKey: ev.TaskKey, Run: run, Trigger: ev.Trigger, At: time.Now()})
	return durableTerminal, nil
}

// runSnapshotFromOutbox 用 outbox 行持久化的冗余字段构造最小 run 快照。
// run 记录过保留期被清理后,重投仍需带 run_id/status/error —— 否则壳层
// 通知会以空状态发出(P0)。ErrorMessage 从 payload 解出。
func runSnapshotFromOutbox(ev model.OutboxEvent) *model.SyncRun {
	run := &model.SyncRun{
		ID:            ev.RunID,
		TaskKey:       ev.TaskKey,
		TriggerSource: ev.Trigger,
		Status:        ev.Status,
	}
	if ev.Payload != "" {
		var p struct {
			ErrorMessage string `json:"error_message"`
		}
		if err := json.Unmarshal([]byte(ev.Payload), &p); err == nil {
			run.ErrorMessage = p.ErrorMessage
		}
	}
	return run
}

// publishDueOutbox 派发「已过宽限期仍未标记已发布」的 outbox 事件,
// 并顺手清理过期已发布事件与终态投递行。快速路径正常闭环时这里应恒为
// 空转 —— 不为空转 = 有崩溃/异常发生,这正是它存在的意义。
//
// 只把「全部受众已闭环」的事件标记已发布(legacy 已投/已废弃 且 持久
// 消费者全部终态);仍有受众未送达的事件不标记 —— 启动零宽限扫描先于
// 壳层订阅注册执行,若照单全收必然把恢复窗口里的事件标记成已发布却
// 从未投递。
func (s *Service) publishDueOutbox(grace time.Duration) {
	if s.outbox == nil {
		return
	}
	evs, err := s.outbox.ListDue(s.bgCtx, 100, time.Now().Add(-grace))
	if err != nil {
		logx.Error("outbox: 查询待派发事件失败", "error", err)
		return
	}
	// 无受众老化闭环:deliverOutboxEvent 的「无任何受众」是唯一永久 false 态
	// (消费者未送达会经重试到终态 ⇒ publishable;查询失败走 derr)。
	// 无人订阅的部署里,每次演练失败/RPO 违约/对账漂移都累积一条永久滞留
	// 事件:表无界增长,且一旦 ≥100 条,最老 100 条按 id 序**永久占满扫描
	// 窗口**(ListDue ORDER BY id LIMIT 100),后续事件(含崩溃恢复重投)
	// 永远轮不到 ⇒ 全量饥饿。超龄未发布 ⇒ 视为无订阅者,闭环留痕
	// (published_at 置位,行保留供 CleanupPublished 回收)。
	expired := make([]uint, 0)
	now := time.Now()
	published := make([]uint, 0, len(evs))
	noSubscriber := 0
	queryFailed := 0
	for i := range evs {
		if now.Sub(evs[i].CreatedAt) > outboxNoAudienceTTL {
			expired = append(expired, evs[i].ID)
			logx.Warn("outbox: 事件超龄仍无受众,按无订阅者闭环留痕(订阅方注册后的新事件不受影响)",
				"event_id", evs[i].ID, "topic", evs[i].Topic, "task", evs[i].TaskKey,
				"age_hours", int(now.Sub(evs[i].CreatedAt).Hours()))
			continue
		}
		publishable, derr := s.deliverOutboxEvent(evs[i])
		if derr != nil {
			queryFailed++
			logx.Error("outbox: 重投查询失败,事件保留待下轮重试",
				"event_id", evs[i].ID, "run_id", evs[i].RunID, "error", derr)
			continue
		}
		if publishable {
			published = append(published, evs[i].ID)
		} else {
			noSubscriber++
		}
	}
	if noSubscriber > 0 {
		logx.Warn("outbox: 有受众未闭环,事件未投递完也不标记已发布(留待下轮重投)",
			"count", noSubscriber)
	}
	if queryFailed > 0 {
		logx.Warn("outbox: 本轮有事件因查询失败未投递,保留待重试", "count", queryFailed)
	}
	if err := s.outbox.MarkPublished(s.bgCtx, published); err != nil {
		logx.Error("outbox: 标记已发布失败(下轮可能重复投递,订阅方需幂等)", "error", err)
	}
	if len(expired) > 0 {
		if err := s.outbox.MarkPublished(s.bgCtx, expired); err != nil {
			logx.Error("outbox: 超龄事件闭环失败(下轮继续尝试)", "error", err)
		}
	}
	if _, err := s.outbox.CleanupPublished(context.Background(), outboxRetention); err != nil {
		logx.Warn("outbox: 清理过期事件失败", "error", err)
	}
	// consumer 级投递观测(#55):每轮刷新 pending/exhausted/stalled 指标,
	// 投递超预算与停滞由此进入监控视图。
	s.refreshDeliveryMetrics()
	if s.deliveries != nil {
		if _, err := s.deliveries.CleanupTerminal(context.Background(), outboxRetention); err != nil {
			logx.Warn("outbox: 清理终态投递行失败", "error", err)
		}
	}
}

// outboxRetention 已发布事件的保留期:重投窗口远小于它,保留是为了可审计。
const outboxRetention = 24 * time.Hour

// outboxNoAudienceTTL 无受众事件的老化闭环阈值:超过它的待发布事件视为
// 「无人订阅」,按超龄闭环(published_at 置位留痕)。取 7 天 —— 正常部署
// 的订阅者注册是启动期动作,7 天仍无人接说明是真没人订阅;订阅方注册
// 只影响注册之后的新事件,历史事件的补救走人工查询(run 历史/审计统计)。
const outboxNoAudienceTTL = 7 * 24 * time.Hour

// dispatchOutboxLoop 周期派发器:宽限给快速路径留足标记时间,
// 周期扫尾兜底崩溃恢复;启动时由 NewService 先做一次零宽限扫描。
func (s *Service) dispatchOutboxLoop() {
	loop.Run(s.bgCtx, loop.Config{
		Interval:   outboxDispatchInterval,
		FirstDelay: outboxDispatchInterval,
		Name:       "dispatch-outbox-events",
	}, func(ctx context.Context) {
		s.publishDueOutbox(outboxFastPathGrace)
	}).Wait()
}

// outboxFastPathGrace 快速路径标记宽限:事件落库后这段时间内
// finishRun 应已完成「投递 + 标记」;超过仍未标记 ⇒ 按崩溃处理重投。
const outboxFastPathGrace = 30 * time.Second

const outboxDispatchInterval = 10 * time.Second

// markOutboxPublishedByRun 快速路径投递成功后闭环 outbox 行。
func (s *Service) markOutboxPublishedByRun(runID uint) {
	if s.outbox == nil || runID == 0 {
		return
	}
	if err := s.outbox.MarkPublishedByRun(s.bgCtx, runID); err != nil {
		logx.Warn("outbox: 标记已发布失败(派发器宽限后会重投一次)", "run_id", runID, "error", err)
	}
}

// ===== 对账漂移事件订阅(P3 闭环:core 落库 → 壳层告警) =====

// ReconcileDrift 一次对账漂移(已从 outbox payload 解析)。
type ReconcileDrift struct {
	TaskKey     string    `json:"task_key"`
	Status      string    `json:"status"` // drift/source_missing/target_missing
	SourceSHA   string    `json:"source_sha"`
	TargetSHA   string    `json:"target_sha"`
	SourceAhead int       `json:"source_ahead"`
	TargetAhead int       `json:"target_ahead"`
	Message     string    `json:"message"`
	At          time.Time `json:"checked_at"`
}

type driftSubscriber struct {
	id uint64
	fn func(ReconcileDrift)
}

// SubscribeReconcileDrift 注册漂移事件回调,返回取消函数(幂等)。
// 与 SubscribeRuns 同契约:回调在独立 goroutine 分发、recover panic、
// 调用方保证非阻塞;Stop/进程退出不等待订阅者。
func (s *Service) SubscribeReconcileDrift(fn func(ReconcileDrift)) (cancel func()) {
	if fn == nil {
		return func() {}
	}
	s.driftSubMu.Lock()
	s.driftSubID++
	id := s.driftSubID
	s.driftSubs = append(s.driftSubs, driftSubscriber{id: id, fn: fn})
	s.driftSubMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.driftSubMu.Lock()
			defer s.driftSubMu.Unlock()
			for i := range s.driftSubs {
				if s.driftSubs[i].id == id {
					s.driftSubs = append(s.driftSubs[:i], s.driftSubs[i+1:]...)
					break
				}
			}
		})
	}
}

// deliverDriftEvent 解析 payload 并投递漂移事件。
// 无订阅者 ⇒ 不投也不标记(与 run 事件同语义,留待订阅者注册后重投)。
func (s *Service) deliverDriftEvent(ev model.OutboxEvent) (delivered, abandoned bool) {
	s.driftSubMu.Lock()
	subs := make([]driftSubscriber, len(s.driftSubs))
	copy(subs, s.driftSubs)
	s.driftSubMu.Unlock()
	if len(subs) == 0 {
		return false, false
	}
	var d ReconcileDrift
	if ev.Payload != "" {
		if err := json.Unmarshal([]byte(ev.Payload), &d); err != nil {
			// payload 坏了 ⇒ 事件失去意义,跳过并闭环(不无限重试坏事件)。
			logx.Warn("outbox: drift payload 解析失败,跳过并闭环", "task", ev.TaskKey, "error", err)
			return false, true
		}
	}
	d.TaskKey = ev.TaskKey
	if d.Status == "" {
		d.Status = ev.Status
	}
	if d.At.IsZero() {
		d.At = time.Now()
	}
	for _, sub := range subs {
		fn := sub.fn
		async.GoSafe(func() { fn(d) })
	}
	return true, true
}

// ===== DR 演练失败订阅(#58 闭环:core 落库 → 壳层告警) =====

// DrillFailure 一次 DR 演练失败(已从 outbox payload 解析)。
type DrillFailure struct {
	TaskKey    string    `json:"task_key"`
	BundleName string    `json:"bundle_name"`
	Errors     []string  `json:"errors"`
	At         time.Time `json:"checked_at"`
}

type drillFailureSubscriber struct {
	id uint64
	fn func(DrillFailure)
}

// SubscribeDrillFailures 注册演练失败回调,返回取消函数(幂等)。
// 与 SubscribeReconcileDrift 同契约:回调在独立 goroutine 分发、recover
// panic、调用方保证非阻塞;壳层接 octopus 告警链路(#58)。
func (s *Service) SubscribeDrillFailures(fn func(DrillFailure)) (cancel func()) {
	if fn == nil {
		return func() {}
	}
	s.drillFailSubMu.Lock()
	s.drillFailSubID++
	id := s.drillFailSubID
	s.drillFailSubs = append(s.drillFailSubs, drillFailureSubscriber{id: id, fn: fn})
	s.drillFailSubMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.drillFailSubMu.Lock()
			defer s.drillFailSubMu.Unlock()
			for i := range s.drillFailSubs {
				if s.drillFailSubs[i].id == id {
					s.drillFailSubs = append(s.drillFailSubs[:i], s.drillFailSubs[i+1:]...)
					break
				}
			}
		})
	}
}

// deliverDrillFailureEvent 解析 payload 并投递演练失败事件。
// 无订阅者 ⇒ 不投也不标记(与漂移事件同语义,留待订阅者注册后重投)。
func (s *Service) deliverDrillFailureEvent(ev model.OutboxEvent) (delivered, abandoned bool) {
	s.drillFailSubMu.Lock()
	subs := make([]drillFailureSubscriber, len(s.drillFailSubs))
	copy(subs, s.drillFailSubs)
	s.drillFailSubMu.Unlock()
	if len(subs) == 0 {
		return false, false
	}
	var f DrillFailure
	if ev.Payload != "" {
		if err := json.Unmarshal([]byte(ev.Payload), &f); err != nil {
			// payload 坏了 ⇒ 事件失去意义,跳过并闭环(不无限重试坏事件)。
			logx.Warn("outbox: drill payload 解析失败,跳过并闭环", "task", ev.TaskKey, "error", err)
			return false, true
		}
	}
	f.TaskKey = ev.TaskKey
	if f.At.IsZero() {
		f.At = time.Now()
	}
	for _, sub := range subs {
		fn := sub.fn
		async.GoSafe(func() { fn(f) })
	}
	return true, true
}
