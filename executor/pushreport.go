package executor

// 本文件把 go-git-platform v1.11+ 的 PushReport(SDK v1.12.1/v1.13.2 修完
// gogit 归因缺口后跨后端一致)接进推送判决:
//   - markPushStatus:把逐 ref 判决挂到错误链上,供 ClassifyError/wiki 判定
//     区分「策略拒收(protected branch/hook)」与「真冲突(目标已前进)」;
//   - reportOutcome:多 ref 推送失败后的 partial 判定优先用推送当时的
//     逐 ref 快照,替代失败后对目标端再 fetch + 2N 次 rev-parse 的探测;
//   - wikiNonFastForward:wiki 分支的非快进判定同源。
//
// 报告缺失/行缺失/全 unknown 一律回退旧路径(fail-closed,不 fail-open)。

import (
	gitbackend "github.com/yi-nology/go-git-platform/gitbackend"
)

// pushStatusMark 包裹原始推送错误并携带 PushReport 归纳出的单一判决。
//
// 优先级:任一 conflict ⇒ conflict(atomic 组的 filler 行是 rejected,
// 不能把真冲突误判成策略拒收);否则任一 rejected ⇒ rejected。
type pushStatusMark struct {
	err    error
	status gitbackend.PushStatus
}

func (m *pushStatusMark) Error() string { return m.err.Error() }

func (m *pushStatusMark) Unwrap() error { return m.err }

// markPushStatus 返回带结构化判决的错误。报告不可用时原样返回 err,
// 由调用方继续走关键词兜底。
func markPushStatus(res *gitbackend.PushResult, err error) error {
	if err == nil || res == nil || res.Report == nil || len(res.Report.Results) == 0 {
		return err
	}
	rejected := false
	for _, r := range res.Report.Results {
		switch r.Status {
		case gitbackend.PushStatusConflict:
			return &pushStatusMark{err: err, status: gitbackend.PushStatusConflict}
		case gitbackend.PushStatusRejected:
			rejected = true
		}
	}
	if rejected {
		return &pushStatusMark{err: err, status: gitbackend.PushStatusRejected}
	}
	return err
}

// reportOutcome 从推送报告统计多分支推送的达成面。
//
// 要求每个目标分支在报告里都有行且无 unknown,否则返回 ok=false 交回
// 目标端探测(报告不完整时不得据此判 partial/failed)。
// UpToDate 计入 achieved:重试场景里上一轮已推成功的分支本轮报告正是
// up-to-date,只数 succeeded 会把累计成果抹掉。
func reportOutcome(rep *gitbackend.PushReport, branches []string) (achieved, total int, ok bool) {
	if rep == nil || len(branches) == 0 {
		return 0, 0, false
	}
	byRef := make(map[string]gitbackend.RefPushResult, len(rep.Results))
	for _, r := range rep.Results {
		byRef[r.Ref] = r
	}
	for _, b := range branches {
		r, has := byRef["refs/heads/"+b]
		if !has || r.Status == gitbackend.PushStatusUnknown {
			return 0, 0, false
		}
		if r.Status == gitbackend.PushStatusSucceeded || r.Status == gitbackend.PushStatusUpToDate {
			achieved++
		}
	}
	return achieved, len(branches), true
}

// wikiNonFastForward 判断 wiki 推送失败是否"非快进拒绝"。
//
// 优先 PushReport:conflict ⇒ 是;报告有判决行且无 conflict ⇒ 否;
// 报告缺失/全 unknown ⇒ 回退关键词(认证/网络错误的报告通常不可用)。
func wikiNonFastForward(res *gitbackend.PushResult, err error) bool {
	judged := false
	if res != nil && res.Report != nil {
		for _, r := range res.Report.Results {
			if r.Status == gitbackend.PushStatusConflict {
				return true
			}
			if r.Status != gitbackend.PushStatusUnknown {
				judged = true
			}
		}
	}
	if judged {
		return false
	}
	return isNonFastForward(err)
}
