package service

import (
	"context"
	"sync"
	"time"

	"github.com/oekit/logx"
	"github.com/oekit/pkg/kv"
	"github.com/oekit/redisx"
)

// TriggerWindow webhook min_interval 触发窗。
//
// 单机 = 进程内实现(kv.LocalStore:TTL + LRU 上界 + 后台清扫);
// 分布式(配 redis) = SET NX EX 跨副本共享 —— 旧实现 lastTriggerTime
// sync.Map 是每副本独立的,N 副本部署下同一 repo:task 的窗口被复制
// N 份,实际触发频率 = 配置值的 N 倍;共享后语义回到「全局 MinInterval」。
//
// 两条契约(与旧实现行为对齐):
//   - TryAcquire 原子占窗:true = 可以触发;false = 窗口内跳过。
//     旧实现「先查再记」的两步在并发下有竞态(两个 webhook 同时过窗),
//     这里收敛为原子操作,顺手修掉。
//   - 触发受理失败必须调 Release 回滚窗口:旧实现只在受理成功才记时间戳,
//     同窗口内的下一次 webhook 仍可立即重试 —— 该语义由 Release 承担。
type TriggerWindow interface {
	TryAcquire(ctx context.Context, key string, window time.Duration) bool
	Release(ctx context.Context, key string)
}

// triggerWindowMaxEntries 本地窗口的 LRU 上界。窗口 key 形态是
// repoKey:taskKey,上界按任务量级给余量;超限 LRU 淘汰最久未动的 key
// (等价于旧实现「超过 1h 清理」的效果,但不再需要周期 janitor)。
const triggerWindowMaxEntries = 4096

// newLocalTriggerWindow 进程内触发窗(kv.LocalStore 承担 TTL/清扫/上界)。
func newLocalTriggerWindow() *localTriggerWindow {
	return &localTriggerWindow{store: kv.NewLocalStore(kv.WithMaxEntries(triggerWindowMaxEntries))}
}

// localTriggerWindow 进程内实现:互斥锁把「查+占」合成原子操作
// (LocalStore 单操作并发安全,但两步组合需要外层锁)。
type localTriggerWindow struct {
	mu    sync.Mutex
	store *kv.LocalStore
}

func (w *localTriggerWindow) TryAcquire(ctx context.Context, key string, window time.Duration) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, found, err := w.store.GetString(ctx, key); err == nil && found {
		return false
	}
	// GetString 出错视为未占用(与 redis 实现的 fail-open 同口径),继续占窗。
	return w.store.SetString(ctx, key, "1", window) == nil
}

func (w *localTriggerWindow) Release(ctx context.Context, key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _ = w.store.Del(ctx, key)
}

// Close 停止 LocalStore 后台清扫 goroutine 并释放条目(oekit/pkg v0.87
// LocalStore.Close 契约:幂等、返回后不再有后台访问)。随 Service 生命周期关闭。
func (w *localTriggerWindow) Close(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.store.Close(ctx)
}

// redisTriggerWindow 分布式实现:SET NX EX 原子占窗;Del 回滚。
// redis 故障时 fail-open(放行 + 告警日志)—— 限流是尽力而为的节流,
// 不能因 redis 抖动把 webhook 事件丢掉;这与 guard 的 fail-closed 不同
// (guard 管的是「同一任务不得并发执行」的正确性,这里管的只是频率)。
type redisTriggerWindow struct {
	client *redisx.Client
}

func (w *redisTriggerWindow) TryAcquire(ctx context.Context, key string, window time.Duration) bool {
	ok, err := w.client.SetNX(ctx, key, "1", window).Result()
	if err != nil {
		logx.Error("trigger window acquire failed, fail-open", "key", key, "error", err)
		return true
	}
	return ok
}

func (w *redisTriggerWindow) Release(ctx context.Context, key string) {
	if err := w.client.Del(ctx, key).Err(); err != nil {
		logx.Warn("trigger window release failed", "key", key, "error", err)
	}
}
