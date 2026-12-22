package service

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/oekit/pkg/kv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/lock"
)

// ===== webhook min_interval 触发窗(分布式共享) =====
//
// 单机 = 进程内(kv.LocalStore);分布式(配 redis) = SET NX EX 跨副本共享。
// 修复背景:旧实现 lastTriggerTime sync.Map 是每副本独立的 ——
// N 副本部署下同一 repo:task 的 min_interval 窗口被复制 N 份,
// 实际触发频率 = 配置值的 N 倍(故障矩阵第 6 条的回归红线)。
//
// 三条契约:
//   C1 原子占窗:同 key 第二次 TryAcquire 必须失败;
//   C2 受理失败回滚:Release 后同 key 立即可重占;
//   C3 TTL 到期自动放行(窗口只持续 MinInterval)。

// TestTriggerWindow_Local_Contract C1/C2/C3(本地实现,时钟注入走确定性断言)。
func TestTriggerWindow_Local_Contract(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	w := &localTriggerWindow{store: kv.NewLocalStore(kv.WithMaxEntries(4096), kv.WithClock(func() time.Time { return now }))}
	ctx := context.Background()
	const key = "repo-a:task-1"

	// C1 占窗后同 key 必拦
	assert.True(t, w.TryAcquire(ctx, key, time.Minute))
	assert.False(t, w.TryAcquire(ctx, key, time.Minute), "窗口内第二次必须被拦")

	// C2 Release 后立即可重占
	w.Release(ctx, key)
	assert.True(t, w.TryAcquire(ctx, key, time.Minute), "Release 后必须能立即重占")

	// C3 TTL 到期放行(时钟前进 61s)
	now = now.Add(61 * time.Second)
	assert.True(t, w.TryAcquire(ctx, key, time.Minute), "TTL 过期后必须放行")

	// Close 幂等且停止后台清扫;关闭后操作按 ErrClosed 拒绝(占窗 fail-closed)。
	require.NoError(t, w.Close(ctx))
	require.NoError(t, w.Close(ctx), "Close must be idempotent")
	assert.False(t, w.TryAcquire(ctx, "repo-a:task-2", time.Minute))
}

// TestTriggerWindow_Local_LazyBound 超上限后旧 key 淘汰,写入不失败。
func TestTriggerWindow_Local_LazyBound(t *testing.T) {
	w := newLocalTriggerWindow()
	ctx := context.Background()
	for i := 0; i < 5000; i++ {
		assert.True(t, w.TryAcquire(ctx, fmtKey(i), time.Minute))
	}
	// 上限 4096:最老的 key 已被 LRU 淘汰 ⇒ 重占必成功
	assert.True(t, w.TryAcquire(ctx, fmtKey(0), time.Minute), "LRU 淘汰后旧 key 必须可重占")
}

// TestTriggerWindow_Redis_CrossReplica 分布式契约(故障矩阵第 6 条):
// 两个窗口实例(= 两个副本)共享 redis —— A 占窗 ⇒ B 必拦;A 回滚 ⇒ B 立即可占。
func TestTriggerWindow_Redis_CrossReplica(t *testing.T) {
	mr := miniredis.RunT(t)
	client, err := lock.NewRedisClient(mr.Addr(), "", 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close(context.Background()) })

	replicaA := &redisTriggerWindow{client: client}
	replicaB := &redisTriggerWindow{client: client}
	ctx := context.Background()
	const key = "repo-a:task-1"

	// 副本 A 占窗成功 ⇒ 副本 B 同 key 必拦(N 倍频率回归红线)
	assert.True(t, replicaA.TryAcquire(ctx, key, time.Minute))
	assert.False(t, replicaB.TryAcquire(ctx, key, time.Minute), "跨副本必须共享窗口")

	// 副本 A 受理失败回滚 ⇒ 副本 B 立即可占
	replicaA.Release(ctx, key)
	assert.True(t, replicaB.TryAcquire(ctx, key, time.Minute), "Release 必须跨副本生效")

	// C3:TTL 到期(miniredis 时钟快进)后 B 可再占
	mr.FastForward(61 * time.Second)
	assert.True(t, replicaA.TryAcquire(ctx, key, time.Minute), "TTL 过期后必须放行")
}

// TestTriggerWindow_Redis_OutageFailOpen redis 瞬断时 fail-open 放行并留痕日志
// (限流是尽力而为,不能因 redis 抖动把 webhook 事件丢掉)。
func TestTriggerWindow_Redis_OutageFailOpen(t *testing.T) {
	mr := miniredis.RunT(t)
	client, err := lock.NewRedisClient(mr.Addr(), "", 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close(context.Background()) })
	w := &redisTriggerWindow{client: client}
	ctx := context.Background()

	assert.True(t, w.TryAcquire(ctx, "k", time.Minute))
	mr.Close() // 注入:redis 不可用
	assert.True(t, w.TryAcquire(ctx, "k", time.Minute), "redis 故障必须 fail-open")
}

// fmtKey 生成第 i 个窗口 key。
func fmtKey(i int) string { return "repo:task-" + strconv.Itoa(i) }
