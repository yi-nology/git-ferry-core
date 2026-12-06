package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/model"
)

// blockingRunner 假执行器:进入后阻塞到 ctx 取消,返回 ctx.Err()。
// 用来精确控制「执行中被优雅停机打断」的时点,不跑真实 git 同步。
type blockingRunner struct {
	started chan struct{}
	once    sync.Once
	calls   atomic.Int32
}

func (r *blockingRunner) Execute(ctx context.Context, _ *model.SyncTask, _ string, _ *uint) (*model.SyncRun, error) {
	r.calls.Add(1)
	r.once.Do(func() { close(r.started) })
	<-ctx.Done()
	return nil, ctx.Err()
}

// errorRunner 立即返回错误的假执行器(非停机失败路径)。
type errorRunner struct{ err error }

func (r errorRunner) Execute(context.Context, *model.SyncTask, string, *uint) (*model.SyncRun, error) {
	return nil, r.err
}

// TestRollingUpgrade_ShutdownRequeuesInFlightJob 滚动升级:实例 A 执行中被
// 优雅停机(Stop 取消 bgCtx)⇒ 作业不得写 failed 终态、也不得停在 claimed
// 等租约过期,而是放回 pending 且**立即可被 B 认领**;attempt/defer 不增。
func TestRollingUpgrade_ShutdownRequeuesInFlightJob(t *testing.T) {
	svc := newQueueTestService(t, "q-upgrade", &model.Config{Sync: model.SyncConfig{DurableQueue: true}})
	bgCtx, bgCancel := context.WithCancel(context.Background())
	svc.bgCtx, svc.bgCancel = bgCtx, bgCancel
	svc.instanceID = "worker-A"

	runner := &blockingRunner{started: make(chan struct{})}
	svc.runner = runner

	require.NoError(t, svc.RunTaskAsync("q-upgrade", model.TriggerManual, nil))
	ids, err := svc.jobs.ListPendingIDs(context.Background(), 10)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	jobID := ids[0]
	claimed, err := svc.jobs.Claim(context.Background(), jobID, svc.instanceID, time.Minute)
	require.NoError(t, err)
	require.True(t, claimed)
	claimedJob, err := svc.jobs.FindByID(context.Background(), jobID)
	require.NoError(t, err)
	claimedVersion := claimedJob.LeaseVersion

	svc.executeJob(*claimedJob)
	<-runner.started
	bgCancel() // 等价于 Service.Stop 的第一步
	svc.wg.Wait()

	job, err := svc.jobs.FindByID(context.Background(), jobID)
	require.NoError(t, err)
	assert.Equal(t, model.JobStatusPending, job.Status, "停机中断不得写 failed 终态")
	assert.Empty(t, job.Owner)
	assert.Nil(t, job.LeaseUntil, "放回后必须立即可认领,不得等租约过期")
	assert.Equal(t, 0, job.Attempt, "优雅停机不是崩溃接管")
	assert.Equal(t, 1, job.DeferCount, "停机释放计入非接管重排,推进 attempt_no")
	assert.Greater(t, job.LeaseVersion, claimedVersion, "释放必须关闭本租约纪元")

	ok, err := svc.jobs.Claim(context.Background(), jobID, "worker-B", time.Minute)
	require.NoError(t, err)
	assert.True(t, ok, "新实例必须能立即接管,无需等 5 分钟租约过期")
}

// TestRollingUpgrade_NormalFailureStillFails 非停机错误仍写 failed 终态:
// 「停机放回」只针对 bgCtx 已取消的中断,不得把真实失败也变成重试。
func TestRollingUpgrade_NormalFailureStillFails(t *testing.T) {
	svc := newQueueTestService(t, "q-upgrade-fail", &model.Config{Sync: model.SyncConfig{DurableQueue: true}})
	svc.instanceID = "worker-A"
	svc.runner = errorRunner{err: errors.New("source repo gone")}

	require.NoError(t, svc.RunTaskAsync("q-upgrade-fail", model.TriggerManual, nil))
	ids, err := svc.jobs.ListPendingIDs(context.Background(), 10)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	claimed, err := svc.jobs.Claim(context.Background(), ids[0], svc.instanceID, time.Minute)
	require.NoError(t, err)
	require.True(t, claimed)
	job, err := svc.jobs.FindByID(context.Background(), ids[0])
	require.NoError(t, err)

	svc.executeJob(*job)
	svc.wg.Wait()

	after, err := svc.jobs.FindByID(context.Background(), ids[0])
	require.NoError(t, err)
	assert.Equal(t, model.JobStatusFailed, after.Status)
	assert.Contains(t, after.Error, "source repo gone")
}
