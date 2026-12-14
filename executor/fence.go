package executor

import (
	"context"
	"strings"

	"github.com/oekit/logx"
	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/yi-nology/git-ferry-core/model"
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
// 目标端条件写入(TD-3 第二步 + 残余收口):强推路径逐 ref 用
// --force-with-lease(见 buildForceLease)—— 远端在检查后到 push 前被推进
// ⇒ 目标侧拒绝覆盖;确认不存在的 ref 由协议 create-CAS 保护(客户端
// old-oid=zero 与远端不符 ⇒ 服务端拒绝);期望值缺口由
// resolveLeaseExpectations 推送前补齐,目标端不可达 ⇒ fail-closed 中止。
// 非强推由 git 自身 non-fast-forward 保护。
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

// resolveLeaseExpectations 补齐强推 lease 的缺失期望值(TD-3 残余收口)。
//
// 分歧检查只为「做过分歧判定的 ref」回填期望值;allow 策略跳过检查、
// RevParse 边缘情况会留下缺口 ⇒ 旧实现整体退回裸 --force(目标端无 CAS、
// 无非快进保护)。现在推送前对缺失 ref 做两段式取回:
//  1. 按分支 fetch 全部缺失 ref(一条连接,轻量);
//  2. 失败 ⇒ 全量 fetch 区分「ref 不存在」与「目标端不可达」;
//     全量也失败 ⇒ fail-closed 中止,不静默退回裸 --force。
//
// 取回后按 ref 落位:
//   - 目标端存在 ⇒ 远端跟踪 ref 的 SHA 进 lease(逐 ref CAS);
//   - 目标端确认不存在 ⇒ 留空:create-CAS 保护创建竞态(见 buildForceLease)。
//
// 已有期望值的 ref **不刷新**:那是对「分歧检查所放行的目标状态」的钉定,
// 刷新会吞掉「检查后到 push 前被推进」的 CAS 窗口。
func (e *Executor) resolveLeaseExpectations(ctx context.Context, dir string, refs []string, shas map[string]string, repo *model.Repo, platform *model.Platform) error {
	missing := make([]string, 0, len(refs))
	for _, ref := range refs {
		if !strings.HasPrefix(ref, "refs/heads/") || shas[ref] != "" {
			continue // 非 heads ref 不在 lease 语义内;已有期望值不刷新
		}
		missing = append(missing, ref)
	}
	if len(missing) == 0 {
		return nil
	}
	branches := make([]string, 0, len(missing))
	for _, ref := range missing {
		branches = append(branches, strings.TrimPrefix(ref, "refs/heads/"))
	}
	logx.Info("强推 lease 期望值缺口,fetch 目标端补齐",
		"refs", strings.Join(missing, ","))
	// 第一段:按分支 fetch(一条连接取回全部缺失 ref)。失败只说明
	// 「至少一个 ref 有问题」,不能区分「不存在」与「不可达」。
	if _, err := e.backend.Fetch(ctx, gitbackend.FetchOptions{
		RepoPath: dir,
		Remote:   RemoteTarget,
		Branches: branches,
		Auth:     e.authConfig(ctx, repo, platform),
	}); err != nil {
		// 第二段:全量 fetch 区分。也失败 ⇒ 目标端不可达 ⇒ fail-closed。
		// 与 fetchTargetForDivergence 的 knownBranches 守卫不同:混合
		// (已知+缺失)集合里,单分支失败是**预期内**(首次推送),不能按
		// 「已知存在却连不上」fail-closed。
		if ferr := e.fetchTargetAll(ctx, dir, repo, platform); ferr != nil {
			return oekiterrors.Wrap(ferr, "cannot resolve force-with-lease expectations: target unreachable; "+
				"refusing to push without knowing the target state")
		}
		logx.Info("部分目标 ref 不存在(首次推送),按 create-CAS 处理",
			"refs", strings.Join(missing, ","))
	}
	for _, b := range branches {
		ref := "refs/heads/" + b
		sha, err := e.backend.RevParse(ctx, dir, "refs/remotes/"+RemoteTarget+"/"+b)
		if err != nil {
			continue // 目标端确认不存在 ⇒ 留空,create-CAS 保护
		}
		shas[ref] = sha
	}
	return nil
}

// buildForceLease 决定强推形态(TD-3 第二步 + 残余收口):
//   - 已知目标 SHA 的 ref ⇒ 逐 ref 目标端 CAS(期间被推进则拒绝);
//   - 确认不存在的 ref(resolveLeaseExpectations 已确认目标端没这个分支)
//     ⇒ 不进 lease map,以普通 refspec 推送:git 协议的 create-CAS
//     (客户端 old-oid=zero 与远端实际不符 ⇒ 服务端拒绝)覆盖创建竞态。
//
// 「SHA 未知 ⇒ 裸 --force」这一类已不存在:期望值缺口由
// resolveLeaseExpectations 在推送前按分支 fetch 补齐,fetch 失败直接
// fail-closed 中止,不静默降级。
//
// 多 ref lease 能力不再做接口断言:native 与 gogit(≥SDK v1.9)均返回 true,
// 旧的后端能力兜底分支(整体退回裸 force)已随 go-git-platform v1.13.2 删除。
func (e *Executor) buildForceLease(force bool, refs []string, shas map[string]string) (bool, map[string]string) {
	if !force || len(refs) == 0 {
		return false, nil
	}
	lease := make(map[string]string, len(refs))
	for _, ref := range refs {
		if sha := shas[ref]; sha != "" {
			lease[ref] = sha
		}
	}
	if len(lease) == 0 {
		return false, nil
	}
	return false, lease
}
