package executor

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/model"
)

// TestPush_MultiBranch_ListBranchesFailurePropagates 多分支 push 在列本地分支
// 失败时必须传播真实故障,不得映射成"no local branches match"。
//
// 回归背景(P1):旧实现 `all, lerr := e.listLocalBranches(dir); if lerr == nil`
// 把列举失败(仓损坏/目录缺失/超时)静默吞掉,branches 必空 ⇒ 报
// "no local branches match" —— 真实故障被误报为配置问题,pushStage 按可重试
// 错误白烧 3 次重试,诊断指向完全错误的方向。
func TestPush_MultiBranch_ListBranchesFailurePropagates(t *testing.T) {
	svc := newMockService()
	exec, err := NewExecutor(svc)
	require.NoError(t, err)

	task := &model.SyncTask{
		Key: "multi-diag", SourceBranch: "release/*", TargetBranch: "release/*",
	}
	// work 目录不存在 ⇒ listLocalBranches 必然失败(而不是"没有匹配分支")
	missing := t.TempDir() + "/missing-work"
	dstRepo := &model.Repo{CloneURL: t.TempDir()}

	_, err = exec.push(context.Background(), missing, task, dstRepo, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "list local branches failed",
		"列举失败必须传播真实错误,而非误报 no local branches match")
	assert.NotContains(t, err.Error(), "no local branches match")
}

// TestListLocalBranches_ParentCtxPassThrough listLocalBranches 必须继承调用方
// ctx:父 ctx 已取消时立即失败,不得用 context.Background() 脱离取消面
// (旧实现失锁/停机后仍可独跑最长 15s)。
func TestListLocalBranches_ParentCtxPassThrough(t *testing.T) {
	svc := newMockService()
	exec, err := NewExecutor(svc)
	require.NoError(t, err)

	src, _, _ := newLocalSyncLab(t)
	commitToSrc(t, src, "main", "c1")

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 预先取消

	_, err = exec.listLocalBranches(ctx, src)
	require.Error(t, err, "父 ctx 已取消 ⇒ 列举必须立刻失败(取消面透传)")
}
