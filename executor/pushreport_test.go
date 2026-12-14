package executor

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/model"
	gitbackend "github.com/yi-nology/go-git-platform/gitbackend"
)

// TestMarkPushStatus 结构化判决优先级:conflict > rejected > 原样透传。
func TestMarkPushStatus(t *testing.T) {
	base := errors.New(`! [remote rejected] main -> main (protected branch hook declined)`)

	t.Run("报告缺失原样返回", func(t *testing.T) {
		assert.Equal(t, base, markPushStatus(nil, base))
		assert.Equal(t, base, markPushStatus(&gitbackend.PushResult{}, base))
	})

	t.Run("conflict 优先于 rejected(atomic filler)", func(t *testing.T) {
		err := markPushStatus(&gitbackend.PushResult{Report: &gitbackend.PushReport{Results: []gitbackend.RefPushResult{
			{Ref: "refs/heads/a", Status: gitbackend.PushStatusRejected, Reason: "atomic push failed"},
			{Ref: "refs/heads/b", Status: gitbackend.PushStatusConflict, Reason: "non-fast-forward"},
		}}}, base)
		var psm *pushStatusMark
		require.ErrorAs(t, err, &psm)
		assert.Equal(t, gitbackend.PushStatusConflict, psm.status)
		assert.Equal(t, base.Error(), err.Error(), "错误文案保持原样")
	})

	t.Run("rejected 标记", func(t *testing.T) {
		err := markPushStatus(&gitbackend.PushResult{Report: &gitbackend.PushReport{Results: []gitbackend.RefPushResult{
			{Ref: "refs/heads/main", Status: gitbackend.PushStatusRejected},
		}}}, base)
		var psm *pushStatusMark
		require.ErrorAs(t, err, &psm)
		assert.Equal(t, gitbackend.PushStatusRejected, psm.status)
	})

	t.Run("全 unknown 不标记", func(t *testing.T) {
		err := markPushStatus(&gitbackend.PushResult{Report: &gitbackend.PushReport{Results: []gitbackend.RefPushResult{
			{Ref: "refs/heads/main", Status: gitbackend.PushStatusUnknown},
		}}}, base)
		assert.Equal(t, base, err)
	})
}

// TestClassifyError_PushReport 受保护分支拒收不得被判成 conflict。
func TestClassifyError_PushReport(t *testing.T) {
	base := errors.New(`! [remote rejected] main -> main (protected branch hook declined)`)

	// 旧行为:关键词 "rejected" ⇒ conflict(误导用户开 force)。
	assert.Equal(t, model.ErrorConflict, ClassifyError(base))

	// 有新报告:policy 拒收 ⇒ git 类。
	rejected := markPushStatus(&gitbackend.PushResult{Report: &gitbackend.PushReport{Results: []gitbackend.RefPushResult{
		{Ref: "refs/heads/main", Status: gitbackend.PushStatusRejected},
	}}}, base)
	assert.Equal(t, model.ErrorGit, ClassifyError(rejected))

	// conflict ⇒ 保持 conflict。
	conflict := markPushStatus(&gitbackend.PushResult{Report: &gitbackend.PushReport{Results: []gitbackend.RefPushResult{
		{Ref: "refs/heads/main", Status: gitbackend.PushStatusConflict},
	}}}, base)
	assert.Equal(t, model.ErrorConflict, ClassifyError(conflict))
}

// TestReportOutcome 逐 ref 达成统计:行缺失/unknown 不可判;up-to-date 计入达成。
func TestReportOutcome(t *testing.T) {
	branches := []string{"a", "b"}

	t.Run("行缺失不可判", func(t *testing.T) {
		_, _, ok := reportOutcome(&gitbackend.PushReport{Results: []gitbackend.RefPushResult{
			{Ref: "refs/heads/a", Status: gitbackend.PushStatusSucceeded},
		}}, branches)
		assert.False(t, ok)
	})

	t.Run("unknown 不可判", func(t *testing.T) {
		_, _, ok := reportOutcome(&gitbackend.PushReport{Results: []gitbackend.RefPushResult{
			{Ref: "refs/heads/a", Status: gitbackend.PushStatusSucceeded},
			{Ref: "refs/heads/b", Status: gitbackend.PushStatusUnknown},
		}}, branches)
		assert.False(t, ok)
	})

	t.Run("up-to-date 计入达成(重试累计)", func(t *testing.T) {
		achieved, total, ok := reportOutcome(&gitbackend.PushReport{Results: []gitbackend.RefPushResult{
			{Ref: "refs/heads/a", Status: gitbackend.PushStatusUpToDate},
			{Ref: "refs/heads/b", Status: gitbackend.PushStatusRejected},
		}}, branches)
		require.True(t, ok)
		assert.Equal(t, 1, achieved)
		assert.Equal(t, 2, total)
	})
}

// TestWikiNonFastForward 报告优先,不可用回退关键词。
func TestWikiNonFastForward(t *testing.T) {
	kw := errors.New("! [rejected] main -> main (non-fast-forward)")

	t.Run("报告 conflict ⇒ 是", func(t *testing.T) {
		assert.True(t, wikiNonFastForward(&gitbackend.PushResult{Report: &gitbackend.PushReport{Results: []gitbackend.RefPushResult{
			{Ref: "refs/heads/main", Status: gitbackend.PushStatusConflict},
		}}}, errors.New("push rejected")))
	})

	t.Run("报告有判决且无 conflict ⇒ 否", func(t *testing.T) {
		assert.False(t, wikiNonFastForward(&gitbackend.PushResult{Report: &gitbackend.PushReport{Results: []gitbackend.RefPushResult{
			{Ref: "refs/heads/main", Status: gitbackend.PushStatusRejected},
		}}}, kw))
	})

	t.Run("报告全 unknown ⇒ 回退关键词", func(t *testing.T) {
		assert.True(t, wikiNonFastForward(&gitbackend.PushResult{Report: &gitbackend.PushReport{Results: []gitbackend.RefPushResult{
			{Ref: "refs/heads/main", Status: gitbackend.PushStatusUnknown},
		}}}, kw))
	})

	t.Run("无报告 ⇒ 回退关键词", func(t *testing.T) {
		assert.True(t, wikiNonFastForward(nil, kw))
	})
}
