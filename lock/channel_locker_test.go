package lock

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestNewChannelLocker_RenewalUnlimited 通道锁必须能跨过缺省 10×TTL 续期上限。
//
// 回归背景(P1):mirror/history 通道锁走 `lock.NewLocker` 缺省构造,续期上限
// 10×TTL(TTL 30min ⇒ 5h)。超长操作(超大仓镜像/多 tag 批量移植)中途上限
// 一到,watchdog 静默停续,锁过期,另一实例 TryLock 成功 → 同通道并发执行
// ——哈希链分叉/互相覆盖远端/产物互踩。本测试用 TTL=300ms(上限 3s)等比
// 缩小,验证 3s 之后锁仍被持有(他人 TryLock 冲突)—— 若有代码把
// WithMaxAutoRenew(-1) 删掉,这里立刻变红。
func TestNewChannelLocker_RenewalUnlimited(t *testing.T) {
	if testing.Short() {
		t.Skip("real-time renewal window; skip in -short")
	}
	mr := miniredis.RunT(t)
	rc, err := NewRedisClient(mr.Addr(), "", 0)
	require.NoError(t, err)
	defer func() { _ = rc.Close(context.Background()) }()
	ctx := context.Background()

	locker := NewChannelLocker(rc.Client())
	key := fmt.Sprintf("chan-cap-%d", time.Now().UnixNano())
	const ttl = 300 * time.Millisecond // 缺省上限 = 10×TTL = 3s
	owner, err := locker.TryLock(ctx, key, ttl)
	require.NoError(t, err)
	require.NotEmpty(t, owner)

	// 越过缺省上限(3s)后再检查:健康续期应把 TTL 一直续到 Unlock。
	time.Sleep(3600 * time.Millisecond)

	other := NewLocker(rc.Client())
	_, err = other.TryLock(ctx, key, ttl)
	assert.Error(t, err, "越过缺省续期上限后锁仍应被持有(续期未断) —— "+
		"若本测试变红,说明 WithMaxAutoRenew(-1) 被去掉,长操作会在 5h 处静默失锁")

	require.NoError(t, locker.Unlock(ctx, key, owner))
}
