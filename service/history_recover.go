package service

import (
	"context"
	"time"

	"github.com/oekit/concurrency/loop"
	"github.com/oekit/logx"
)

// RecoverStuckHistoryRuns 回收卡在进行中(pending/running)的历史同步执行记录,标成 failed。
//
// 回归背景(P2,"审计链挂幽灵"):apply/push/rollback 受理时创建 running 行,
// 崩溃/SIGKILL/OOM 后没人回收 —— 链校验对无哈希行只报 inFlight,
// 审计页永远显示"N 条执行中未入链"。同类问题 mirror 有
// RecoverStuckMirrorRuns、webhook 有 RecoverStuckEvents,history 漏了。
//
// 回收成 failed ⇒ 审计能看出"这次没跑完"(可人工重试);
// 这些行没有 EntryHash、不参与链,回收不破坏链(链校验按无哈希行跳过)。
func (h *HistoryService) RecoverStuckHistoryRuns(ctx context.Context, olderThan time.Duration) (int64, error) {
	n, err := h.runs.MarkStuckFailed(olderThan,
		"执行中断(进程重启或超时),已回收,可重新触发")
	if err != nil {
		return 0, err
	}
	if n > 0 {
		logx.Warn("已批量回收卡住的历史同步执行", "count", n)
	}
	return n, nil
}

// recoverStuckHistoryRuns 周期回收卡住的历史同步执行记录。
//
// 阈值取 1 小时:一次大通道的移植+推送可能跑很久,不能误伤正在跑的任务
// (通道锁已随本批改为无限续期,健康长操作不会被锁过期打断)。
func (s *Service) recoverStuckHistoryRuns() {
	const interval = 10 * time.Minute
	const stuckTimeout = 1 * time.Hour
	loop.Run(s.bgCtx, loop.Config{
		Interval:   interval,
		FirstDelay: interval,
		Name:       "recover-stuck-history-runs",
	}, func(ctx context.Context) {
		if s.history == nil {
			return
		}
		n, err := s.history.RecoverStuckHistoryRuns(ctx, stuckTimeout)
		if err != nil {
			logx.Error("回收卡住的历史同步执行失败", "error", err)
			return
		}
		if n > 0 {
			logx.Info("已回收卡住的历史同步执行", "count", n)
		}
	}).Wait()
}
