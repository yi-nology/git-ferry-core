package executor

import (
	"context"

	"github.com/oekit/logx"
	oekiterrors "github.com/oekit/pkg/errors"
	gitbackend "github.com/yi-nology/go-git-platform/gitbackend"
)

// ===== Git Push 端到端 fencing =====
//
// repository 层的 lease_version 只能拒绝失锁 Worker 的续租/收尾;远端写入
// 本身不受数据库约束。队列 worker 通过 WithFence 把「当前租约断言」注入
// 执行 ctx,executor 在所有 push 前后各断言一次:
//   - 写前失锁 ⇒ 不碰远端(旧属主立即停手);
//   - 写后失锁 ⇒ 即使 push 返回成功也让本次执行失败 —— 远端可能已被旧属主
//     写入,结果不具权威性,由新属主重跑收敛并留下失败证据。
//
// 目标端条件写入(TD-3 第二步):强推路径在已知目标 SHA 时用
// --force-with-lease(见 forceWithLeaseOptions)—— 远端在检查后到 push 前
// 被推进 ⇒ 目标侧拒绝覆盖;非强推由 git 自身 non-fast-forward 保护。
// 仍存边界:多分支强推/目标 SHA 未知时退回 --force(只有一个 approvalTargetRef
// 可用);post 断言对这类情况只能事后发现、不能回滚。
// 非队列直跑路径没有租约,fence 未注入 ⇒ 检查为 no-op。

// FenceFunc 租约断言回调。返回 nil = 仍持有执行权;非 nil(通常
// repository.ErrLeaseLost)= 已失锁。
type FenceFunc func(context.Context) error

type fenceKey struct{}

// WithFence 把租约断言注入执行 ctx。fn 为 nil 时原样返回(兼容直跑路径)。
func WithFence(ctx context.Context, fn FenceFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, fenceKey{}, fn)
}

// ErrPushLeaseLost push 因租约丢失被拒绝(或 push 完成后发现失锁)。
// 调用方据此区分「网络/push 本身失败」与「执行权已不归本人」。
var ErrPushLeaseLost = oekiterrors.New("git push fencing: executor lease lost")

// checkFence 执行注入的断言;未注入 = nil。
func checkFence(ctx context.Context) error {
	fn, _ := ctx.Value(fenceKey{}).(FenceFunc)
	if fn == nil {
		return nil
	}
	return fn(ctx)
}

// atomicPushCapable 可选能力探测:后端能否把一次推送里的多个 ref 原子提交
// (native=--atomic;gogit 无跨 ref 事务)。不扩 GitBackend 契约,按需断言。
type atomicPushCapable interface {
	SupportsAtomicPush() bool
}

// requestAtomicPush 多 ref 推送时请求原子语义(TD-3 第一步):避免
// 「A 分支已更新、B 分支被拒」的部分成功。gogit 不请求(SDK 对 Atomic
// fail-fast)—— 由能力探测决定,不盲目设置导致 gogit 部署直接失败。
func (e *Executor) requestAtomicPush(opts *gitbackend.PushOptions) {
	if opts == nil || opts.Atomic || len(opts.RefSpecs) <= 1 {
		return
	}
	if c, ok := e.backend.(atomicPushCapable); ok && c.SupportsAtomicPush() {
		opts.Atomic = true
	}
}

// pushRefs 是所有远端 ref 写入的统一入口:写前断言、写后再断言。
func (e *Executor) pushRefs(ctx context.Context, opts gitbackend.PushOptions) (*gitbackend.PushResult, error) {
	e.requestAtomicPush(&opts)
	if err := checkFence(ctx); err != nil {
		return nil, oekiterrors.Wrapf(ErrPushLeaseLost, "pre-push assertion: %v", err)
	}
	res, err := e.backend.Push(ctx, opts)
	if err != nil && opts.Atomic && oekiterrors.Is(err, gitbackend.ErrAtomicPushUnsupported) {
		// 服务端不认识 --atomic(native 只有在远端拒绝时才返回该哨兵):
		// 降级为普通推送,保留原子化之前的行为。调用方仍会看到部分成功
		// 探测逻辑(多 ref 失败后逐 ref 核对),不会把半推当成功。
		logx.Warn("remote does not support atomic push; retrying non-atomic", "refspecs", opts.RefSpecs)
		opts.Atomic = false
		res, err = e.backend.Push(ctx, opts)
	}
	if ferr := checkFence(ctx); ferr != nil {
		if err != nil {
			return res, oekiterrors.Wrapf(ErrPushLeaseLost,
				"post-push assertion (push error: %v): %v", err, ferr)
		}
		return res, oekiterrors.Wrap(ErrPushLeaseLost,
			"push completed but lease was lost during push: "+ferr.Error())
	}
	return res, err
}

// pushTagLeased 单个 tag 推送的 fencing 版本(批量失败后的逐个回退路径)。
func (e *Executor) pushTagLeased(ctx context.Context, dir, remote, name string, auth gitbackend.AuthConfig) error {
	if err := checkFence(ctx); err != nil {
		return oekiterrors.Wrapf(ErrPushLeaseLost, "pre-push tag %s: %v", name, err)
	}
	err := e.backend.PushTag(ctx, dir, remote, name, auth)
	if ferr := checkFence(ctx); ferr != nil {
		if err != nil {
			return oekiterrors.Wrapf(ErrPushLeaseLost,
				"post-push tag %s (push error: %v): %v", name, err, ferr)
		}
		return oekiterrors.Wrapf(ErrPushLeaseLost,
			"tag %s pushed but lease was lost: %v", name, ferr)
	}
	return err
}

// forceWithLeaseOptions 决定强推形态(TD-3 第二步):
//   - 单分支 + 已知目标 SHA ⇒ (false, lease):目标端 CAS,期间被推进则拒绝;
//   - 多分支 / 目标 SHA 未知(首次推送、allow 策略未取远端等)⇒ (true, nil):
//     保持 --force 语义 —— 多 ref 的租约需要逐 ref 期望值,当前只对
//     主推送分支取到 SHA;未知 SHA 无法构造期望值。
func forceWithLeaseOptions(force, multi bool, targetBranch, targetSHA string) (bool, map[string]string) {
	if !force {
		return false, nil
	}
	if !multi && targetBranch != "" && targetSHA != "" {
		return false, map[string]string{"refs/heads/" + targetBranch: targetSHA}
	}
	return true, nil
}
