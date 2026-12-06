package model

import "time"

// 执行尝试(execution_attempts)结果常量。
//
// 尝试历史与运行记录分离(#55):运行记录(sync_runs)只表达**业务结果**,
// 「这个 job 一共试了几次、每次在哪个 worker、各失败在哪一步」由本表独立
// 表达 —— 作业执行记录(execution_jobs)只有 attempt 计数,没有逐次明细。
const (
	// AttemptRunning 已认领、尚未收尾(worker 执行中)。
	AttemptRunning = "running"
	// AttemptSucceeded 本次尝试执行完成且无错误。
	AttemptSucceeded = "succeeded"
	// AttemptFailed 本次尝试执行完成但带错误(业务失败)。
	AttemptFailed = "failed"
	// AttemptDeferred 执行权被占(良性繁忙)退避重排,attempt 不增(队列语义)。
	AttemptDeferred = "deferred"
	// AttemptLost lease 过期被接管/收尾时已失锁 —— worker 侧本次尝试
	// 未能把自己的结果写入终态(reaper 或其它实例接手)。
	AttemptLost = "lost"
	// AttemptPoisoned reaper 判毒丸(接管次数超 MaxJobAttempts),作业丢弃。
	AttemptPoisoned = "poisoned"
)

// ExecutionAttempt 执行队列作业的逐次尝试记录(ROADMAP §3:
// execution_attempts(job_id, attempt_no, worker_id, started_at, finished_at, result))。
//
// 写入时机与队列生命周期一一对应(service/queue.go):
//   - Claim 成功 ⇒ Start(running);
//   - Complete 成功 ⇒ Finish(succeeded/failed);
//   - Reschedule(繁忙退避)⇒ Finish(deferred);
//   - Complete/Reschedule 返回 ErrLeaseLost ⇒ Finish(lost);
//   - reaper 接管(RequeueExpired)⇒ CloseUnfinished(lost/poisoned)。
//
// AttemptNo 与 execution_jobs 的接管计数/退避计数的关系:
// attempt_no = job.Attempt + job.DeferCount + 1(认领时点的快照)。
// 每次认领事件之间恰好发生一次计数递增(退避 +DeferCount / 接管 +Attempt),
// 故 attempt_no 按作业单调且唯一,(job_id, attempt_no) 唯一索引兜底。
type ExecutionAttempt struct {
	ID uint `json:"id" gorm:"primaryKey"`
	// JobID 所属执行作业。
	JobID uint `json:"jobId" gorm:"not null;uniqueIndex:uk_execution_attempts_job_attempt,priority:1"`
	// AttemptNo 第几次尝试(1 起),见结构注。
	AttemptNo int `json:"attemptNo" gorm:"not null;uniqueIndex:uk_execution_attempts_job_attempt,priority:2"`
	// TaskKey 冗余任务 key(TD-9):作业本体按 7 天清理、尝试历史保留 30 天,
	// 作业删除后仍可按任务聚合查询(否则只剩 run_id 反查,毒丸路径 run_id
	// 为空则查不到)。迁移 v24 从 execution_jobs 回填旧行。
	TaskKey string `json:"taskKey" gorm:"size:128;not null;default:'';index"`
	// WorkerID 认领实例标识(execution_jobs.owner 同源)。
	WorkerID string `json:"workerId" gorm:"size:64;not null"`
	// StartedAt 认领(开始执行)时间。
	StartedAt time.Time `json:"startedAt" gorm:"not null;index"`
	// FinishedAt 收尾时间;nil = 仍在执行(worker 崩溃时由 reaper 补收)。
	FinishedAt *time.Time `json:"finishedAt"`
	// Result ∈ Attempt* 常量。
	Result string `json:"result" gorm:"size:20;not null;default:running;index"`
	// Note 收尾备注(失败原因/失锁上下文,观测面)。
	Note string `json:"note" gorm:"type:text"`
}

func (ExecutionAttempt) TableName() string { return TableExecutionAttempts }
