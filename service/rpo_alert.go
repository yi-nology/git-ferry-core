package service

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/oekit/logx"

	"github.com/oekit/concurrency/async"
	"github.com/yi-nology/git-ferry-core/model"
)

// ===== RPO 违约告警(#76) =====
//
// #55 验收要求「RPO 违约与演练失败联动 octopus 告警」:演练失败已闭环
// (dr.drill_failed),RPO 超标此前只躺 OpsTodo。本文件补齐:
// 周期检查(挂生命周期任务,不新增框架)→ 超标任务写 outbox
// dr.rpo_violated → SubscribeRPORViolations 壳层接通知渠道。
//
// 节流:同一任务 rpoAlertDedupWindow 内最多告警一次(outbox 窗口查询);
// 恢复不单独发 resolved(简化取态,声明于 #76——恢复的可见性由
// OpsTodo rpo 项消失与 DR Dashboard RPO 回标承担)。

// rpoAlertDedupWindow 同任务告警节流窗口。
const rpoAlertDedupWindow = 12 * time.Hour

// CheckRPOAlerts 一轮 RPO 违约检查:超标任务经节流后写 outbox 告警事件。
// 由生命周期任务周期调用(BackupDir 未配置时无事可查)。
func (s *Service) CheckRPOAlerts() {
	if s.config == nil || s.config.Sync.BackupDir == "" || s.outbox == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.bgCtx, time.Minute)
	defer cancel()
	rep, err := s.RPOReport(rpoWindowSeconds)
	if err != nil {
		// 备份目录不可读等:观测面失败不拖垮生命周期循环,下轮再试。
		logx.Warn("rpo-alert: 报告生成失败", "error", err)
		return
	}
	for i := range rep.Metrics {
		m := &rep.Metrics[i]
		if !m.RPOViolated {
			continue
		}
		recent, derr := s.outbox.ExistsRecentTopicTask(ctx, model.OutboxTopicRPOViolated, m.TaskKey, rpoAlertDedupWindow)
		if derr != nil {
			logx.Warn("rpo-alert: 去重查询失败", "task", m.TaskKey, "error", derr)
			continue
		}
		if recent {
			continue // 窗口内已告警
		}
		s.emitRPOViolation(m)
	}
}

// emitRPOViolation 落一条 RPO 违约告警事件(payload 与 DrillFailure 同形,
// 订阅方按 errors 前缀区分告警级别)。
func (s *Service) emitRPOViolation(m *RPOMetric) {
	lastBackup := ""
	if !m.NoRecoveryPoint {
		lastBackup = m.LastBackupAt.UTC().Format(time.RFC3339)
	}
	payload, _ := json.Marshal(map[string]any{
		"task_key":          m.TaskKey,
		"rpo_seconds":       m.RPOSeconds,
		"rpo_human":         m.RPOHuman,
		"max_seconds":       rpoWindowSeconds,
		"last_backup":       lastBackup,
		"no_recovery_point": m.NoRecoveryPoint,
		"checked_at":        time.Now().UTC().Format(time.RFC3339),
	})
	ev := &model.OutboxEvent{
		Topic:   model.OutboxTopicRPOViolated,
		TaskKey: m.TaskKey,
		RunID:   0, // 非运行事件;派发按 payload 路由
		Status:  "violated",
		Payload: string(payload),
	}
	if err := s.outbox.Create(s.bgCtx, ev); err != nil {
		logx.Error("rpo-alert: 告警事件落库失败", "task", m.TaskKey, "error", err)
		return
	}
	logx.Warn("rpo-alert: RPO 违约已告警", "task", m.TaskKey, "rpo", m.RPOHuman)
}

// ===== 订阅面(与 SubscribeDrillFailures 同构) =====

// RPOViolation 一次 RPO 违约(已从 outbox payload 解析)。
type RPOViolation struct {
	TaskKey         string    `json:"task_key"`
	RPOSeconds      int64     `json:"rpo_seconds"`
	RPOHuman        string    `json:"rpo_human"`
	MaxSeconds      int64     `json:"max_seconds"`
	LastBackup      string    `json:"last_backup"`
	NoRecoveryPoint bool      `json:"no_recovery_point"`
	At              time.Time `json:"checked_at"`
}

type rpoViolationSubscriber struct {
	id uint64
	fn func(RPOViolation)
}

// SubscribeRPORViolations 注册 RPO 违约回调,返回取消函数(幂等)。
// 与 SubscribeDrillFailures 同契约:独立 goroutine 分发、recover panic、
// 调用方保证非阻塞;壳层接通知渠道恒发(#76)。
func (s *Service) SubscribeRPORViolations(fn func(RPOViolation)) (cancel func()) {
	if fn == nil {
		return func() {}
	}
	s.rpoSubMu.Lock()
	s.rpoSubID++
	id := s.rpoSubID
	s.rpoSubs = append(s.rpoSubs, rpoViolationSubscriber{id: id, fn: fn})
	s.rpoSubMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.rpoSubMu.Lock()
			defer s.rpoSubMu.Unlock()
			for i := range s.rpoSubs {
				if s.rpoSubs[i].id == id {
					s.rpoSubs = append(s.rpoSubs[:i], s.rpoSubs[i+1:]...)
					break
				}
			}
		})
	}
}

// deliverRPOViolationEvent 解析 payload 并投递;无订阅者不投也不标记。
func (s *Service) deliverRPOViolationEvent(ev model.OutboxEvent) (delivered, abandoned bool) {
	s.rpoSubMu.Lock()
	subs := make([]rpoViolationSubscriber, len(s.rpoSubs))
	copy(subs, s.rpoSubs)
	s.rpoSubMu.Unlock()
	if len(subs) == 0 {
		return false, false
	}
	var v RPOViolation
	if ev.Payload != "" {
		if err := json.Unmarshal([]byte(ev.Payload), &v); err != nil {
			logx.Warn("outbox: rpo payload 解析失败,跳过并闭环", "task", ev.TaskKey, "error", err)
			return false, true
		}
	}
	v.TaskKey = ev.TaskKey
	if v.At.IsZero() {
		v.At = time.Now()
	}
	for _, sub := range subs {
		fn := sub.fn
		async.GoSafe(func() { fn(v) })
	}
	return true, true
}
