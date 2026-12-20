package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLoginThrottle_MultiInstanceShared 多副本共享限流:实例 A 记的失败,
// 实例 B(同 DB、不同进程内状态)必须立刻看到 —— 这是进程内 map 的缺口:
// 攻击者按副本分摊尝试即可绕过。
func TestLoginThrottle_MultiInstanceShared(t *testing.T) {
	svcA, db := newAuthTestService(t)
	svcB := NewAuthService(db)
	ctx := context.Background()
	p := LoginThrottlePolicy{MaxFailures: 3, Window: 15 * time.Minute, IPPerMinute: 30}

	for i := 0; i < 3; i++ {
		require.NoError(t, svcA.LoginFailed(ctx, "alice", "10.0.0.1", p))
	}
	res, err := svcB.LoginAllowed(ctx, "alice", "10.0.0.1", p)
	require.NoError(t, err)
	assert.False(t, res.Allowed, "A 记的失败必须在 B 的判定里生效")
	assert.Greater(t, res.RetryAfter, time.Duration(0))

	// 其他用户不受影响(alice 已触发 user 维度退避——按用户名累计是
	// P2b 的新语义:IP 轮换拦不住;跨用户隔离不受影响)。
	res, err = svcB.LoginAllowed(ctx, "bob", "10.0.0.2", p)
	require.NoError(t, err)
	assert.True(t, res.Allowed, "其他用户不得被 alice 的退避波及")

	// A 上成功登录清零,B 立即恢复放行。
	require.NoError(t, svcA.LoginSucceeded(ctx, "alice", "10.0.0.1"))
	res, err = svcB.LoginAllowed(ctx, "alice", "10.0.0.1", p)
	require.NoError(t, err)
	assert.True(t, res.Allowed, "成功登录必须跨副本清零退避状态")
}

// TestLoginThrottle_IPMinuteWindowShared IP 分钟失败窗口跨副本共享。
func TestLoginThrottle_IPMinuteWindowShared(t *testing.T) {
	svcA, db := newAuthTestService(t)
	svcB := NewAuthService(db)
	ctx := context.Background()
	p := LoginThrottlePolicy{MaxFailures: 100, Window: 15 * time.Minute, IPPerMinute: 2}

	require.NoError(t, svcA.LoginFailed(ctx, "u1", "10.1.1.1", p))
	require.NoError(t, svcA.LoginFailed(ctx, "u2", "10.1.1.1", p))

	res, err := svcB.LoginAllowed(ctx, "u3", "10.1.1.1", p)
	require.NoError(t, err)
	assert.False(t, res.Allowed, "同一 IP 的失败预算跨副本累计,其他用户名也不放行")
	assert.LessOrEqual(t, res.RetryAfter, time.Minute)

	res, err = svcB.LoginAllowed(ctx, "u3", "10.1.1.2", p)
	require.NoError(t, err)
	assert.True(t, res.Allowed, "其他 IP 不受影响")
}

// TestLoginThrottle_WindowAndBackoff 窗口/退避随时间推进复位(注入时钟)。
func TestLoginThrottle_WindowAndBackoff(t *testing.T) {
	svc, _ := newAuthTestService(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	p := LoginThrottlePolicy{MaxFailures: 3, Window: 15 * time.Minute, IPPerMinute: 30}

	for i := 0; i < 3; i++ {
		require.NoError(t, svc.LoginFailed(ctx, "bob", "10.2.2.2", p))
	}
	res, err := svc.LoginAllowed(ctx, "bob", "10.2.2.2", p)
	require.NoError(t, err)
	require.False(t, res.Allowed)
	assert.Equal(t, time.Second, res.RetryAfter, "第 3 次失败 → 1s 退避")

	// 退避到期(失败计数仍在窗口内):放行。
	now = now.Add(2 * time.Second)
	res, err = svc.LoginAllowed(ctx, "bob", "10.2.2.2", p)
	require.NoError(t, err)
	assert.True(t, res.Allowed)

	// 再失败一次 → 第 4 次,退避翻倍到 2s。
	require.NoError(t, svc.LoginFailed(ctx, "bob", "10.2.2.2", p))
	res, err = svc.LoginAllowed(ctx, "bob", "10.2.2.2", p)
	require.NoError(t, err)
	assert.False(t, res.Allowed)
	assert.Equal(t, 2*time.Second, res.RetryAfter)

	// 越过失败窗口(15 分钟)→ 计数清零,放行。
	now = now.Add(16 * time.Minute)
	res, err = svc.LoginAllowed(ctx, "bob", "10.2.2.2", p)
	require.NoError(t, err)
	assert.True(t, res.Allowed, "失败窗口过期后计数必须清零")
}

// TestLoginThrottle_Cleanup 过期行清理(防随机 username/IP 撑大表)。
func TestLoginThrottle_Cleanup(t *testing.T) {
	svc, _ := newAuthTestService(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	p := LoginThrottlePolicy{MaxFailures: 5, Window: 15 * time.Minute, IPPerMinute: 30}

	require.NoError(t, svc.LoginFailed(ctx, "carol", "10.3.3.3", p))

	n, err := svc.CleanupLoginThrottles(ctx, 24*time.Hour)
	require.NoError(t, err)
	assert.Zero(t, n, "新行不得被清理")

	now = now.Add(25 * time.Hour)
	n, err = svc.CleanupLoginThrottles(ctx, 24*time.Hour)
	require.NoError(t, err)
	assert.EqualValues(t, 3, n, "IP 与 user_ip、user 三行都应清理")
}

// TestLoginThrottle_UserScopeSurvivesIPRotation P2b 回归(2026-12-20 安全深扫):
// user_ip 维度的键含 IP,而 IP 可被 X-Forwarded-For 伪造——攻击者每次尝试
// 换一个 XFF 即重置退避。仅用户名维度的退避不受 IP 轮换影响:同一用户名
// 在 N 个不同 IP 上各失败 MaxFailures 次后,第 N+1 个 IP 也必须被拒。
func TestLoginThrottle_UserScopeSurvivesIPRotation(t *testing.T) {
	svc, _ := newAuthTestService(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	p := LoginThrottlePolicy{MaxFailures: 3, Window: 15 * time.Minute, IPPerMinute: 30}

	// 同一用户名跨"不同来源 IP"轮换:每 IP 至多 2 次失败(都到不了
	// MaxFailures=3,旧 user_ip 防线对每个 IP 单独放行)。
	// user 维度累计:IP1 两次 ⇒ 累计 2(<3,仍放行);IP2 第一次 ⇒ 累计 3
	// ⇒ 退避生效。旧实现此刻仍放行(没有任何单 (user,ip) 对达标)——
	// 这正是轮换绕过。
	addr1, addr2 := fmt.Sprintf("9.9.9.%d", 1), fmt.Sprintf("9.9.9.%d", 2)
	require.NoError(t, svc.LoginFailed(ctx, "victim", addr1, p))
	res, err := svc.LoginAllowed(ctx, "victim", addr1, p)
	require.NoError(t, err)
	assert.True(t, res.Allowed, "累计 1 < 3 必须放行")
	require.NoError(t, svc.LoginFailed(ctx, "victim", addr1, p))
	res, err = svc.LoginAllowed(ctx, "victim", addr1, p)
	require.NoError(t, err)
	assert.True(t, res.Allowed, "累计 2 < 3 必须放行")

	require.NoError(t, svc.LoginFailed(ctx, "victim", addr2, p))
	res, err = svc.LoginAllowed(ctx, "victim", addr2, p)
	require.NoError(t, err)
	assert.False(t, res.Allowed, "累计 3 ⇒ user 维度必须拦住(旧实现放行)")
	assert.Greater(t, res.RetryAfter, time.Duration(0), "必须给出 Retry-After")

	// 成功登录清零 user 维度(恢复)。
	require.NoError(t, svc.LoginSucceeded(ctx, "victim", "9.9.9.4"))
	res, err = svc.LoginAllowed(ctx, "victim", "9.9.9.4", p)
	require.NoError(t, err)
	assert.True(t, res.Allowed, "成功登录必须解除 user 维度退避")
}
