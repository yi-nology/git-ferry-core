//go:build integration

package service

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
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
}
