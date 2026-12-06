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
}

func (b *fencePushBackend) Push(context.Context, gitbackend.PushOptions) (*gitbackend.PushResult, error) {
	atomic.AddInt32(&b.pushCalls, 1)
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
