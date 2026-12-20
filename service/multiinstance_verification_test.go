package service

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/yi-nology/git-ferry-core/lock"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

// ===== 多实例故障注入矩阵(ROADMAP R3 验收,issue git-ferry-core#57) =====
//
// 五条注入逐项做成可重复的集成测试;sqlite/miniredis 承担 MySQL/Redis 的
// 替身角色(单测域),真实基础设施的补注脚本见
// docs/design/multi-instance-verification.md。矩阵:
//
//	| 注入                     | 期望                                   | 测试
//	|--------------------------|----------------------------------------|------*
//	| Worker SIGKILL           | lease 过期后自动接管并完成              | TestFaultMatrix_WorkerKill_LeaseTakeover
//	| Redis 抖动/不可用        | 发布类操作 fail-closed;队列不受影响    | TestFaultMatrix_RedisOutage_FailClosedQueueAlive
//	| MySQL 主从切换/瞬断      | 作业不丢、不重复执行;重试后收敛        | TestFaultMatrix_DBTransientOutage_NoLossNoDup
//	| 时钟偏移 ±30s            | lease 与 reaper 不误判                  | TestFaultMatrix_ClockSkew30s_LeaseAndReaper
//	| 网络分区 Worker↔MySQL    | 旧 Worker 停手,不产生双写              | TestFaultMatrix_NetworkPartition_OldWorkerStops
//	| webhook 限流窗(多副本)   | 窗口跨副本共享,N 副本仍 1 倍触发频率   | TestFaultMatrix_WebhookThrottle_CrossReplica

// newMatrixJobRepo 矩阵测试专用:内存库 + 队列表(单写者连接,时序确定)。
func newMatrixJobRepo(t *testing.T) (*repository.ExecutionJobRepository, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.ExecutionJob{}, &model.ExecutionTaskState{}))
	require.NoError(t, db.Exec(
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_execution_jobs_active_slot ON execution_jobs (active_key)").Error)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	return repository.NewExecutionJobRepository(db), db
}

// TestFaultMatrix_WorkerKill_LeaseTakeover 注入 1:Worker SIGKILL。
// 模拟:A 认领后进程被杀(不收尾、不续租)⇒ lease 过期 ⇒ reaper 放回
// pending(attempt+1)⇒ B 接管并完成。期望:作业不丢、最终 succeeded。
func TestFaultMatrix_WorkerKill_LeaseTakeover(t *testing.T) {
	d, _ := newMatrixJobRepo(t)
	ctx := context.Background()

	enq, err := d.Enqueue(ctx, "task-k", model.TriggerWebhook, nil)
	require.NoError(t, err)
	require.True(t, enq)

	// 实例 A 认领(SIGKILL 前的最后动作)
	claimed, err := d.Claim(ctx, mustJobID(t, d, "task-k"), "worker-A", 5*time.Minute)
	require.NoError(t, err)
	require.True(t, claimed)

	// —— SIGKILL:A 无任何收尾 ——
	// lease 过期(把租约拨到过去 = 时间前进过 TTL)
	require.NoError(t, d.DB().Model(&model.ExecutionJob{}).
		Where("task_key = ?", "task-k").
		Update("lease_until", time.Now().Add(-time.Second)).Error)

	// reaper 接管:放回 pending,attempt+1
	requeued, poisoned, _, _, err := d.RequeueExpired(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, int64(1), requeued)
	assert.Equal(t, int64(0), poisoned)

	// 实例 B 接管并完成
	claimed, err = d.Claim(ctx, mustJobID(t, d, "task-k"), "worker-B", 5*time.Minute)
	require.NoError(t, err)
	require.True(t, claimed, "lease 过期后 B 必须能接管")
	job, err := d.FindByID(ctx, mustJobID(t, d, "task-k"))
	require.NoError(t, err)
	assert.Equal(t, 1, job.Attempt, "接管次数 +1(毒丸预算记账)")
	require.NoError(t, d.Complete(ctx, job.ID, "worker-B", job.LeaseVersion, 42, nil))

	job, err = d.FindByID(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, model.JobStatusSucceeded, job.Status)
	assert.NotNil(t, job.FinishedAt)
}

// TestFaultMatrix_RedisOutage_FailClosedQueueAlive 注入 2:Redis 抖动/不可用。
// 期望:发布类(分布式互斥)fail-closed 拒绝;队列生命周期(纯 DB)不受影响。
func TestFaultMatrix_RedisOutage_FailClosedQueueAlive(t *testing.T) {
	mr := miniredis.RunT(t)
	addr := mr.Addr()

	g, err := newRedisGuard(addr, "", 0, 4, lock.RedisPoolOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = g.Close() })
	ctx := context.Background()

	// 基线:Redis 在,互斥正常
	release, err := g.Acquire(ctx, "task-r")
	require.NoError(t, err)
	release()

	// —— 注入:Redis 进程级不可用(模拟抖动到完全不可用)——
	mr.Close()

	_, err = g.Acquire(ctx, "task-r")
	require.Error(t, err, "Redis 不可用时分布式互斥必须失败(fail-closed,不得静默放行)")

	// 镜像发布锁同口径:TryLock 非竞争类错误 ⇒ fail-closed 配置下拒绝执行
	client, cerr := lock.NewRedisClient(addr, "", 0)
	require.NoError(t, cerr)
	locker := lock.NewLocker(client.Client())
	_, lerr := locker.TryLock(ctx, "mirror-channel-1", time.Minute)
	require.Error(t, lerr, "Redis 不可用时跨实例锁必须报错(调用方按 mirror_lock_fail_closed 拒绝)")

	// 队列不受影响:作业生命周期全程纯 DB
	d, _ := newMatrixJobRepo(t)
	enq, err := d.Enqueue(ctx, "task-q", model.TriggerCron, nil)
	require.NoError(t, err)
	require.True(t, enq)
	claimed, err := d.Claim(ctx, mustJobID(t, d, "task-q"), "worker-A", time.Minute)
	require.NoError(t, err)
	require.True(t, claimed)
	job, err := d.FindByID(ctx, mustJobID(t, d, "task-q"))
	require.NoError(t, err)
	require.NoError(t, d.Complete(ctx, job.ID, "worker-A", job.LeaseVersion, 7, nil))
	job, err = d.FindByID(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, model.JobStatusSucceeded, job.Status, "队列生命周期不依赖 Redis")
}

// TestFaultMatrix_DBTransientOutage_NoLossNoDup 注入 3:MySQL 主从切换/瞬断。
// 模拟:A 执行中 DB 瞬断(收尾写不进去)⇒ lease 过期 ⇒ reaper 接管 ⇒
// B 重跑完成;A 的连接恢复后重放收尾 ⇒ ErrLeaseLost(纪元 fencing)。
// 期望:作业不丢(最终 succeeded)、不重复执行(run 只落一次)、重试后收敛。
func TestFaultMatrix_DBTransientOutage_NoLossNoDup(t *testing.T) {
	d, _ := newMatrixJobRepo(t)
	ctx := context.Background()

	require.True(t, mustEnqueue(t, d, "task-db", model.TriggerManual))
	idA := mustJobID(t, d, "task-db")
	claimed, err := d.Claim(ctx, idA, "worker-A", 5*time.Minute)
	require.NoError(t, err)
	require.True(t, claimed)
	jobA, err := d.FindByID(ctx, idA)
	require.NoError(t, err)
	versionA := jobA.LeaseVersion

	// —— DB 瞬断:A 的收尾丢失(作业停在 claimed,无终态)——
	// 瞬断恢复后 lease 已过期:reaper 单语句条件更新接管(attempt+1,纪元+1)
	require.NoError(t, d.DB().Model(&model.ExecutionJob{}).
		Where("task_key = ?", "task-db").
		Update("lease_until", time.Now().Add(-time.Second)).Error)
	requeued, poisoned, _, _, err := d.RequeueExpired(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, int64(1), requeued)
	assert.Equal(t, int64(0), poisoned)

	// A 连接恢复,重放收尾:旧纪元必须被拒(不产生双写/双终态)
	err = d.Complete(ctx, idA, "worker-A", versionA, 100, nil)
	require.ErrorIs(t, err, repository.ErrLeaseLost, "旧属主重放收尾必须被纪元 fencing 拒绝")

	// B 接管重跑,收敛到 succeeded,run 恰一条
	idB := mustJobID(t, d, "task-db")
	require.Equal(t, idA, idB, "接管的是同一作业(活动槽唯一)")
	claimed, err = d.Claim(ctx, idB, "worker-B", 5*time.Minute)
	require.NoError(t, err)
	require.True(t, claimed)
	jobB, err := d.FindByID(ctx, idB)
	require.NoError(t, err)
	require.NoError(t, d.Complete(ctx, jobB.ID, "worker-B", jobB.LeaseVersion, 42, nil))

	job, err := d.FindByID(ctx, jobB.ID)
	require.NoError(t, err)
	assert.Equal(t, model.JobStatusSucceeded, job.Status)
	assert.Equal(t, uint(42), *job.RunID, "run 只落一次(B 的),A 的重放未落库")
	assert.Equal(t, 1, job.Attempt)
}

// TestFaultMatrix_ClockSkew30s_LeaseAndReaper 注入 4:时钟偏移 ±30s。
// 期望:lease 与 reaper 不误判 —— 慢钟 reaper 不提前接管;快钟 reaper
// 最多提前 30s 接管,但纪元 fencing 保证旧属主停手(无双写);快/慢钟
// worker 的续租在租约有效期内都不误报失锁。
func TestFaultMatrix_ClockSkew30s_LeaseAndReaper(t *testing.T) {
	d, _ := newMatrixJobRepo(t)
	ctx := context.Background()
	ttl := 5 * time.Minute
	skew := 30 * time.Second

	// 场景 A:reaper 时钟慢 30s —— 真实过期前 1s 扫描,不得接管(不误判)
	require.True(t, mustEnqueue(t, d, "task-sk1", model.TriggerCron))
	id := mustJobID(t, d, "task-sk1")
	require.True(t, mustClaim(t, d, id, "worker-A", ttl))
	realExpire := time.Now().Add(ttl)                    // 租约到期(真实时间轴)
	earlyScan := realExpire.Add(-time.Second).Add(-skew) // 慢钟眼中的「now」
	requeued, _, _, _, err := d.RequeueExpired(ctx, earlyScan)
	require.NoError(t, err)
	assert.Equal(t, int64(0), requeued, "慢钟 reaper 在租约仍有效时不得接管")

	// 场景 B:worker 时钟偏 ±30s —— 租约有效期(DB 事实)内的续租都
	// 不误报失锁:续租判据只看库里的 lease_until 与 DB 时钟,worker 本地
	// 钟快/慢只影响它「何时发起续租」,不改变判据本身。
	require.NoError(t, d.RenewLease(ctx, id, "worker-A", 1, ttl), "有效期内的续租不得误报失锁")

	// 场景 C:worker 时钟慢 30s —— reaper(真实钟)接管后,慢钟 worker
	// 自认「租约还有 29s」来续租:纪元 fencing 拒绝,fencing 兜住时钟偏移。
	realExpired := realExpire.Add(time.Second)
	requeued, _, _, _, err = d.RequeueExpired(ctx, realExpired)
	require.NoError(t, err)
	assert.Equal(t, int64(1), requeued, "真实过期后 reaper 必须接管(不漏判)")
	err = d.RenewLease(ctx, id, "worker-A", 1, ttl)
	require.ErrorIs(t, err, repository.ErrLeaseLost, "接管后旧属主(钟慢 30s)续租必须失锁停手")

	// 场景 D:reaper 时钟快 30s —— 它的眼中「now」已过过期点,而真实
	// 时间还差 30s:最坏提前 skew 接管,但旧属主被纪元排除,不产生双执行。
	require.True(t, mustEnqueue(t, d, "task-sk2", model.TriggerCron))
	id2 := mustJobID(t, d, "task-sk2")
	require.True(t, mustClaim(t, d, id2, "worker-A", ttl))
	lease2, err := d.FindByID(ctx, id2)
	require.NoError(t, err)
	fastBelief := lease2.LeaseUntil.Add(time.Second) // 快钟眼中的「过期后 1s」
	assert.True(t, time.Now().Before(*lease2.LeaseUntil),
		"注入点在真实过期之前:提前接管只发生在快钟的信念里")
	requeued, _, _, _, err = d.RequeueExpired(ctx, fastBelief)
	require.NoError(t, err)
	assert.Equal(t, int64(1), requeued, "快钟 reaper 按它的信念接管(最多提前 30s)")
	versionA := lease2.LeaseVersion
	err = d.Complete(ctx, id2, "worker-A", versionA, 9, nil)
	require.ErrorIs(t, err, repository.ErrLeaseLost, "提前接管后旧属主收尾被纪元拒绝 ⇒ 不双写")
}

// TestFaultMatrix_NetworkPartition_OldWorkerStops 注入 5:网络分区 Worker↔MySQL。
// 模拟:A 执行中对 DB 不可达(它看不到 reaper 已接管);分区恢复后 A 的
// 任何写路径(续租/收尾)都被纪元拒绝。期望:旧 Worker 停手,不产生双写。
func TestFaultMatrix_NetworkPartition_OldWorkerStops(t *testing.T) {
	d, _ := newMatrixJobRepo(t)
	ctx := context.Background()

	require.True(t, mustEnqueue(t, d, "task-p", model.TriggerWebhook))
	id := mustJobID(t, d, "task-p")
	require.True(t, mustClaim(t, d, id, "worker-A", time.Minute))
	jobA, err := d.FindByID(ctx, id)
	require.NoError(t, err)

	// —— 分区期间:lease 过期,reaper(经 B 的 DB 连接)接管 ——
	require.NoError(t, d.DB().Model(&model.ExecutionJob{}).
		Where("task_key = ?", "task-p").
		Update("lease_until", time.Now().Add(-time.Second)).Error)
	requeued, poisoned, _, _, err := d.RequeueExpired(ctx, time.Now())
	require.NoError(t, err)
	assert.Equal(t, int64(1), requeued)
	assert.Equal(t, int64(0), poisoned)

	// 分区恢复:A 恢复 DB 可达 —— 三条写路径全部被纪元拒绝,停手
	require.ErrorIs(t, d.RenewLease(ctx, id, "worker-A", jobA.LeaseVersion, time.Minute),
		repository.ErrLeaseLost, "旧属主续租必须失锁")
	require.ErrorIs(t, d.Complete(ctx, id, "worker-A", jobA.LeaseVersion, 88, nil),
		repository.ErrLeaseLost, "旧属主收尾必须失锁(run 88 不落库)")
	require.ErrorIs(t, d.Reschedule(ctx, id, "worker-A", jobA.LeaseVersion, time.Minute),
		repository.ErrLeaseLost, "旧属主退避重排必须失锁")

	// B 接管完成:终态唯一,无双写
	require.True(t, mustClaim(t, d, id, "worker-B", time.Minute))
	jobB, err := d.FindByID(ctx, id)
	require.NoError(t, err)
	require.NoError(t, d.Complete(ctx, jobB.ID, "worker-B", jobB.LeaseVersion, 42, nil))
	job, err := d.FindByID(ctx, jobB.ID)
	require.NoError(t, err)
	assert.Equal(t, model.JobStatusSucceeded, job.Status)
	assert.Equal(t, uint(42), *job.RunID, "终态 run 只能是 B 的(无双写)")
}

// ---- 矩阵测试小工具 ----

func mustEnqueue(t *testing.T, d *repository.ExecutionJobRepository, taskKey string, trigger string) bool {
	t.Helper()
	enq, err := d.Enqueue(context.Background(), taskKey, trigger, nil)
	require.NoError(t, err)
	return enq
}

func mustClaim(t *testing.T, d *repository.ExecutionJobRepository, id uint, owner string, ttl time.Duration) bool {
	t.Helper()
	claimed, err := d.Claim(context.Background(), id, owner, ttl)
	require.NoError(t, err)
	return claimed
}

func mustJobID(t *testing.T, d *repository.ExecutionJobRepository, taskKey string) uint {
	t.Helper()
	var job model.ExecutionJob
	require.NoError(t, d.DB().Where("task_key = ?", taskKey).Order("id DESC").First(&job).Error)
	return job.ID
}

// TestFaultMatrix_WebhookThrottle_CrossReplica 注入 6:webhook min_interval
// 限流窗在多副本下的共享性。旧行为:每副本独立 sync.Map 窗口 ⇒ N 副本
// N 倍触发频率。期望:两副本(各自独立 redis 客户端,共享同一 redis)下
// A 占窗 ⇒ B 必拦;A 受理失败回滚 ⇒ B 立即可重试;TTL 到期窗口自动放行。
func TestFaultMatrix_WebhookThrottle_CrossReplica(t *testing.T) {
	mr := miniredis.RunT(t)
	// 两副本 = 两个独立客户端(真实部署里每副本各有连接池)
	clientA, err := lock.NewRedisClient(mr.Addr(), "", 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = clientA.Close(context.Background()) })
	clientB, err := lock.NewRedisClient(mr.Addr(), "", 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = clientB.Close(context.Background()) })

	replicaA := &redisTriggerWindow{client: clientA}
	replicaB := &redisTriggerWindow{client: clientB}
	ctx := context.Background()
	const key = "repo-a:task-1"

	// 副本 A 占窗成功 ⇒ 副本 B 同 key 必拦(旧行为:B 会放行,触发频率 ×2)
	require.True(t, replicaA.TryAcquire(ctx, key, time.Minute))
	require.False(t, replicaB.TryAcquire(ctx, key, time.Minute), "跨副本必须共享窗口")

	// 副本 A 受理失败回滚 ⇒ 副本 B 立即可占(重试语义跨副本保留)
	replicaA.Release(ctx, key)
	require.True(t, replicaB.TryAcquire(ctx, key, time.Minute), "Release 必须跨副本生效")

	// TTL 到期(miniredis 时钟快进)后窗口放行
	mr.FastForward(61 * time.Second)
	require.True(t, replicaA.TryAcquire(ctx, key, time.Minute), "TTL 过期后必须放行")
}
