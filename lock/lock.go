// Package lock 提供同步任务的并发控制原语:
//   - 跨实例互斥锁:oekit redisx/distlock(SetNX + Lua 原子解锁 + 自动续期),
//     本包只负责固定 key 前缀与客户端构造;
//   - Semaphore:基于 redis ZSET 的分布式信号量,限制全局并发上限,
//     实现复用 oekit redisx/distlock.Semaphore。
//
// 依赖口径:redisx ≥ v0.16.7 —— Unlock/Release 内部自解耦取消 ctx
// (WithoutCancel + 3s 有界),调用方直接透传请求 ctx 即可,
// 勿再外包 WithoutCancel/超时(旧 workaround 已随升级删除)。
package lock

import (
	"context"
	"time"

	"github.com/oekit/redisx"
	"github.com/oekit/redisx/distlock"
	"github.com/oekit/tracing/redisotel"
	"github.com/redis/go-redis/v9"
)

const (
	// LockKeyPrefix 是跨实例互斥锁的 key 前缀。distlock 以 "<prefix>:<key>" 落 key,
	// 与迁移前自写实现的 "git-sync:lock:<key>" 布局一致:滚动升级期间新老实例
	// 看到的是同一把锁,不会出现两边各持一把而同时执行的窗口。
	LockKeyPrefix = "git-sync:lock"

	// SemaphoreKeyPrefix 是全局并发信号量的 key 前缀。与迁移前自写实现的
	// "git-sync:semaphore:<key>" 布局保持一致:滚动升级期间新老实例看到的是
	// 同一把信号量,不会两把各算各的配额而使实际上限翻倍。
	SemaphoreKeyPrefix = "git-sync:semaphore:"
)

// RedisPoolOptions 连接池可选配置,零值使用 go-redis 默认。
type RedisPoolOptions struct {
	PoolSize        int // 连接池大小,默认 10*GOMAXPROCS
	MinIdleConns    int // 最小空闲连接数,默认 0(冷启动无预热)
	DialTimeoutSec  int // 建连超时秒数,默认使用 OS TCP 超时
	ReadTimeoutSec  int // 读超时秒数
	WriteTimeoutSec int // 写超时秒数
}

// Option functional option for NewRedisClient.
type Option func(*redis.UniversalOptions)

// WithPoolOptions 设置连接池参数。
func WithPoolOptions(pool RedisPoolOptions) Option {
	return func(o *redis.UniversalOptions) {
		if pool.PoolSize > 0 {
			o.PoolSize = pool.PoolSize
		}
		if pool.MinIdleConns > 0 {
			o.MinIdleConns = pool.MinIdleConns
		}
		if pool.DialTimeoutSec > 0 {
			o.DialTimeout = time.Duration(pool.DialTimeoutSec) * time.Second
		}
		if pool.ReadTimeoutSec > 0 {
			o.ReadTimeout = time.Duration(pool.ReadTimeoutSec) * time.Second
		}
		if pool.WriteTimeoutSec > 0 {
			o.WriteTimeout = time.Duration(pool.WriteTimeoutSec) * time.Second
		}
	}
}

// RedisKeyPrefix 是 redisx 客户端的 key 前缀(作用于经 *redisx.Client
// 封装方法的直连命令)。distlock/Semaphore 走 Client() 原生句柄 + 各自的
// 前缀(LockKeyPrefix / SemaphoreKeyPrefix),滚动升级期间 key 布局不变。
const RedisKeyPrefix = "gitferry"

// NewRedisClient 用 oekit/redisx 构造客户端(统一 key 前缀、Close、健康检查),
// 供 NewLocker / NewSemaphore 共用。
func NewRedisClient(addr, password string, db int, opts ...Option) (*redisx.Client, error) {
	o := &redis.UniversalOptions{
		Addrs:    []string{addr},
		Password: password,
		DB:       db,
	}
	for _, opt := range opts {
		opt(o)
	}
	client, err := redisx.NewClient(o, redisx.WithPrefix(RedisKeyPrefix))
	if err != nil {
		return nil, err
	}
	// Redis Span:显式装饰器(未 tracing.Init 时 noop)。
	if err := redisotel.InstrumentTracing(client.Client()); err != nil {
		_ = client.Close(context.Background())
		return nil, err
	}
	return client, nil
}

// NewLocker 构造跨实例互斥锁,key 前缀固定为 LockKeyPrefix;续期等策略由调用方按场景追加。
//
// **默认开启自动续期**:锁的持有时长由业务决定(一次克隆+推送可能几十分钟),
// 而 TTL 是固定的 —— 不续期的话,操作进行到一半锁就过期了,
// 另一个实例能进同一通道,两边的哈希链会分叉。
// 调用方仍可追加 WithAutoRenew 之外的选项覆盖。
func NewLocker(client redis.UniversalClient, opts ...distlock.RedisLockerOption) *distlock.RedisLocker {
	all := append([]distlock.RedisLockerOption{
		distlock.WithPrefix(LockKeyPrefix),
		distlock.WithAutoRenew(),
	}, opts...)
	return distlock.NewRedisLocker(client, all...)
}

// NewChannelLocker 构造**通道锁**(mirror / history 同步通道跨实例互斥):
// 在 NewLocker 基础上取消默认 10×TTL 的续期上限(WithMaxAutoRenew(-1))。
//
// 为什么要取消:通道锁 TTL 30 分钟只是**崩溃兜底**(实例失联后锁自动释放,
// 供接管实例进入);健康长操作(超大仓镜像、多 tag 批量移植)必须一直续期到
// Unlock。默认上限 10×TTL=5 小时一到,watchdog 静默停续,锁过期,另一实例
// TryLock 成功 → 同通道并发执行:历史通道哈希链分叉(两个 finishRun 拿同一
// prev)、互相覆盖远端、产物路径互踩 —— 正是 service/concurrency.go 任务锁
// 早已显式修过的同一类风险。
//
// 锁的异常终止由两层兜底:实例崩溃后 TTL 到期自动释放;健康实例丢锁时
// watchdog 经 WithOnLockLost 回调告警(上游 #257)。
func NewChannelLocker(client redis.UniversalClient) *distlock.RedisLocker {
	return NewLocker(client, distlock.WithMaxAutoRenew(-1))
}

// Semaphore 是全局并发上限的分布式信号量,实现复用 oekit redisx/distlock.Semaphore
// (ZSET 槽位模型 + 原子 Lua 脚本)。
//
// 本包只做两件事:固定 key 前缀、对外暴露 key 供测试与运维观测;
// 槽位的获取/续期/释放/清理语义全部跟随上游,不再自维护 Lua 脚本。
//
// 与迁移前自写实现的差异(均为上游更严的方向):
//   - Acquire 对同一 identifier 幂等刷新(重复 Acquire 不占第二个槽);
//   - Renew 只续期**未过期**的槽,已过期槽不得借 Renew 复活——
//     它的配额可能已被其他 Acquire 接管,复活即超限;
//   - Release 幂等(未持有不报错),Cleanup 返回被清理的槽数。
type Semaphore struct {
	*distlock.Semaphore
	key string
}

// NewSemaphore 构造分布式信号量,Redis key 为 "<SemaphoreKeyPrefix><key>"。
// slotTTL 为单个槽的存活时长:进程崩溃后槽在 slotTTL 后自动释放。
// 槽位续期可显式 Renew,或开 distlock.WithSemaphoreAutoRenew 交 watchdog
// 自动续期(opts 透传,含 RenewInterval/MaxAutoRenew/OnLockLost 家族)。
func NewSemaphore(client redis.UniversalClient, key string, max int, slotTTL time.Duration, opts ...distlock.SemaphoreOption) *Semaphore {
	fullKey := SemaphoreKeyPrefix + key
	return &Semaphore{
		Semaphore: distlock.NewSemaphore(client, fullKey, max, slotTTL, opts...),
		key:       fullKey,
	}
}
