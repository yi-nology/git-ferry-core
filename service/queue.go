package service

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/oekit/logx"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/concurrency/loop"
	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/stringx"
	"github.com/yi-nology/git-ferry-core/executor"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

// ===== 持久化执行队列(P2 分布式地基,见 model.ExecutionJob) =====
//
// 触发(RunTaskAsync/RunTaskWithTrigger)在 durable_queue=true 时不再直接
// 执行,而是入队;本实例(execute_jobs!=false 时)的派发器按 lease 认领:
//
//	触发 → 入队(同任务去重) → 派发器 Claim(原子单胜者)
//	     → 执行(续租;失锁即中止) → 完成写终态
//	          ↑________(lease 过期)reaper 放回 pending(attempt+1),接管重试
//	执行权被占(良性繁忙)⇒ 退避放回 pending,attempt 不增(不烧毒丸预算)
//
// 收益(对应评审 P2 验收):实例崩溃/被 K8s 驱逐 ⇒ 作业不丢,lease 过期后
// 其它实例安全接管;并发/重复触发 ⇒ 入队去重合并不重复发布;纯 API 实例
// 配 execute_jobs=false 即可只入队不执行(Worker 化的第一步,同二进制)。

const (
	// jobLeaseTTL 执行权租约:覆盖一次克隆+推送的最长耗时;过期可被接管。
	jobLeaseTTL = 5 * time.Minute
	// jobRenewInterval 续租周期 = TTL/3,留足网络抖动余量。
	jobRenewInterval = 90 * time.Second
	// jobDispatchInterval 派发器轮询周期。
	jobDispatchInterval = 3 * time.Second
	// jobReaperInterval 过期租约接管周期。
	jobReaperInterval = 30 * time.Second
	// jobClaimBatch 单轮认领上限(防一次吞太多)。
	jobClaimBatch = 8
	// jobBusyBackoff 执行权被占时的退避(不丢作业,防派发忙旋)。
	jobBusyBackoff = 30 * time.Second
	// jobFinishedRetention 已完成作业的保留期。
	jobFinishedRetention = 7 * 24 * time.Hour
	// jobAttemptRetention 尝试历史的保留期(比作业本体长,审计窗口)。
	jobAttemptRetention = 30 * 24 * time.Hour
)

// durableQueueOn 是否启用持久化执行队列。
func (s *Service) durableQueueOn() bool {
	return s.config != nil && s.config.Sync.DurableQueue
}

// executesJobs 本实例是否派发并执行队列任务(nil=true:API/Worker 合一;
// false=只入队的纯 API/调度实例)。
func (s *Service) executesJobs() bool {
	if !s.durableQueueOn() {
		return true
	}
	return s.config.Sync.ExecuteJobs == nil || *s.config.Sync.ExecuteJobs
}

// enqueueTaskRun 队列模式的触发入口:入队(generation coalescing 合并语义)。
// 被合并 ≠ 丢弃:每次触发都在状态行递增 desired_generation(#36),
// 作业收尾 CAS 发现 completed < desired 会再入追赶作业承接。
func (s *Service) enqueueTaskRun(taskKey, trigger string, webhookEventID *uint) error {
	if s.jobs == nil {
		// fail-closed:队列开启但 Repository 没接线(裸构造)——拒绝而不是静默直跑,
		// 否则多实例下去重语义 silently 退化成双执行。
		return oekiterrors.New("durable queue enabled but execution job Repository not wired")
	}
	enqueued, err := s.jobs.Enqueue(s.bgCtx, taskKey, trigger, webhookEventID)
	if err != nil {
		return err
	}
	if enqueued {
		logx.Info("执行任务已入队", "task", taskKey, "trigger", trigger)
	} else {
		logx.Info("触发已合并:任务已有活动作业,代次已递增(收尾补跑承接)", "task", taskKey, "trigger", trigger)
	}
	return nil
}

// newInstanceID 实例标识(hostname-pid-随机):lease 认领/续租/完成的属主判据。
func newInstanceID() string {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	suffix, err := stringx.RandomToken(4, stringx.TokenHex)
	if err != nil {
		return fmt.Sprintf("%s-%d", host, os.Getpid())
	}
	return fmt.Sprintf("%s-%d-%s", host, os.Getpid(), suffix)
}

// dispatchJobLoop 派发器:周期认领并执行待处理作业。
func (s *Service) dispatchJobLoop() {
	loop.Run(s.bgCtx, loop.Config{
		Interval:   jobDispatchInterval,
		FirstDelay: 0, // 启动立即派一轮:重启接管遗留作业
		Name:       "dispatch-execution-jobs",
	}, func(ctx context.Context) {
		s.dispatchOnce()
	}).Wait()
}

// dispatchOnce 认领一批 pending 作业并异步执行。
func (s *Service) dispatchOnce() {
	if s.jobs == nil {
		return
	}
	// 队列深度观测:每轮派发前刷新一次(查询失败不影响派发)。
	if n, cerr := s.jobs.CountPending(s.bgCtx); cerr == nil {
		executionQueuePending.Set(float64(n))
	}
	ids, err := s.jobs.ListPendingIDs(s.bgCtx, jobClaimBatch)
	if err != nil {
		logx.Error("job: 查询待执行作业失败", "error", err)
		return
	}
	for _, id := range ids {
		claimed, err := s.jobs.Claim(s.bgCtx, id, s.instanceID, jobLeaseTTL)
		if err != nil {
			logx.Error("job: 认领失败", "id", id, "error", err)
			continue
		}
		if !claimed {
			continue // 被其它实例抢先,正常竞争
		}
		job, err := s.jobs.FindByID(s.bgCtx, id)
		if err != nil {
			logx.Error("job: 认领后读取失败", "id", id, "error", err)
			continue
		}
		// 等待时长(入队→认领):派发公平性/TD-8 的观察面。
		if wait := time.Since(job.QueuedAt); wait >= 0 {
			executionJobWaitSeconds.Observe(wait.Seconds())
		}
		s.executeJob(*job)
	}
}

// executeJob 执行一个已认领作业:执行权互斥(双保险,跨模式混部也安全)→
// rebuild 准备 → 执行 → finishRun(先 release 再通知,outbox/pending 闭环)。
//
// panic 安全:GoSafe  recover 后作业停留在 claimed,lease 过期由 reaper
// 接管重试(attempt+1)——宁可慢,不可丢。
//
// 尝试历史(#55):认领成功即记 Start(running),每条出口都收尾
// Finish(终态)—— 唯一漏收是 worker 崩溃,由 reaper CloseUnfinished 补收。
func (s *Service) executeJob(job model.ExecutionJob) {
	// attempt_no = 接管计数 + 退避计数 + 1(认领时点快照,见 model.ExecutionAttempt 注)。
	attemptNo := int(job.Attempt) + job.DeferCount + 1
	s.startAttempt(job.ID, job.TaskKey, attemptNo)
	s.wg.Add(1)
	async.GoSafe(func() {
		defer s.wg.Done()

		release, err := s.guard.Acquire(s.bgCtx, job.TaskKey)
		if err != nil {
			// 执行权被占(本实例或跨实例有执行在跑)——良性繁忙:退避重排,
			// 作业放回 pending 且 attempt 不增(毒丸预算只留给崩溃接管)。
			logx.Warn("job: 执行权被占,退避重排(不占接管预算)", "id", job.ID, "task", job.TaskKey, "error", err)
			wctx, wcancel := s.jobWriteCtx()
			rerr := s.jobs.Reschedule(wctx, job.ID, s.instanceID, job.LeaseVersion, jobBusyBackoff)
			wcancel()
			if rerr != nil {
				if oekiterrors.Is(rerr, repository.ErrLeaseLost) {
					logx.Warn("job: 退避重排时已失锁(作业已被其它实例接管),本实例停手", "id", job.ID)
					s.finishAttempt(job.ID, attemptNo, model.AttemptLost, "reschedule lost lease: job reclaimed by another instance")
					return
				}
				logx.Error("job: 退避重排失败", "id", job.ID, "error", rerr)
				return
			}
			executionJobsDeferredTotal.Inc()
			s.finishAttempt(job.ID, attemptNo, model.AttemptDeferred, "execution slot busy: rescheduled with backoff")
			return
		}

		task, terr := s.tasks.FindTaskByKey(job.TaskKey)
		if terr != nil || task == nil {
			s.failJobAndRelease(job, release, ErrTaskNotFound, attemptNo)
			return
		}
		if !task.Enabled {
			s.failJobAndRelease(job, release, ErrTaskDisabled, attemptNo)
			return
		}
		// rebuild 语义:拿到执行权之后再清工作目录(同直跑路径)。
		if err := s.runWithRebuildPrep(job.TaskKey, job.Trigger); err != nil {
			s.failJobAndRelease(job, release, err, attemptNo)
			return
		}

		// 执行用可取消 ctx:续租发现失锁 ⇒ 取消,旧属主立即停手(防与
		// 接管方并发推同一目标仓库 —— 脑裂分叉推送)。
		//
		// **边界声明(#37 留口子)**:取消 context 只是协作式停手,不构成
		// 互斥证明——push 系统调用进行中信号不保证及时生效。目标仓库侧的
		// 条件保护(push 前校验远端 ref 仍是预期值 / fencing token 随 push
		// 传播)超出本仓 repository 层能力,属 executor/目标平台侧的后续工作;
		// 届时 job.LeaseVersion 即现成的 fencing token,随 push 传播并在
		// 目标侧做「token 未变才放行」的条件写入。本仓先把 repository 层的
		// 续租/收尾/接管全部按纪元 fencing(#37),毒丸终态不可被旧属主
		// 覆写、续租中的作业不被 reaper 重放。
		execCtx, cancelExec := context.WithCancel(s.bgCtx)
		defer cancelExec()
		// Push 端到端 fencing:把「仍是当前属主」的断言随 ctx 注入 executor,
		// 每次远端写入前后各校验一次。失锁时 execCtx 可能已被续租协程取消,
		// 断言必须用 WithoutCancel 的派生 ctx 查库 —— 否则看到的只会是
		// context canceled,而不是真实的租约状态。
		execCtx = executor.WithFence(execCtx, func(ctx context.Context) error {
			// Detached + 有界超时(oekit async 单源):失锁查询不能被已取消的
			// 任务 ctx 带偏,也不能无限挂起。
			qctx, qcancel := async.DetachedWithTimeout(ctx, 5*time.Second)
			defer qcancel()
			return s.jobs.AssertLease(qctx, job.ID, s.instanceID, job.LeaseVersion)
		})
		stopRenew := make(chan struct{})
		renewDone := make(chan struct{})
		async.GoSafe(func() {
			defer close(renewDone)
			s.renewLeaseLoop(job.ID, job.LeaseVersion, stopRenew, cancelExec)
		})
		run, execErr := s.jobRunnerOf().Execute(execCtx, task, job.Trigger, job.WebhookEventID)
		close(stopRenew)
		// **等续租协程真正退出再收尾**:否则 Complete 把状态改成 succeeded 后,
		// 正在进行的那次 RenewLease 会因 status/lease 条件不满足返回 ErrLeaseLost,
		// 误报「续租发现已失锁」并取消一个已经完成的执行。
		<-renewDone

		s.finishRun(job.TaskKey, job.Trigger, run, execErr, release)
		var runID uint
		if run != nil {
			runID = run.ID
		}
		// 优雅停机(滚动升级):bgCtx 已取消 ⇒ 本次执行被中断,错误结果不具
		// 权威性,不得写 failed 终态(那会把本次触发在升级窗口内丢掉)。
		// 作业放回 pending 且立即可认领,由接管实例重跑;本次 run 照常收尾
		// (审计事实保留),只是作业本身不终结。
		if execErr != nil && s.bgCtx.Err() != nil {
			s.releaseJobOnShutdown(job, attemptNo)
			return
		}
		wctx, wcancel := s.jobWriteCtx()
		cerr := s.jobs.Complete(wctx, job.ID, s.instanceID, job.LeaseVersion, runID, execErr)
		wcancel()
		if cerr != nil {
			if oekiterrors.Is(cerr, repository.ErrLeaseLost) {
				logx.Error("job: 完成落库时已失锁(执行结果未入终态,作业已被其它实例接管重试)", "id", job.ID)
				s.finishAttempt(job.ID, attemptNo, model.AttemptLost, "complete lost lease: job reclaimed by another instance")
				return
			}
			// 落库失败(非失锁):尝试行保持 running,lease 过期由 reaper
			// 补收 —— 与作业本身的处置一致(Complete 失败作业也会被接管重试)。
			logx.Error("job: 完成落库失败", "id", job.ID, "error", cerr)
			return
		}
		if execErr != nil {
			executionJobsCompletedTotal.WithLabelValues("failed").Inc()
			s.finishAttempt(job.ID, attemptNo, model.AttemptFailed, execErr.Error())
		} else {
			executionJobsCompletedTotal.WithLabelValues("succeeded").Inc()
			s.finishAttempt(job.ID, attemptNo, model.AttemptSucceeded, "")
		}
	})
}

// releaseJobOnShutdown 优雅停机释放作业:放回 pending 且立即可认领,
// attempt/defer 不增;由接管实例重跑收敛。写入用独立短 ctx(bgCtx 已取消)。
func (s *Service) releaseJobOnShutdown(job model.ExecutionJob, attemptNo int) {
	wctx, wcancel := s.jobWriteCtx()
	defer wcancel()
	if err := s.jobs.Release(wctx, job.ID, s.instanceID, job.LeaseVersion); err != nil {
		if oekiterrors.Is(err, repository.ErrLeaseLost) {
			logx.Warn("job: 停机释放时已失锁(作业已被其它实例接管),本实例停手", "id", job.ID)
			s.finishAttempt(job.ID, attemptNo, model.AttemptLost, "shutdown release lost lease: job reclaimed by another instance")
			return
		}
		logx.Error("job: 停机释放失败(作业将在租约过期后被接管)", "id", job.ID, "error", err)
		return
	}
	logx.Info("job: 实例停机,作业已放回队列等待接管", "id", job.ID, "task", job.TaskKey)
	s.finishAttempt(job.ID, attemptNo, model.AttemptDeferred, "instance shutting down: job released for takeover")
}

// startAttempt 记录尝试开始(失败只留痕,不阻塞执行主链路)。
func (s *Service) startAttempt(jobID uint, taskKey string, attemptNo int) {
	if s.attempts == nil {
		return
	}
	if err := s.attempts.Start(s.bgCtx, jobID, attemptNo, s.instanceID, taskKey); err != nil {
		logx.Warn("job: 尝试记录写入失败", "job_id", jobID, "attempt", attemptNo, "error", err)
	}
}

// finishAttempt 收尾一次尝试(失败只留痕,不阻塞执行主链路)。
func (s *Service) finishAttempt(jobID uint, attemptNo int, result, note string) {
	if s.attempts == nil {
		return
	}
	// 停机路径也会走到这里:bgCtx 已取消,必须用独立短 ctx 才能落库。
	wctx, wcancel := s.jobWriteCtx()
	defer wcancel()
	if err := s.attempts.Finish(wctx, jobID, attemptNo, result, note); err != nil {
		logx.Warn("job: 尝试收尾写入失败", "job_id", jobID, "attempt", attemptNo, "result", result, "error", err)
	}
}

// failJobAndRelease 执行前失败(任务不存在/被禁用/准备工作失败):
// 不放行执行权后直接失败终态 —— 这类失败重试无意义,重放会被毒丸拦。
func (s *Service) failJobAndRelease(job model.ExecutionJob, release func(), cause error, attemptNo int) {
	release()
	logx.Warn("job: 执行前失败,作业判失败", "id", job.ID, "task", job.TaskKey, "error", cause)
	wctx, wcancel := s.jobWriteCtx()
	cerr := s.jobs.Complete(wctx, job.ID, s.instanceID, job.LeaseVersion, 0, cause)
	wcancel()
	if cerr != nil {
		if oekiterrors.Is(cerr, repository.ErrLeaseLost) {
			logx.Warn("job: 失败落库时已失锁(作业已被其它实例接管重试)", "id", job.ID)
			s.finishAttempt(job.ID, attemptNo, model.AttemptLost, "pre-exec complete lost lease: "+cause.Error())
			return
		}
		logx.Error("job: 失败落库失败", "id", job.ID, "error", cerr)
		return
	}
	executionJobsCompletedTotal.WithLabelValues("failed").Inc()
	s.finishAttempt(job.ID, attemptNo, model.AttemptFailed, cause.Error())
}

// renewLeaseLoop 执行中周期续租,直到 stop 关闭或实例退出;
// 续租发现失锁(ErrLeaseLost)⇒ Error 告警 + 取消执行 ctx(onLost),
// 旧属主不得无感继续推送。
func (s *Service) renewLeaseLoop(id uint, leaseVersion int64, stop <-chan struct{}, onLost func()) {
	tick := time.NewTicker(jobRenewInterval)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-s.bgCtx.Done():
			return
		case <-tick.C:
			if !s.renewLeaseTick(id, leaseVersion, onLost) {
				return
			}
		}
	}
}

// renewLeaseTick 续租一次:返回是否继续续租循环(false = 已失锁,该停手)。
func (s *Service) renewLeaseTick(id uint, leaseVersion int64, onLost func()) bool {
	err := s.jobs.RenewLease(s.bgCtx, id, s.instanceID, leaseVersion, jobLeaseTTL)
	switch {
	case err == nil:
		return true
	case oekiterrors.Is(err, repository.ErrLeaseLost):
		// 失锁:执行权已被其它实例接管,继续执行 = 脑裂分叉推送。
		logx.Error("job: 续租发现已失锁,中止本次执行", "id", id, "error", err)
		if onLost != nil {
			onLost()
		}
		return false
	default:
		logx.Warn("job: 续租失败(lease 过期将被接管重试)", "id", id, "error", err)
		return true
	}
}

// reaperJobLoop 过期租约接管 + 已完成作业清理。
func (s *Service) reaperJobLoop() {
	loop.Run(s.bgCtx, loop.Config{
		Interval:   jobReaperInterval,
		FirstDelay: jobReaperInterval,
		Name:       "reap-execution-jobs",
	}, func(ctx context.Context) {
		s.reapExpiredJobs()
	}).Wait()
}

// reapExpiredJobs claimed 且 lease 过期 ⇒ 放回 pending(attempt+1,其它实例
// 可接管);attempt 超限 ⇒ 判 failed 毒丸。对应评审验收:
// 「Worker 执行时被 K8s 驱逐 ⇒ Lease 到期后可安全接管」。
// 尝试历史补收(#55):被接管/毒丸作业上停在 running 的尝试行补终态
// (lost/poisoned)—— worker 侧已真实收尾的行不受影响。
func (s *Service) reapExpiredJobs() {
	if s.jobs == nil {
		return
	}
	requeued, poisoned, expiredIDs, poisonedIDs, err := s.jobs.RequeueExpired(s.bgCtx, time.Now())
	if err != nil {
		logx.Error("job: 接管过期作业失败", "error", err)
		return
	}
	if requeued > 0 || poisoned > 0 {
		executionJobsRequeuedTotal.Add(float64(requeued))
		executionJobsPoisonedTotal.Add(float64(poisoned))
		logx.Info("job: 接管过期作业", "requeued", requeued, "poisoned", poisoned)
		if s.attempts != nil {
			if aerr := s.attempts.CloseUnfinished(s.bgCtx, expiredIDs, poisonedIDs); aerr != nil {
				logx.Warn("job: 悬挂尝试补收失败", "error", aerr)
			}
		}
	}
	if _, err := s.jobs.CleanupFinished(context.Background(), jobFinishedRetention); err != nil {
		logx.Warn("job: 清理已完成作业失败", "error", err)
	}
	// 尝试历史保留期独立于作业本体(默认 30 天,审计窗口更长)。
	if s.attempts != nil {
		if _, err := s.attempts.CleanupOlderThan(context.Background(), jobAttemptRetention); err != nil {
			logx.Warn("job: 清理尝试历史失败", "error", err)
		}
	}
}

// ListJobAttempts 任一作业的完整尝试历史(#55 验收:attempt_no / worker /
// 起止 / 结果)。运行记录(sync_runs)表达业务结果,本 API 表达执行历史。
func (s *Service) ListJobAttempts(ctx context.Context, jobID uint) ([]model.ExecutionAttempt, error) {
	if s.attempts == nil {
		return nil, nil
	}
	return s.attempts.ListByJob(ctx, jobID)
}

// ListRunAttempts 按 run 反查尝试历史(#77):壳层只有 run 维度,
// 经 execution_jobs.run_id 两跳定位。直跑/毒丸路径返回空集(见 repo 注)。
func (s *Service) ListRunAttempts(ctx context.Context, runID uint) ([]model.ExecutionAttempt, error) {
	if s.attempts == nil {
		return nil, nil
	}
	return s.attempts.ListByRun(ctx, runID)
}

// ListTaskAttempts 按任务聚合尝试历史(TD-9):尝试行带冗余 task_key,
// 作业本体按 7 天清理后仍可查(毒丸路径 run_id 为空也能查)。
// limit<=0 由仓库层默认 200 截断;taskKey 为空返回空集。
func (s *Service) ListTaskAttempts(ctx context.Context, taskKey string, limit int) ([]model.ExecutionAttempt, error) {
	if s.attempts == nil || taskKey == "" {
		return nil, nil
	}
	return s.attempts.ListByTask(ctx, taskKey, limit)
}
