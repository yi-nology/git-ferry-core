package executor

import (
	"context"
	"errors"
	"strings"

	"github.com/yi-nology/go-git-platform/gitbackend"

	"github.com/yi-nology/git-ferry-core/model"
)

// run 结果四值语义(#56)的**唯一聚合入口**。
//
// 背景:对账侧已是 6 值状态机,但运行结果侧长期只有 running/success/failed
// ——「push 连接断了不知道对端收没收到」与「push 被明确拒绝」被混为一谈,
// 前者按 failed 重试可能产生副作用(重复推进/覆盖),后者才是真失败。
//
// 错误侧由 push 阶段打标记(ambiguousError / partialPushError),
// 这里只做确定性归类;标记可穿透 retry.Do 与 oekiterrors.Wrap 的包装链
// (errors.As 逐层解包)。

// ambiguousError 标记:push 阶段的网络类中断/超时 —— 远端是否已收到
// **无法确认**。落 run=unknown,由 TriggerReconcileOnce 对账收敛,
// 不进入自动重试(盲目重试可能有副作用)。
type ambiguousError struct {
	error
}

// partialPushError 标记:多 refSpec 推送被拒,但逐 ref 探测证实
// pushed 个已推进(0 < pushed < total)。落 run=partial。
type partialPushError struct {
	error
	pushed int
	total  int
}

// Pushed/Total 暴露部分推进计数(日志与诊断用)。
func (e *partialPushError) Pushed() int { return e.pushed }
func (e *partialPushError) Total() int  { return e.total }

// AggregateRunStatus 从 pipeline 错误推导 run 终态。
//
// 确定性规则(单源,勿在别处另写一套):
//
//	nil                 → success  全部必选阶段成功
//	As(ambiguousError)  → unknown  push 网络中断/超时,远端状态未知
//	As(partialPushError)→ partial  多 ref 推送部分推进
//	其余                → failed    明确未达成(auth/rejected/config 等)
func AggregateRunStatus(pipelineErr error) string {
	if pipelineErr == nil {
		return model.StatusSuccess
	}
	var amb *ambiguousError
	if errors.As(pipelineErr, &amb) {
		return model.StatusUnknown
	}
	var part *partialPushError
	if errors.As(pipelineErr, &part) {
		return model.StatusPartial
	}
	return model.StatusFailed
}

// isAmbiguousPushError 判定「远端是否收到无法确认」的网络类错误。
//
// 只认**连接层中断**(请求可能已发出、对端可能已处理):
//   - ctx 超时/取消:push 在途被掐断
//   - connection reset / broken pipe / EOF:对端收到后连接异常
//   - i/o timeout / timed out:读写超时,写入是否到达未知
//
// **不认**连接建立失败与服务端明确拒绝 —— 那些请求根本没被处理,
// 远端确定没变,是真 failed:
//   - connection refused / repository not found / auth / rejected / non-fast-forward
func isAmbiguousPushError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, kw := range []string{
		"connection reset",
		"broken pipe",
		"unexpected eof",
		"i/o timeout",
		"timed out",
		"timeout", // git/go-git 的 "context deadline exceeded (Client.Timeout ...)" 等
	} {
		if strings.Contains(msg, kw) {
			return true
		}
	}
	return false
}

// classifyMultiPushOutcome 多 refSpec 推送失败后的 partial 判定(#56)。
//
// 快路径(首选):SDK PushReport 完整时,直接用**推送当时**的逐 ref 快照
// 判决 —— succeeded + up-to-date 计达成;行缺失/全 unknown 视为不可判,
// 回退慢路径。既省掉一次目标端 fetch + 2N 次 rev-parse,也避免探测时
// 被并发写者改变目标状态而误归因。
//
// 慢路径(回退):拉一次目标端,把每个待推分支的「本地待推 SHA」与
// 「目标端现状 SHA」比对 —— 相等即该分支已推进(git 部分拒绝时已推的
// ref 不会回滚)。
//
// 返回:
//   - partialPushError: 0 < 推进数 < 总数 ⇒ 聚合层落 partial
//   - nil: 零推进(真 failed)或探测本身失败(无法判定,交回原错误 ——
//     此时 pushStage 若已判网络类则走 ambiguous/unknown,否则保持 failed,
//     fail-closed 不把「探不清」误报成 partial)
func (e *Executor) classifyMultiPushOutcome(
	ctx context.Context, dir string, branches []string,
	repo *model.Repo, platform *model.Platform, pushErr error,
	res *gitbackend.PushResult,
) error {
	if len(branches) == 0 {
		return nil
	}
	// 快路径:推送报告完整 ⇒ 用推送当时的逐 ref 判决。
	var report *gitbackend.PushReport
	if res != nil {
		report = res.Report
	}
	if achieved, total, ok := reportOutcome(report, branches); ok {
		if achieved > 0 && achieved < total {
			return &partialPushError{error: pushErr, pushed: achieved, total: total}
		}
		return nil
	}
	// 慢路径:报告缺失/不完整,回退目标端探测。
	// 与分歧判定同款的一次性目标端取回;只拉本次涉及的分支。
	if _, err := e.backend.Fetch(ctx, gitbackend.FetchOptions{
		RepoPath: dir,
		Remote:   RemoteTarget,
		Branches: branches,
		Auth:     e.authConfig(ctx, repo, platform),
	}); err != nil {
		return nil
	}
	pushed := 0
	for _, b := range branches {
		local, lerr := e.backend.RevParse(ctx, dir, "refs/heads/"+b)
		if lerr != nil {
			continue
		}
		remote, rerr := e.backend.RevParse(ctx, dir, "refs/remotes/"+RemoteTarget+"/"+b)
		if rerr != nil {
			continue
		}
		if local == remote {
			pushed++
		}
	}
	if pushed > 0 && pushed < len(branches) {
		return &partialPushError{error: pushErr, pushed: pushed, total: len(branches)}
	}
	return nil
}
