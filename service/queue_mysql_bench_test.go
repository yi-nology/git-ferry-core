//go:build integration

package service

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

// TestMySQLQueueBaseline 真实 MySQL 的队列基线(不是 SQLite 替身):
// 入队吞吐 + Claim 延迟分位。CI 不跑;显式设置 GITFERRY_BENCH_MYSQL_DSN 开启。
//
// 例:GITFERRY_BENCH_MYSQL_DSN='root:benchpass@tcp(127.0.0.1:13306)/gitferry_bench?parseTime=true&loc=Local&charset=utf8mb4' \
//
//	go test -tags integration ./service -run TestMySQLQueueBaseline -v
func TestMySQLQueueBaseline(t *testing.T) {
	dsn := os.Getenv("GITFERRY_BENCH_MYSQL_DSN")
	if dsn == "" {
		t.Skip("GITFERRY_BENCH_MYSQL_DSN 未设置,跳过真实 MySQL 基线")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(32)
	sqlDB.SetMaxIdleConns(32)
	require.NoError(t, db.AutoMigrate(&model.ExecutionJob{}, &model.ExecutionTaskState{}))
	// MySQL 不支持 CREATE INDEX IF NOT EXISTS;重复建索引错误可忽略。
	if ierr := db.Exec(
		"CREATE UNIQUE INDEX uk_execution_jobs_active_slot ON execution_jobs (active_key)").Error; ierr != nil &&
		!strings.Contains(strings.ToLower(ierr.Error()), "duplicate") {
		require.NoError(t, ierr)
	}

	d := repository.NewExecutionJobRepository(db)
	ctx := context.Background()
	// 清理必须同时清代次账本:只删 jobs 会让 task_states 仍指向旧作业,
	// 后续 Enqueue 被当成「已有活动作业」而拒绝(ok=false)。
	clearJobs := func() {
		require.NoError(t, db.Exec("DELETE FROM execution_jobs").Error)
		require.NoError(t, db.Exec("DELETE FROM execution_task_states").Error)
	}

	// 1) 入队吞吐(单连接串行,测的是 DB 往返;生产并发派发器见下)
	for _, n := range []int{100, 1000, 10000} {
		clearJobs()
		start := time.Now()
		for i := 0; i < n; i++ {
			ok, err := d.Enqueue(ctx, fmt.Sprintf("bench-%d-%d", n, i), model.TriggerManual, nil)
			require.NoError(t, err)
			require.True(t, ok)
		}
		elapsed := time.Since(start)
		t.Logf("enqueue n=%d elapsed=%s rate=%.0f/s", n, elapsed, float64(n)/elapsed.Seconds())
	}

	// 2) Claim 延迟分位(1000 个 pending 逐条认领)
	clearJobs()
	const claims = 1000
	for i := 0; i < claims; i++ {
		_, err := d.Enqueue(ctx, fmt.Sprintf("claim-%d", i), model.TriggerManual, nil)
		require.NoError(t, err)
	}
	ids, err := d.ListPendingIDs(ctx, claims)
	require.NoError(t, err)
	require.Len(t, ids, claims)
	lat := make([]time.Duration, 0, claims)
	start := time.Now()
	for _, id := range ids {
		t0 := time.Now()
		ok, err := d.Claim(ctx, id, "bench-worker", 5*time.Minute)
		require.NoError(t, err)
		require.True(t, ok)
		lat = append(lat, time.Since(t0))
	}
	elapsed := time.Since(start)
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	p := func(q float64) time.Duration { return lat[int(float64(len(lat)-1)*q)] }
	t.Logf("claim n=%d elapsed=%s rate=%.0f/s p50=%s p95=%s p99=%s max=%s",
		claims, elapsed, float64(claims)/elapsed.Seconds(),
		p(0.50), p(0.95), p(0.99), lat[len(lat)-1])

	// 3) 多 worker 并发认领(3/5/10):作业分片给各 worker,验证 MySQL
	// 并发路径的吞吐与延迟;每个作业必须且只能被认领一次。
	for _, workers := range []int{3, 5, 10} {
		clearJobs()
		const n = 2000
		for i := 0; i < n; i++ {
			_, err := d.Enqueue(ctx, fmt.Sprintf("mw-%d-%d", workers, i), model.TriggerManual, nil)
			require.NoError(t, err)
		}
		ids, err := d.ListPendingIDs(ctx, n)
		require.NoError(t, err)
		require.Len(t, ids, n)

		var next atomic.Int64
		var claimed atomic.Int64
		errCh := make(chan error, workers)
		lat := make([]time.Duration, n)
		start := time.Now()
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(name string) {
				defer wg.Done()
				for {
					i := int(next.Add(1)) - 1
					if i >= len(ids) {
						return
					}
					t0 := time.Now()
					ok, cerr := d.Claim(ctx, ids[i], name, 5*time.Minute)
					if cerr != nil {
						errCh <- cerr
						return
					}
					if !ok {
						errCh <- fmt.Errorf("job %d claim lost or duplicated", ids[i])
						return
					}
					lat[i] = time.Since(t0)
					claimed.Add(1)
				}
			}(fmt.Sprintf("mw-%d", w))
		}
		wg.Wait()
		close(errCh)
		for e := range errCh {
			require.NoError(t, e)
		}
		require.EqualValues(t, n, claimed.Load(), "每个作业必须且只能被认领一次")
		elapsed := time.Since(start)
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		p := func(q float64) time.Duration { return lat[int(float64(len(lat)-1)*q)] }
		t.Logf("multi-claim workers=%d n=%d elapsed=%s rate=%.0f/s p50=%s p95=%s p99=%s",
			workers, n, elapsed, float64(n)/elapsed.Seconds(), p(0.50), p(0.95), p(0.99))
	}

	// 4) 同一作业并发认领:MySQL 行级条件更新必须恰好一个胜者。
	clearJobs()
	_, err = d.Enqueue(ctx, "single-winner", model.TriggerManual, nil)
	require.NoError(t, err)
	one, err := d.ListPendingIDs(ctx, 1)
	require.NoError(t, err)
	require.Len(t, one, 1)
	var wins atomic.Int64
	var cwg sync.WaitGroup
	for w := 0; w < 10; w++ {
		cwg.Add(1)
		go func(name string) {
			defer cwg.Done()
			ok, cerr := d.Claim(ctx, one[0], name, time.Minute)
			require.NoError(t, cerr)
			if ok {
				wins.Add(1)
			}
		}(fmt.Sprintf("race-%d", w))
	}
	cwg.Wait()
	require.EqualValues(t, 1, wins.Load(), "同一作业并发 Claim 必须恰好一个胜者")

	// 5) 租约接管:worker-a 过期后由 reaper 放回,worker-b 认领;
	//    a 的 fencing 断言必须失锁。
	clearJobs()
	_, err = d.Enqueue(ctx, "takeover", model.TriggerManual, nil)
	require.NoError(t, err)
	ids, err = d.ListPendingIDs(ctx, 1)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]
	claimed, err := d.Claim(ctx, id, "worker-a", time.Minute)
	require.NoError(t, err)
	require.True(t, claimed)
	job, err := d.FindByID(ctx, id)
	require.NoError(t, err)
	verA := job.LeaseVersion
	require.NoError(t, db.Model(&model.ExecutionJob{}).Where("id = ?", id).
		Update("lease_until", time.Now().Add(-time.Second)).Error)
	requeued, poisoned, _, _, err := d.RequeueExpired(ctx, time.Now())
	require.NoError(t, err)
	require.GreaterOrEqual(t, requeued, int64(1))
	require.Zero(t, poisoned)
	claimed, err = d.Claim(ctx, id, "worker-b", time.Minute)
	require.NoError(t, err)
	require.True(t, claimed, "接管后新属主应可认领")
	require.ErrorIs(t, d.AssertLease(ctx, id, "worker-a", verA), repository.ErrLeaseLost,
		"旧属主的 fencing 断言必须失锁")
	job, err = d.FindByID(ctx, id)
	require.NoError(t, err)
	require.NoError(t, d.AssertLease(ctx, id, "worker-b", job.LeaseVersion))
	t.Logf("lease takeover: requeued=%d new_lease_version=%d", requeued, job.LeaseVersion)

	// 6) 多实例强杀/滚动升级:第二条 MySQL 连接模拟另一进程。A 认领后
	//    失联,B 的 reaper 接管并完成;B 完成后 A 的收尾/断言都必须失锁,
	//    终态与 run_id 不被旧属主覆写。
	dbB, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlDBB, err := dbB.DB()
	require.NoError(t, err)
	sqlDBB.SetMaxOpenConns(8)
	dB := repository.NewExecutionJobRepository(dbB)

	clearJobs()
	_, err = d.Enqueue(ctx, "kill-takeover", model.TriggerManual, nil)
	require.NoError(t, err)
	ids, err = d.ListPendingIDs(ctx, 1)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id = ids[0]
	claimed, err = d.Claim(ctx, id, "instance-a", time.Minute)
	require.NoError(t, err)
	require.True(t, claimed)
	jobA, err := d.FindByID(ctx, id)
	require.NoError(t, err)
	verA = jobA.LeaseVersion
	// A 失联:租约过期(不等待真实时间),由 B 的 reaper 接管
	require.NoError(t, db.Model(&model.ExecutionJob{}).Where("id = ?", id).
		Update("lease_until", time.Now().Add(-time.Second)).Error)
	requeued, _, _, _, err = dB.RequeueExpired(ctx, time.Now())
	require.NoError(t, err)
	require.GreaterOrEqual(t, requeued, int64(1))
	claimed, err = dB.Claim(ctx, id, "instance-b", time.Minute)
	require.NoError(t, err)
	require.True(t, claimed)
	jobB, err := dB.FindByID(ctx, id)
	require.NoError(t, err)
	verB := jobB.LeaseVersion
	// A 的收尾与 fencing 断言必须失锁(旧纪元不得写终态)
	require.ErrorIs(t, d.Complete(ctx, id, "instance-a", verA, 99, nil), repository.ErrLeaseLost)
	require.ErrorIs(t, d.AssertLease(ctx, id, "instance-a", verA), repository.ErrLeaseLost)
	require.NoError(t, dB.Complete(ctx, id, "instance-b", verB, 7, nil))
	final, err := d.FindByID(ctx, id)
	require.NoError(t, err)
	require.Equal(t, model.JobStatusSucceeded, final.Status)
	require.NotNil(t, final.RunID)
	require.Equal(t, uint(7), *final.RunID)
	t.Logf("multi-instance kill/takeover: A(ver=%d) lost, B(ver=%d) completed run=%d",
		verA, verB, *final.RunID)
}

// TestMySQLQueueRollingUpgradeRelease 滚动升级(真实 MySQL):实例 A 执行中
// 优雅停机 ⇒ Release 把作业放回 pending 且**立即可认领**(不需要等 5 分钟
// 租约过期);B 立即接管并完成,旧属主 A 的收尾/fencing 全部失锁。
func TestMySQLQueueRollingUpgradeRelease(t *testing.T) {
	dsn := os.Getenv("GITFERRY_BENCH_MYSQL_DSN")
	if dsn == "" {
		t.Skip("GITFERRY_BENCH_MYSQL_DSN 未设置,跳过滚动升级接管测试")
	}
	dbA, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlA, err := dbA.DB()
	require.NoError(t, err)
	sqlA.SetMaxOpenConns(8)
	require.NoError(t, dbA.AutoMigrate(&model.ExecutionJob{}, &model.ExecutionTaskState{}))
	require.NoError(t, dbA.Exec("DELETE FROM execution_jobs").Error)
	require.NoError(t, dbA.Exec("DELETE FROM execution_task_states").Error)

	dbB, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlB, err := dbB.DB()
	require.NoError(t, err)
	sqlB.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = sqlA.Close(); _ = sqlB.Close() })

	dA := repository.NewExecutionJobRepository(dbA)
	dB := repository.NewExecutionJobRepository(dbB)
	ctx := context.Background()

	// A 入队并认领(执行中)
	_, err = dA.Enqueue(ctx, "rolling-upgrade", model.TriggerManual, nil)
	require.NoError(t, err)
	ids, err := dA.ListPendingIDs(ctx, 1)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	id := ids[0]
	claimed, err := dA.Claim(ctx, id, "instance-a", time.Minute)
	require.NoError(t, err)
	require.True(t, claimed)
	jobA, err := dA.FindByID(ctx, id)
	require.NoError(t, err)
	verA := jobA.LeaseVersion

	// A 优雅停机:释放而不是写 failed / 等租约过期
	require.NoError(t, dA.Release(ctx, id, "instance-a", verA))
	released, err := dA.FindByID(ctx, id)
	require.NoError(t, err)
	require.Equal(t, model.JobStatusPending, released.Status)
	require.Nil(t, released.LeaseUntil, "释放后必须立即可认领")
	require.Equal(t, 0, released.Attempt, "停机释放不烧毒丸预算")
	require.Equal(t, 1, released.DeferCount)

	// B 立即接管(无需拨租约时钟),完成终态
	claimed, err = dB.Claim(ctx, id, "instance-b", time.Minute)
	require.NoError(t, err)
	require.True(t, claimed, "滚动升级必须立即可接管,不得等租约过期")
	jobB, err := dB.FindByID(ctx, id)
	require.NoError(t, err)
	require.NoError(t, dB.Complete(ctx, id, "instance-b", jobB.LeaseVersion, 11, nil))

	// 旧属主任何收尾都必须失锁,终态不被覆写
	require.ErrorIs(t, dA.Complete(ctx, id, "instance-a", verA, 99, nil), repository.ErrLeaseLost)
	require.ErrorIs(t, dA.AssertLease(ctx, id, "instance-a", verA), repository.ErrLeaseLost)
	final, err := dA.FindByID(ctx, id)
	require.NoError(t, err)
	require.Equal(t, model.JobStatusSucceeded, final.Status)
	require.NotNil(t, final.RunID)
	require.Equal(t, uint(11), *final.RunID)
	t.Logf("rolling upgrade: A(ver=%d) released; B took over immediately (ver=%d) run=%d",
		verA, jobB.LeaseVersion, *final.RunID)
}
