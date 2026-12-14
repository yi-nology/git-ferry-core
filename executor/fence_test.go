package executor

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gitbackend "github.com/yi-nology/go-git-platform/gitbackend"
)

// fencePushBackend 只覆写 Push/PushTag;其余接口方法不会被本组用例触达。
type fencePushBackend struct {
	gitbackend.GitBackend
	pushCalls int32
	pushErr   error
	tagCalls  int32
	tagErr    error
	// atomicCapable 模拟 native(支持 --atomic)/ gogit(不支持)。
	atomicCapable bool
	// atomicUnsupportedOnce 模拟「远端不认识 --atomic」:首次携带 Atomic
	// 的 Push 返回 ErrAtomicPushUnsupported,其余正常。
	atomicUnsupportedOnce bool
	// pushAtoms 记录每次 Push 的 Atomic 取值(降级断言用)。
	pushAtoms []bool
	// lastPushOpts 记录最后一次 Push 的选项(原子语义断言用)。
	lastPushOpts gitbackend.PushOptions
}

func (b *fencePushBackend) SupportsAtomicPush() bool { return b.atomicCapable }

func (b *fencePushBackend) Push(_ context.Context, opts gitbackend.PushOptions) (*gitbackend.PushResult, error) {
	atomic.AddInt32(&b.pushCalls, 1)
	b.pushAtoms = append(b.pushAtoms, opts.Atomic)
	b.lastPushOpts = opts
	if b.atomicUnsupportedOnce && opts.Atomic && len(b.pushAtoms) == 1 {
		return nil, gitbackend.ErrAtomicPushUnsupported
	}
	return &gitbackend.PushResult{}, b.pushErr
}

func (b *fencePushBackend) PushTag(context.Context, string, string, string, gitbackend.AuthConfig) error {
	atomic.AddInt32(&b.tagCalls, 1)
	return b.tagErr
}

// TestPushRefs_PreFenceBlocksRemoteWrite 写前失锁:不触碰远端。
func TestPushRefs_PreFenceBlocksRemoteWrite(t *testing.T) {
	b := &fencePushBackend{}
	e := &Executor{backend: b}
	ctx := WithFence(context.Background(), func(context.Context) error {
		return errors.New("lease lost")
	})

	_, err := e.pushRefs(ctx, gitbackend.PushOptions{})
	require.ErrorIs(t, err, ErrPushLeaseLost)
	assert.Zero(t, atomic.LoadInt32(&b.pushCalls), "写前失锁不得触碰远端")
}

// TestPushRefs_PostFenceFailsEvenIfPushSucceeded 写后失锁:即使 push
// 返回成功也必须让执行失败(远端可能已被旧属主写入,结果不具权威性)。
func TestPushRefs_PostFenceFailsEvenIfPushSucceeded(t *testing.T) {
	b := &fencePushBackend{}
	e := &Executor{backend: b}
	var checks int32
	ctx := WithFence(context.Background(), func(context.Context) error {
		if atomic.AddInt32(&checks, 1) >= 2 {
			return errors.New("lease lost")
		}
		return nil
	})

	_, err := e.pushRefs(ctx, gitbackend.PushOptions{})
	require.ErrorIs(t, err, ErrPushLeaseLost)
	assert.Equal(t, int32(1), atomic.LoadInt32(&b.pushCalls), "push 已发生,但结果必须判失败")
}

// TestPushRefs_NoFenceNoop 非队列直跑路径没有 fence:检查不影响 push。
func TestPushRefs_NoFenceNoop(t *testing.T) {
	b := &fencePushBackend{}
	e := &Executor{backend: b}
	_, err := e.pushRefs(context.Background(), gitbackend.PushOptions{})
	require.NoError(t, err)
	assert.Equal(t, int32(1), atomic.LoadInt32(&b.pushCalls))
}

// TestPushTagLeased_PreFenceBlocks 单 tag 推送同样受写前断言约束。
func TestPushTagLeased_PreFenceBlocks(t *testing.T) {
	b := &fencePushBackend{}
	e := &Executor{backend: b}
	ctx := WithFence(context.Background(), func(context.Context) error {
		return errors.New("lease lost")
	})

	err := e.pushTagLeased(ctx, t.TempDir(), "origin", "v1.0.0", gitbackend.AuthConfig{})
	require.ErrorIs(t, err, ErrPushLeaseLost)
	assert.Zero(t, atomic.LoadInt32(&b.tagCalls))
}

// blockingPushBackend 模拟 push 进行中:阻塞到 ctx 取消,再返回取消错误。
type blockingPushBackend struct {
	gitbackend.GitBackend
	started chan struct{}
}

func (b *blockingPushBackend) Push(ctx context.Context, _ gitbackend.PushOptions) (*gitbackend.PushResult, error) {
	close(b.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestPushRefs_ContextCancellationPropagates push 中断(租约丢失触发的
// cancel)必须原样上抛,不能被吞成成功 —— 否则中断的 push 会被记成完成。
func TestPushRefs_ContextCancellationPropagates(t *testing.T) {
	b := &blockingPushBackend{started: make(chan struct{})}
	e := &Executor{backend: b}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := e.pushRefs(ctx, gitbackend.PushOptions{})
		errCh <- err
	}()
	<-b.started
	cancel()
	err := <-errCh
	require.ErrorIs(t, err, context.Canceled)
}

// TestPushRefs_AtomicForMultiRefCapableBackend 多 ref + 支持原子(native)
// ⇒ 自动请求 --atomic(TD-3:避免部分成功)。
func TestPushRefs_AtomicForMultiRefCapableBackend(t *testing.T) {
	b := &fencePushBackend{atomicCapable: true}
	e := &Executor{backend: b}
	_, err := e.pushRefs(context.Background(), gitbackend.PushOptions{
		RefSpecs: []string{"refs/heads/a:refs/heads/a", "refs/heads/b:refs/heads/b"},
	})
	require.NoError(t, err)
	assert.True(t, b.lastPushOpts.Atomic, "多 ref 推送必须请求原子语义")
}

// TestPushRefs_SingleRefNoAtomic 单 ref 无部分成功问题,不请求原子。
func TestPushRefs_SingleRefNoAtomic(t *testing.T) {
	b := &fencePushBackend{atomicCapable: true}
	e := &Executor{backend: b}
	_, err := e.pushRefs(context.Background(), gitbackend.PushOptions{
		RefSpecs: []string{"refs/heads/a:refs/heads/a"},
	})
	require.NoError(t, err)
	assert.False(t, b.lastPushOpts.Atomic)
}

// TestPushRefs_GogitNoAtomic gogit 不支持原子:不得请求(SDK 会 fail-fast),
// 保持逐条更新以免部署直接失败。
func TestPushRefs_GogitNoAtomic(t *testing.T) {
	b := &fencePushBackend{atomicCapable: false}
	e := &Executor{backend: b}
	_, err := e.pushRefs(context.Background(), gitbackend.PushOptions{
		RefSpecs: []string{"refs/heads/a:refs/heads/a", "refs/heads/b:refs/heads/b"},
	})
	require.NoError(t, err)
	assert.False(t, b.lastPushOpts.Atomic)
}

// TestPushRefs_AtomicFallbackWhenRemoteUnsupported 远端不认识 --atomic:
// 首次失败后降级重推一次(不把能力缺失当业务失败)。
func TestPushRefs_AtomicFallbackWhenRemoteUnsupported(t *testing.T) {
	b := &fencePushBackend{atomicCapable: true, atomicUnsupportedOnce: true}
	e := &Executor{backend: b}
	_, err := e.pushRefs(context.Background(), gitbackend.PushOptions{
		RefSpecs: []string{"refs/heads/a:refs/heads/a", "refs/heads/b:refs/heads/b"},
	})
	require.NoError(t, err)
	assert.Equal(t, []bool{true, false}, b.pushAtoms, "必须先原子请求、再降级一次")
	assert.False(t, b.lastPushOpts.Atomic)
}

// TestBuildForceLease 强推形态矩阵(TD-3 第二步 + 残余收口):
// 单 ref+已知 SHA ⇒ 条件强推;多 ref 同样逐 ref CAS(native 与 gogit
// 均支持多 ref lease,旧能力断言兜底已删);
// 确认不存在的 ref 不进 lease(协议级 create-CAS 保护创建竞态)。
func TestBuildForceLease(t *testing.T) {
	t.Run("非强推不做 lease", func(t *testing.T) {
		e := &Executor{backend: &fencePushBackend{}}
		force, lease := e.buildForceLease(false, []string{"refs/heads/main"}, map[string]string{"refs/heads/main": "abc"})
		assert.False(t, force)
		assert.Nil(t, lease)
	})

	t.Run("单 ref 已知 SHA", func(t *testing.T) {
		e := &Executor{backend: &fencePushBackend{}}
		force, lease := e.buildForceLease(true, []string{"refs/heads/main"}, map[string]string{"refs/heads/main": "abc"})
		assert.False(t, force, "条件强推本身即 force 语义")
		assert.Equal(t, map[string]string{"refs/heads/main": "abc"}, lease)
	})

	t.Run("单 ref 确认不存在 ⇒ create-CAS", func(t *testing.T) {
		e := &Executor{backend: &fencePushBackend{}}
		force, lease := e.buildForceLease(true, []string{"refs/heads/new"}, nil)
		assert.False(t, force, "创建语义由协议 create-CAS absent,不需要裸 --force")
		assert.Nil(t, lease)
	})

	t.Run("多 ref 全已知且后端支持", func(t *testing.T) {
		e := &Executor{backend: &fencePushBackend{}}
		refs := []string{"refs/heads/a", "refs/heads/b"}
		force, lease := e.buildForceLease(true, refs, map[string]string{
			"refs/heads/a": "sha-a", "refs/heads/b": "sha-b",
		})
		assert.False(t, force)
		assert.Equal(t, map[string]string{"refs/heads/a": "sha-a", "refs/heads/b": "sha-b"}, lease)
	})

	t.Run("混合:已知+不存在 ⇒ 仅已知 ref 进 lease", func(t *testing.T) {
		e := &Executor{backend: &fencePushBackend{}}
		refs := []string{"refs/heads/a", "refs/heads/new"}
		force, lease := e.buildForceLease(true, refs, map[string]string{"refs/heads/a": "sha-a"})
		assert.False(t, force, "已知 ref 逐 ref CAS;不存在 ref 由 create-CAS 保护")
		assert.Equal(t, map[string]string{"refs/heads/a": "sha-a"}, lease)
	})

	t.Run("多 ref 恒构造 lease(能力断言已删)", func(t *testing.T) {
		e := &Executor{backend: &fencePushBackend{}}
		refs := []string{"refs/heads/a", "refs/heads/b"}
		force, lease := e.buildForceLease(true, refs, map[string]string{
			"refs/heads/a": "sha-a", "refs/heads/b": "sha-b",
		})
		assert.False(t, force, "多 ref 也走逐 ref CAS,不再回退裸 --force")
		assert.Equal(t, map[string]string{"refs/heads/a": "sha-a", "refs/heads/b": "sha-b"}, lease)
	})
}
