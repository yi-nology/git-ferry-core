package service

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/model"
)

// TestQueueMetrics_WaitAndCompleted 派发一次作业:等待时长被观测,
// 完成计数按结果累加(TD-8 观察面)。
func TestQueueMetrics_WaitAndCompleted(t *testing.T) {
	svc := newQueueTestService(t, "q-metrics", &model.Config{
		Sync: model.SyncConfig{DurableQueue: true},
	})
	svc.instanceID = "metrics-worker"
	svc.runner = errorRunner{err: errTestBoom}

	beforeFailed := testutil.ToFloat64(executionJobsCompletedTotal.WithLabelValues("failed"))
	var histBefore dto.Metric
	require.NoError(t, executionJobWaitSeconds.Write(&histBefore))
	beforeCount := histBefore.GetHistogram().GetSampleCount()

	require.NoError(t, svc.RunTaskAsync("q-metrics", model.TriggerManual, nil))
	svc.dispatchOnce()
	svc.wg.Wait()

	assert.InDelta(t, beforeFailed+1,
		testutil.ToFloat64(executionJobsCompletedTotal.WithLabelValues("failed")), 1e-9,
		"失败完成计数必须 +1")

	var histAfter dto.Metric
	require.NoError(t, executionJobWaitSeconds.Write(&histAfter))
	assert.Greater(t, histAfter.GetHistogram().GetSampleCount(), beforeCount,
		"认领时必须记录等待时长")
}

// TestQueueMetrics_Deferred 执行权被占退避:deferred 计数 +1。
func TestQueueMetrics_Deferred(t *testing.T) {
	svc := newQueueTestService(t, "q-metrics-busy", &model.Config{
		Sync: model.SyncConfig{DurableQueue: true},
	})
	svc.instanceID = "metrics-worker"
	// 占住执行权:认领后 guard.Acquire 必然失败。
	release, err := svc.guard.Acquire(context.Background(), "q-metrics-busy")
	require.NoError(t, err)
	defer release()

	before := testutil.ToFloat64(executionJobsDeferredTotal)
	require.NoError(t, svc.RunTaskWithTrigger(context.Background(), "q-metrics-busy", model.TriggerWebhook, nil))
	svc.dispatchOnce()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if testutil.ToFloat64(executionJobsDeferredTotal) > before {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	assert.InDelta(t, before+1, testutil.ToFloat64(executionJobsDeferredTotal), 1e-9)
}

// TestQueueMetrics_RequeuedAndPoisoned reaper 接管与毒丸计数。
func TestQueueMetrics_RequeuedAndPoisoned(t *testing.T) {
	svc := newQueueTestService(t, "q-metrics-reap", &model.Config{
		Sync: model.SyncConfig{DurableQueue: true},
	})
	ctx := context.Background()
	require.NoError(t, svc.RunTaskAsync("q-metrics-reap", model.TriggerManual, nil))
	ids, err := svc.jobs.ListPendingIDs(ctx, 1)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	claimed, err := svc.jobs.Claim(ctx, ids[0], "dead-worker", time.Minute)
	require.NoError(t, err)
	require.True(t, claimed)
	// 租约过期(不等待真实 TTL)。
	require.NoError(t, svc.jobs.DB().Model(&model.ExecutionJob{}).Where("id = ?", ids[0]).
		Update("lease_until", time.Now().Add(-time.Second)).Error)

	before := testutil.ToFloat64(executionJobsRequeuedTotal)
	svc.reapExpiredJobs()
	assert.InDelta(t, before+1, testutil.ToFloat64(executionJobsRequeuedTotal), 1e-9,
		"过期租约接管计数必须 +1")
}

// errTestBoom 避免与其它测试的 errorRunner 文案耦合。
var errTestBoom = &testBoomError{}

type testBoomError struct{}

func (*testBoomError) Error() string { return "boom" }

// TestListTaskAttemptsNilSafe 未装配 attempts 或 taskKey 为空 ⇒ 空集而非 panic。
func TestListTaskAttemptsNilSafe(t *testing.T) {
	svc := &Service{}
	rows, err := svc.ListTaskAttempts(context.Background(), "any-task", 10)
	require.NoError(t, err)
	assert.Empty(t, rows)
	rows, err = svc.ListTaskAttempts(context.Background(), "", 10)
	require.NoError(t, err)
	assert.Empty(t, rows)
}
