package repository

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/yi-nology/git-ferry-core/model"
)

func setupAttemptTestDB(t *testing.T) *ExecutionAttemptRepository {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.ExecutionAttempt{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	return NewExecutionAttemptRepository(db)
}

// TestExecutionAttempt_StartFinishList 全生命周期:Start(running) →
// Finish(终态) → ListByJob 完整历史(#55 验收:attempt_no / worker /
// 起止 / 结果)。
func TestExecutionAttempt_StartFinishList(t *testing.T) {
	d := setupAttemptTestDB(t)
	ctx := context.Background()

	require.NoError(t, d.Start(ctx, 7, 1, "worker-a", "task-x"))
	require.NoError(t, d.Start(ctx, 7, 2, "worker-b", "task-x"))
	require.NoError(t, d.Finish(ctx, 7, 1, model.AttemptSucceeded, ""))
	require.NoError(t, d.Finish(ctx, 7, 2, model.AttemptFailed, "push rejected"))

	rows, err := d.ListByJob(ctx, 7)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, 1, rows[0].AttemptNo)
	assert.Equal(t, "worker-a", rows[0].WorkerID)
	assert.Equal(t, model.AttemptSucceeded, rows[0].Result)
	assert.NotNil(t, rows[0].FinishedAt)
	assert.Equal(t, 2, rows[1].AttemptNo)
	assert.Equal(t, model.AttemptFailed, rows[1].Result)
	assert.Equal(t, "push rejected", rows[1].Note)
}

// TestExecutionAttempt_StartIdempotent 重复 Start 静默跳过(唯一索引兜底):
// 同一认领被重复记录不产生脏行。
func TestExecutionAttempt_StartIdempotent(t *testing.T) {
	d := setupAttemptTestDB(t)
	ctx := context.Background()

	require.NoError(t, d.Start(ctx, 3, 1, "worker-a", "task-x"))
	require.NoError(t, d.Start(ctx, 3, 1, "worker-a", "task-x"))

	rows, err := d.ListByJob(ctx, 3)
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}

// TestExecutionAttempt_CloseUnfinished reaper 补收:只动 finished_at IS NULL
// 的悬挂行;worker 侧已真实收尾的行(哪怕被先标了 lost)不被改写;
// 毒丸作业的悬挂行标 poisoned。
func TestExecutionAttempt_CloseUnfinished(t *testing.T) {
	d := setupAttemptTestDB(t)
	ctx := context.Background()

	// 作业 10:两次尝试,第一次已 succeeded,第二次悬挂 → lost
	require.NoError(t, d.Start(ctx, 10, 1, "worker-a", "task-x"))
	require.NoError(t, d.Finish(ctx, 10, 1, model.AttemptSucceeded, ""))
	require.NoError(t, d.Start(ctx, 10, 2, "worker-a", "task-x"))
	// 作业 11:悬挂 → poisoned
	require.NoError(t, d.Start(ctx, 11, 3, "worker-b", "task-x"))
	// 作业 12:悬挂 → lost(不在毒丸集合)
	require.NoError(t, d.Start(ctx, 12, 1, "worker-c", "task-x"))

	require.NoError(t, d.CloseUnfinished(ctx, []uint{10, 11, 12}, []uint{11}))

	rows, err := d.ListByJob(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, model.AttemptSucceeded, rows[0].Result, "已收尾的行不得被补收改写")
	assert.Equal(t, model.AttemptLost, rows[1].Result)

	rows, err = d.ListByJob(ctx, 11)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.AttemptPoisoned, rows[0].Result)

	rows, err = d.ListByJob(ctx, 12)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.AttemptLost, rows[0].Result)
}

// TestExecutionAttempt_FinishAuthoritative worker 侧收尾是权威写:
// 即使 reaper 已把悬挂行标了 lost,worker 随后的真实结果覆盖之
// (最终态 = 真相)。
func TestExecutionAttempt_FinishAuthoritative(t *testing.T) {
	d := setupAttemptTestDB(t)
	ctx := context.Background()

	require.NoError(t, d.Start(ctx, 5, 1, "worker-a", "task-x"))
	require.NoError(t, d.CloseUnfinished(ctx, []uint{5}, nil))
	require.NoError(t, d.Finish(ctx, 5, 1, model.AttemptSucceeded, ""))

	rows, err := d.ListByJob(ctx, 5)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.AttemptSucceeded, rows[0].Result)
}

// TestExecutionAttempt_ConcurrentStart 单胜者并发测试(#55:确定性并发测试):
// N 个 goroutine 同时 Start 同一 (job, attempt),恰好落一行。
func TestExecutionAttempt_ConcurrentStart(t *testing.T) {
	d := setupAttemptTestDB(t)
	ctx := context.Background()

	const n = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(worker string) {
			defer wg.Done()
			<-start
			errs <- d.Start(ctx, 99, 1, worker, "task-concurrent")
		}("worker-" + time.Now().Format("150405") + "-" + string(rune('a'+i%26)))
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	rows, err := d.ListByJob(ctx, 99)
	require.NoError(t, err)
	assert.Len(t, rows, 1, "并发 Start 必须恰好落一行(唯一索引单胜者)")
}

// TestExecutionAttempt_CleanupOlderThan 保留期清理只删老行。
func TestExecutionAttempt_CleanupOlderThan(t *testing.T) {
	d := setupAttemptTestDB(t)
	ctx := context.Background()

	require.NoError(t, d.Start(ctx, 1, 1, "worker-a", "task-x"))
	// 手动把 started_at 拨老
	require.NoError(t, d.db.Model(&model.ExecutionAttempt{}).
		Where("1=1").Update("started_at", time.Now().Add(-31*24*time.Hour)).Error)
	require.NoError(t, d.Start(ctx, 2, 1, "worker-b", "task-x"))

	removed, err := d.CleanupOlderThan(ctx, 30*24*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, int64(1), removed)
	rows, err := d.ListByJob(ctx, 2)
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}

// TestExecutionAttempt_ListByRun 按 run 反查(#77):两跳 JOIN;run=0 或无 job 返回空集。
func TestExecutionAttempt_ListByRun(t *testing.T) {
	d := setupAttemptTestDB(t)
	// 该测试库没有 execution_jobs 表:补建并造一条 job(run_id=9) + 两行尝试
	require.NoError(t, d.db.Exec(`CREATE TABLE execution_jobs (id INTEGER PRIMARY KEY, run_id INTEGER)`).Error)
	require.NoError(t, d.db.Exec(`INSERT INTO execution_jobs (id, run_id) VALUES (42, 9)`).Error)
	require.NoError(t, d.Start(context.Background(), 42, 1, "worker-a", "task-x"))
	require.NoError(t, d.Finish(context.Background(), 42, 1, model.AttemptSucceeded, ""))
	require.NoError(t, d.Start(context.Background(), 42, 2, "worker-b", "task-x"))
	require.NoError(t, d.Finish(context.Background(), 42, 2, model.AttemptLost, "reclaimed"))

	rows, err := d.ListByRun(context.Background(), 9)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, 1, rows[0].AttemptNo)
	assert.Equal(t, "worker-a", rows[0].WorkerID)
	assert.Equal(t, model.AttemptSucceeded, rows[0].Result)
	assert.Equal(t, model.AttemptLost, rows[1].Result)

	empty, err := d.ListByRun(context.Background(), 0)
	require.NoError(t, err)
	assert.Empty(t, empty, "run=0 必须空集")
	empty, err = d.ListByRun(context.Background(), 999)
	require.NoError(t, err)
	assert.Empty(t, empty, "无 job 的 run 空集")
}

// TestExecutionAttempt_ListByTask 作业本体清理后仍可按任务聚合(TD-9):
// 尝试行带冗余 task_key,不依赖 execution_jobs 存在。
func TestExecutionAttempt_ListByTask(t *testing.T) {
	d := setupAttemptTestDB(t)
	ctx := context.Background()

	require.NoError(t, d.Start(ctx, 101, 1, "worker-a", "task-keep"))
	require.NoError(t, d.Finish(ctx, 101, 1, model.AttemptSucceeded, ""))
	require.NoError(t, d.Start(ctx, 102, 1, "worker-b", "task-other"))

	rows, err := d.ListByTask(ctx, "task-keep", 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "task-keep", rows[0].TaskKey)
	assert.Equal(t, model.AttemptSucceeded, rows[0].Result)

	other, err := d.ListByTask(ctx, "task-other", 0)
	require.NoError(t, err)
	require.Len(t, other, 1)

	empty, err := d.ListByTask(ctx, "missing", 0)
	require.NoError(t, err)
	assert.Empty(t, empty)

	none, err := d.ListByTask(ctx, "", 0)
	require.NoError(t, err)
	assert.Empty(t, none)
}
