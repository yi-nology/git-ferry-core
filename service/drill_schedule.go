package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/oekit/logx"

	"github.com/oekit/concurrency/loop"
	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/pathx"
	cronx "github.com/oekit/pkg/timex/cron"
	"github.com/yi-nology/git-ferry-core/executor"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/pkg/strutil"
)

// ===== DR 演练周期化(#58) =====
//
// 单次演练(RunDRDrill/BatchDRDrill)已存在,本文件补两件事:
//  1. 周期化:任务级/全局级演练计划落 drill_schedules,调度**完全复用**
//     sync_tasks.next_fire_at 的 CAS 抢占模式(#40 同型)—— DB 是唯一
//     事实源,多实例单胜者,持有者退出任意实例接手,不新增框架;
//  2. 失败告警:演练失败写 outbox(dr.drill_failed),壳层经
//     SubscribeDrillFailures 接 octopus 告警链路(与对账漂移同构)。

// DrillScheduleGlobalKey 全局计划的 TaskKey 值(唯一键的空串成员)。
const DrillScheduleGlobalKey = ""

const (
	// drillScanInterval 演练调度扫描周期(与 cron 调度同量级)。
	drillScanInterval = 60 * time.Second
	// drillRunTimeout 单轮演练超时(演练含 restore+fsck,给足余量)。
	drillRunTimeout = 30 * time.Minute
)

// UpsertDrillSchedule 创建/更新演练计划(taskKey 空=全局)。
// cron 经 cronx.Parse 校验;变更后旧播种作废,调度器按新表达式重播种。
func (s *Service) UpsertDrillSchedule(ctx context.Context, taskKey, cron string) error {
	if taskKey != DrillScheduleGlobalKey && !isValidTaskKeyForSchedule(taskKey) {
		return errInvalidName
	}
	if _, err := cronx.Parse(cron); err != nil {
		return err
	}
	return s.drillSchedules.Upsert(ctx, taskKey, cron)
}

// DeleteDrillSchedule 删除演练计划。
func (s *Service) DeleteDrillSchedule(ctx context.Context, taskKey string) error {
	return s.drillSchedules.DeleteByTask(ctx, taskKey)
}

// SetDrillScheduleEnabled 启停演练计划。
func (s *Service) SetDrillScheduleEnabled(ctx context.Context, taskKey string, enabled bool) error {
	return s.drillSchedules.SetEnabled(ctx, taskKey, enabled)
}

// ListDrillSchedules 全部演练计划(壳层管理面)。
func (s *Service) ListDrillSchedules(ctx context.Context) ([]model.DrillSchedule, error) {
	return s.drillSchedules.List(ctx)
}

// isValidTaskKeyForSchedule 任务 key 形态校验(与任务表身份键同宽;
// 文件前缀解析只要求安全字符集)。
func isValidTaskKeyForSchedule(key string) bool {
	if key == "" || len(key) > 64 {
		return false
	}
	return pathx.IsSafeFileName(key)
}

// seedGlobalDrillSchedule 启动时把配置里的全局演练计划落库
// (Upsert 幂等;cron 未配置时不落行,已有行不受影响——全局计划也可
// 经 API 自主管理,配置只是便捷入口)。
func (s *Service) seedGlobalDrillSchedule() {
	if s.config == nil || s.config.Sync.DrillCron == "" || s.drillSchedules == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.bgCtx, 10*time.Second)
	defer cancel()
	if err := s.UpsertDrillSchedule(ctx, DrillScheduleGlobalKey, s.config.Sync.DrillCron); err != nil {
		logx.Error("drill: 全局演练计划播种失败", "error", err)
	}
}

// drillDispatchLoop 演练调度循环(#40 同型):周期扫 drill_schedules,
// 播种 + 条件更新抢占到期计划,单胜者执行。
func (s *Service) drillDispatchLoop() {
	loop.Run(s.bgCtx, loop.Config{
		Interval:   drillScanInterval,
		FirstDelay: 0, // 启动立即扫一轮:接管上次退出实例遗留的到期计划
		Name:       "dispatch-drill-schedules",
	}, func(ctx context.Context) {
		if err := s.runDrillTick(ctx); err != nil {
			logx.Error("drill: 调度扫描失败", "error", err)
		}
	}).Wait()
}

// runDrillTick 扫描一轮演练排程。
func (s *Service) runDrillTick(ctx context.Context) error {
	if s.drillSchedules == nil {
		return nil
	}
	scheds, err := s.drillSchedules.List(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	for i := range scheds {
		sched := &scheds[i]
		sched2, perr := cronx.Parse(sched.Cron)
		if perr != nil {
			// 写路径已校验;兜底手工改库的非法表达式,不拖垮其它计划。
			logx.Error("drill: 非法表达式,跳过", "taskKey", sched.TaskKey, "cron", sched.Cron, "error", perr)
			continue
		}
		if sched.NextFireAt == nil {
			next := sched2.Next(now)
			if next.IsZero() {
				continue
			}
			if _, serr := s.drillSchedules.SeedNextFire(ctx, sched.ID, next); serr != nil {
				logx.Error("drill: 播种 next_fire_at 失败", "taskKey", sched.TaskKey, "error", serr)
			}
			continue
		}
		if sched.NextFireAt.After(now) {
			continue
		}
		next := sched2.Next(now)
		if !next.After(now) {
			next = sched2.Next(now.Add(time.Second))
		}
		claimed, cerr := s.drillSchedules.ClaimDueFire(ctx, sched.ID, now, next)
		if cerr != nil {
			logx.Error("drill: 抢占到期计划失败", "taskKey", sched.TaskKey, "error", cerr)
			continue
		}
		if !claimed {
			continue // 另一实例已抢占
		}
		logx.Info("drill: 本实例抢占到期演练计划", "taskKey", sched.TaskKey, "next_fire_at", next)
		s.runScheduledDrill(sched)
	}
	return nil
}

// runScheduledDrill 执行一轮计划演练(独立超时;结果落排程行,失败进告警)。
// 全局计划演练备份目录全部 bundle;任务级计划按文件前缀解析只演练该任务的。
func (s *Service) runScheduledDrill(sched *model.DrillSchedule) {
	ctx, cancel := context.WithTimeout(s.bgCtx, drillRunTimeout)
	defer cancel()

	names, err := s.resolveDrillTargets(ctx, sched.TaskKey)
	if err != nil {
		if oekiterrors.Is(err, ErrBackupDisabled) {
			_ = s.drillSchedules.MarkResult(ctx, sched.ID, model.DrillStatusSkipped, "backup_dir 未配置")
			return
		}
		_ = s.drillSchedules.MarkResult(ctx, sched.ID, model.DrillStatusFailed, err.Error())
		s.emitDrillFailure(sched.TaskKey, "", err)
		return
	}
	if len(names) == 0 {
		// 无可演练 bundle:不算失败不告警(skipped 可观测)。
		_ = s.drillSchedules.MarkResult(ctx, sched.ID, model.DrillStatusSkipped, "无可演练 bundle")
		return
	}

	reports, _, err := s.BatchDRDrill(ctx, names, 0)
	if err != nil {
		_ = s.drillSchedules.MarkResult(ctx, sched.ID, model.DrillStatusFailed, err.Error())
		s.emitDrillFailure(sched.TaskKey, "", err)
		return
	}
	var failed []*DrillReport
	for _, r := range reports {
		if r != nil && !r.Success {
			failed = append(failed, r)
		}
	}
	if len(failed) > 0 {
		summary := make([]string, 0, len(failed))
		for _, r := range failed {
			summary = append(summary, r.BundleName+": "+strings.Join(r.Errors, "; "))
		}
		_ = s.drillSchedules.MarkResult(ctx, sched.ID, model.DrillStatusFailed, strings.Join(summary, " | "))
		for _, r := range failed {
			s.emitDrillFailure(sched.TaskKey, r.BundleName, nil, r.Errors...)
		}
		return
	}
	_ = s.drillSchedules.MarkResult(ctx, sched.ID, model.DrillStatusSuccess, "")
}

// resolveDrillTargets 解析一轮演练的目标 bundle 名。
// 全局 = 目录全部;任务级 = 文件名匹配该任务前缀(SanitizeFileToken(taskKey)-)。
func (s *Service) resolveDrillTargets(_ context.Context, taskKey string) ([]string, error) {
	dir := s.config.Sync.BackupDir
	if dir == "" {
		return nil, ErrBackupDisabled
	}
	all, err := executor.ListBundles(dir, "")
	if err != nil {
		return nil, err
	}
	if taskKey == DrillScheduleGlobalKey {
		names := make([]string, 0, len(all))
		for _, b := range all {
			names = append(names, b.Name)
		}
		return names, nil
	}
	prefix, ok := s.knownTaskPrefixes()[strutil.SanitizeFileToken(taskKey)+"-"]
	if !ok {
		// 任务不存在(已删)⇒ 计划失效:返回空集,调用方按 skipped 落账。
		return nil, nil
	}
	var names []string
	for _, b := range all {
		if strings.HasPrefix(b.Name, prefix) {
			names = append(names, b.Name)
		}
	}
	return names, nil
}

// emitDrillFailure 演练失败进告警链路:outbox 事件(dr.drill_failed),
// 壳层 SubscribeDrillFailures 消费转 octopus。事件落库独立于演练事务
// (演练无 DB 事务);崩溃在落库前的窗口由排程行 last_status=failed 兜底
// 可见(DR Dashboard 直显),不追求逐字节不丢。
func (s *Service) emitDrillFailure(taskKey, bundle string, cause error, extraErrs ...string) {
	if s.outbox == nil {
		return
	}
	errs := extraErrs
	if cause != nil {
		errs = append(errs, cause.Error())
	}
	payload, _ := json.Marshal(map[string]any{
		"task_key":    taskKey,
		"bundle_name": bundle,
		"errors":      errs,
		"checked_at":  time.Now().UTC().Format(time.RFC3339),
	})
	ev := &model.OutboxEvent{
		Topic:   model.OutboxTopicDrillFailed,
		TaskKey: taskKey,
		RunID:   0, // 非运行事件;派发按 payload 路由,不走 run 查找
		Status:  model.DrillStatusFailed,
		Payload: string(payload),
	}
	if err := s.outbox.Create(s.bgCtx, ev); err != nil {
		logx.Error("drill: 失败告警事件落库失败", "taskKey", taskKey, "error", err)
	}
}
