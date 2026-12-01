package service

import (
	"context"
	"time"

	"github.com/oekit/logx"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/concurrency/loop"
)

// startLifecycleJobs 启动生命周期后台任务:
//   - 冷备 retention 清理(legal_hold 时自动跳过)
//   - 平台自动发现(sync.auto_discover_interval_minutes > 0 时)
//
// 与 cron 任务解耦:单次失败只记日志,不中断循环。
func (s *Service) startLifecycleJobs() {
	interval := s.config.Sync.AutoDiscoverIntervalMinutes
	retention := s.config.Sync.BackupRetentionDays
	// RPO 告警(#76)也挂本循环:只配了 backup_dir 的部署同样要有周期面
	// (此前 interval/retention 双零直接 return,RPO 检查会死)。
	rpoWatch := s.config.Sync.BackupDir != ""
	if interval <= 0 && retention <= 0 && !rpoWatch {
		return
	}
	// 清理周期:与发现同周期,至少 30 分钟
	tick := 30 * time.Minute
	if interval > 0 && time.Duration(interval)*time.Minute < tick {
		tick = time.Duration(interval) * time.Minute
	}

	s.wg.Add(1)
	async.GoSafe(func() {
		defer s.wg.Done()
		// 用 oekit concurrency/loop:panic 隔离(单次失败只记日志,不中断循环)
		// 与 ctx 取消退出(随 bgCancel 收敛)。FirstDelay 精确复刻「启动后先等一个
		// 周期,避免与初始化竞争」的原语义。
		loop.Run(s.bgCtx, loop.Config{
			Interval:   tick,
			FirstDelay: tick,
			Name:       "lifecycle-jobs",
		}, func(context.Context) {
			s.runLifecycleOnce()
		}).Wait()
	})
}

// runLifecycleOnce 执行一轮生命周期任务(清理 + 自动发现)。
func (s *Service) runLifecycleOnce() {
	ctx, cancel := context.WithTimeout(s.bgCtx, 5*time.Minute)
	defer cancel()

	// 1) 冷备过期清理
	if s.config.Sync.BackupRetentionDays > 0 && !s.config.Sync.LegalHold {
		if removed, err := s.CleanupExpiredBackups(); err != nil {
			logx.Warn("lifecycle: backup cleanup failed", "error", err)
		} else if removed > 0 {
			logx.Info("lifecycle: expired backups cleaned", "removed", removed)
		}
	}

	// 2) 策略评估留痕保留期清理(#60;留痕面大,随生命周期任务周期清)
	s.CleanupPolicyEvaluations(ctx)

	// 3) RPO 违约告警检查(#76):超标任务经节流写 outbox;生命周期循环
	//    未启动(未配 backup_dir/retention)时 CheckRPOAlerts 自行短路。
	s.CheckRPOAlerts()

	// 3) 平台自动发现
	if s.config.Sync.AutoDiscoverIntervalMinutes <= 0 {
		return
	}
	platforms, err := s.ListPlatforms(ctx)
	if err != nil {
		logx.Warn("lifecycle: list platforms failed", "error", err)
		return
	}
	for _, p := range platforms {
		if p == nil || p.Key == "" {
			continue
		}
		opts := AutoDiscoverOptions{
			ImportNew: s.config.Sync.AutoDiscoverImport,
			Filter: &RepoImportFilter{
				ExcludeArchived: true,
				ExcludeForks:    true,
			},
		}
		rep, derr := s.AutoDiscover(ctx, p.Key, opts)
		if derr != nil {
			logx.Warn("lifecycle: auto discover failed", "platform", p.Key, "error", derr)
			continue
		}
		if len(rep.NewRepos) > 0 {
			logx.Info("lifecycle: discovered new repos",
				"platform", p.Key, "new", len(rep.NewRepos), "imported", rep.Imported)
		}
	}
}
