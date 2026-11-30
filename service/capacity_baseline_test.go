package service

import (
	"context"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

// ===== 容量基准(ROADMAP R4.4 验收,issue git-ferry-core#57) =====
//
// 三档(100 / 1,000 / 10,000 任务)实测:吞吐、队列延迟、续租开销、DB 增长。
// 门控:GITFERRY_CAPACITY_BASELINE=1 才跑(CI 日常不付这笔开销);
// 一键复现:scripts/capacity_baseline.sh,输出文本直接贴进
// docs/design/capacity-baseline.md(基线单独成文)。
//
// 口径声明:存储替身是 sqlite(glebarez,单写者)。SQLite 是「吞吐下界」
// ——MySQL 多写者并发吞吐只会更高;单实例语义(派发器/续租/reaper 的
// 语句条数与索引路径)与生产一致,故相对关系(派发开销占比、延迟分布
// 形态)可外推,绝对值以 MySQL 实测为准(文档记录环境)。

func capacityEnabled() bool {
	return os.Getenv("GITFERRY_CAPACITY_BASELINE") == "1"
}

func newCapacityRepo(t *testing.T) (*repository.ExecutionJobRepository, *gorm.DB, int64) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.ExecutionJob{}, &model.ExecutionTaskState{}))
	require.NoError(t, db.Exec(
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_execution_jobs_active_slot ON execution_jobs (active_key)").Error)
	require.NoError(t, db.Exec(
		"CREATE INDEX IF NOT EXISTS idx_execution_jobs_status_lease ON execution_jobs (status, lease_until)").Error)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	var pageCount, pageSize int64
	require.NoError(t, db.Raw("PRAGMA page_count").Scan(&pageCount).Error)
	require.NoError(t, db.Raw("PRAGMA page_size").Scan(&pageSize).Error)
	return repository.NewExecutionJobRepository(db), db, pageCount * pageSize
}

func dbSizeBytes(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var pageCount int64
	require.NoError(t, db.Raw("PRAGMA page_count").Scan(&pageCount).Error)
	var pageSize int64
	require.NoError(t, db.Raw("PRAGMA page_size").Scan(&pageSize).Error)
	return pageCount * pageSize
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

// TestCapacityBaseline 三档容量基准。
func TestCapacityBaseline(t *testing.T) {
	if !capacityEnabled() {
		t.Skip("跳过容量基准(设 GITFERRY_CAPACITY_BASELINE=1 开启)")
	}
	ctx := context.Background()
	runTag := time.Now().Format("0102-150405")

	fmt.Printf("\n===== 容量基准(go test,sqlite 单写者替身,run %s)=====\n", runTag)
	fmt.Printf("%-8s | %-14s | %-14s | %-12s | %-12s | %-14s | %-12s\n",
		"档位", "入队吞吐/s", "派发吞吐/s", "claim p50", "claim p99", "续租均值", "DB 增长")

	for _, n := range []int{100, 1000, 10000} {
		d, db, sizeBefore := newCapacityRepo(t)

		// ---- 入队 ----
		enqStart := time.Now()
		for i := 0; i < n; i++ {
			key := fmt.Sprintf("cap-%s-%06d", runTag, i)
			enq, err := d.Enqueue(ctx, key, model.TriggerCron, nil)
			require.NoError(t, err)
			require.True(t, enq)
		}
		enqDur := time.Since(enqStart)

		// ---- 派发(认领+完成全流程)+ 队列延迟采集 ----
		var latencies []time.Duration
		dispatchStart := time.Now()
		remaining := n
		for remaining > 0 {
			ids, err := d.ListPendingIDs(ctx, 8)
			require.NoError(t, err)
			if len(ids) == 0 {
				t.Fatal("队列意外空转:作业丢失")
			}
			for _, id := range ids {
				claimedAt := time.Now()
				ok, err := d.Claim(ctx, id, "worker-cap", time.Minute)
				require.NoError(t, err)
				require.True(t, ok)
				job, err := d.FindByID(ctx, id)
				require.NoError(t, err)
				require.NoError(t, d.Complete(ctx, id, "worker-cap", job.LeaseVersion, 0, nil))
				latencies = append(latencies, claimedAt.Sub(job.QueuedAt))
				remaining--
			}
		}
		dispatchDur := time.Since(dispatchStart)
		sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })

		// ---- 续租开销(单条作业持续续租 200 次;续租不换纪元,固定用认领后的纪元)----
		renewKey := fmt.Sprintf("cap-renew-%s", runTag)
		require.True(t, mustEnqueue(t, d, renewKey, model.TriggerManual))
		renewID := mustJobID(t, d, renewKey)
		require.True(t, mustClaim(t, d, renewID, "worker-cap", time.Minute))
		renewJob, err := d.FindByID(ctx, renewID)
		require.NoError(t, err)
		renewStart := time.Now()
		const renewN = 200
		for i := 0; i < renewN; i++ {
			require.NoError(t, d.RenewLease(ctx, renewID, "worker-cap", renewJob.LeaseVersion, time.Minute))
		}
		renewAvg := time.Since(renewStart) / renewN

		sizeAfter := dbSizeBytes(t, db)
		fmt.Printf("%-8d | %-14.0f | %-14.0f | %-12s | %-12s | %-14s | %-12s\n",
			n,
			float64(n)/enqDur.Seconds(),
			float64(n)/dispatchDur.Seconds(),
			percentile(latencies, 0.50).Round(time.Microsecond),
			percentile(latencies, 0.99).Round(time.Microsecond),
			renewAvg.Round(time.Microsecond),
			fmt.Sprintf("%.1f KiB", float64(sizeAfter-sizeBefore)/1024),
		)
	}
	fmt.Println("口径:claim p50/p99 = enqueue→claim 时延(sqlite 单写者下限值);续租均值 = RenewLease 单次;DB 增长 = 页数×页大小差值。")
}
