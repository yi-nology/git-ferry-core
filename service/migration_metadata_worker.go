package service

import (
	"context"
	"time"

	"github.com/oekit/logx"
	"github.com/oekit/pkg/errors"

	"github.com/oekit/concurrency/async"

	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

const (
	// migrationWorkerTick 元数据事件作业认领/处理轮询周期。
	migrationWorkerTick = 2 * time.Second
	// migrationSweepTick 补偿扫描 + 周期回扫调度轮询周期。
	migrationSweepTick = 15 * time.Second
	// migrationJobWriteTimeout 作业状态回写(Complete/Requeue)脱钩超时上界。
	migrationJobWriteTimeout = 5 * time.Second
	// migrationSweepJobTimeout 全量元数据回扫作业处理超时上界(与回扫租约对齐)。
	migrationSweepJobTimeout = 30 * time.Minute
)

// migrationJobTimeoutFor 按作业类型返回单条处理超时:回扫 30m(可远超事件作业),
// 事件作业 2m。
func migrationJobTimeoutFor(kind string) time.Duration {
	if kind == model.MigrationEventKindSweep {
		return migrationSweepJobTimeout
	}
	return migrationJobTimeout
}

// startMigrationWorker 启动后台元数据事件 worker(含补偿扫描与回扫调度)。
// 生命周期随 Service bgCtx:Stop 取消 bgCtx 后循环退出并由 wg 回收。
func (s *Service) startMigrationWorker(bgCtx context.Context) {
	if s == nil || s.migrationJobs == nil {
		return
	}
	if bgCtx == nil {
		bgCtx = s.bgCtx
	}
	if bgCtx == nil {
		return
	}
	s.migrationWorkerStarted = true
	s.wg.Add(1)
	async.GoSafe(func() {
		defer s.wg.Done()
		s.migrationWorkerLoop(bgCtx)
	})
}

// migrationWorkerLoop 后台循环:每 2s 处理到期的元数据事件/回扫作业;
// 每 15s 执行补偿扫描(补齐漏投事件)与到期回扫调度。
func (s *Service) migrationWorkerLoop(ctx context.Context) {
	jobTicker := time.NewTicker(migrationWorkerTick)
	defer jobTicker.Stop()
	sweepTicker := time.NewTicker(migrationSweepTick)
	defer sweepTicker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-jobTicker.C:
			if _, err := s.processMigrationJobsOnce(ctx); err != nil {
				logx.Warn("migration metadata worker tick failed", "error", err)
			}
		case <-sweepTicker.C:
			if n, err := s.scanMissedMigrationEvents(ctx); err != nil {
				logx.Warn("migration metadata event scan failed", "enqueued", n, "error", err)
			} else if n > 0 {
				logx.Info("migration metadata event scan enqueued jobs", "count", n)
			}
			if n, err := s.scheduleDueMigrationSweeps(ctx, time.Now()); err != nil {
				logx.Warn("migration metadata sweep scheduling failed", "enqueued", n, "error", err)
			} else if n > 0 {
				logx.Info("migration metadata sweeps enqueued", "count", n)
			}
		}
	}
}

// processMigrationJobsOnce 认领并处理一批到期的元数据事件/回扫作业。
// 单条作业失败只记录 last_error 并回退重试/耗尽,不中断本轮其它作业;
// 仅认领失败等仓储级错误返回 error。返回本轮处理的作业数。
func (s *Service) processMigrationJobsOnce(ctx context.Context) (int, error) {
	if s == nil || s.migrationJobs == nil {
		return 0, errors.New("migration event job repository is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	processed := 0
	// 逐条认领-处理:每条作业认领时获得完整租约,避免批量认领后排队等待
	// （尤其排在 sweep 30m 长作业之后）导致租约过期被其它副本接管。
	for processed < migrationJobBatch {
		if ctx.Err() != nil {
			break
		}
		jobs, err := s.migrationJobs.ClaimDue(ctx, s.instanceID, time.Now(), migrationJobLease, 1)
		if err != nil {
			return processed, errors.Wrap(err, "claim migration event jobs")
		}
		if len(jobs) == 0 {
			break
		}
		job := jobs[0]
		if job == nil {
			continue
		}
		processed++
		jobCtx, cancel := context.WithTimeout(ctx, migrationJobTimeoutFor(job.Kind))
		jerr := s.applyMigrationEventJob(jobCtx, job)
		cancel()

		// 状态回写必须脱离父 ctx 取消(Stop 期间也能完成 complete/release/requeue)。
		writeCtx, writeCancel := async.DetachedWithTimeout(ctx, migrationJobWriteTimeout)
		if ctx.Err() != nil {
			// 停机打断当前作业:已成功则 Complete;未成功则归还认领不扣 attempt。
			if jerr == nil {
				if cerr := s.migrationJobs.Complete(writeCtx, job.ID, job.Owner, job.Attempt); cerr != nil {
					logx.Error("migration metadata job complete failed", "job_id", job.ID, "error", cerr)
				}
			} else if rerr := s.migrationJobs.ReleaseClaim(writeCtx, job.ID, job.Owner, job.Attempt); rerr != nil {
				logx.Error("migration metadata job release failed", "job_id", job.ID, "error", rerr)
			}
			writeCancel()
			break
		}
		if jerr != nil {
			logx.Warn("migration metadata job failed",
				"job_id", job.ID, "kind", job.Kind, "object_type", job.ObjectType,
				"attempt", job.Attempt, "error", jerr)
			if rerr := s.migrationJobs.RequeueOrExhaust(writeCtx, job.ID, job.Owner, job.Attempt, jerr, time.Now()); rerr != nil {
				logx.Error("migration metadata job requeue failed", "job_id", job.ID, "error", rerr)
			}
		} else if cerr := s.migrationJobs.Complete(writeCtx, job.ID, job.Owner, job.Attempt); cerr != nil {
			logx.Error("migration metadata job complete failed", "job_id", job.ID, "error", cerr)
		}
		writeCancel()
	}
	return processed, nil
}

// applyMigrationEventJob 按作业类型分发:event 走权威回查收敛/删除传播,
// sweep 走全量回扫。事件作业按活动加锁(与 sweep/cutover 串行),避免多副本
// 并发对同一仓库创建重复目标对象或与最终门禁交错。
func (s *Service) applyMigrationEventJob(ctx context.Context, job *model.MigrationEventJob) error {
	if job == nil {
		return nil
	}
	switch job.Kind {
	case model.MigrationEventKindSweep:
		return s.applySweepJob(ctx, job)
	case model.MigrationEventKindEvent, "":
		if s.migrationRepos == nil || s.migrationCampaigns == nil {
			return s.processMigrationEventJob(ctx, job)
		}
		mr, err := s.migrationRepos.Get(ctx, job.RepoID)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return nil
			}
			return errors.Wrap(err, "load migration repo for event job")
		}
		release, lerr := s.lockMigrationCampaign(ctx, mr.CampaignID)
		if lerr != nil {
			return lerr
		}
		defer release()
		return s.processMigrationEventJob(ctx, job)
	default:
		return errors.Newf("unsupported migration event job kind %q", job.Kind)
	}
}
