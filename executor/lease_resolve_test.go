package executor

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/model"
)

// TD-3 残余收口集成测试。

// TestResolveLeaseExpectations_TargetExists 现有分支:期望值 = 目标端 SHA。
func TestResolveLeaseExpectations_TargetExists(t *testing.T) {
	src, srcBare, dstBare := newLocalSyncLab(t)
	work := filepath.Join(t.TempDir(), "work")
	commitToSrc(t, src, "v1", "c1")

	svc := newMockService()
	exec, err := NewExecutor(svc)
	require.NoError(t, err)

	task := &model.SyncTask{Key: "lease-exists", SourceBranch: "main", TargetBranch: "main"}
	dstRepo := &model.Repo{CloneURL: dstBare}
	ctx := context.Background()

	// 目标端 main 先落地(`git init --bare -b main` 只有符号 HEAD,
	// refs/heads/main 要首次推送后才存在)。
	dstWork := filepath.Join(t.TempDir(), "dstwork")
	gitRun(t, t.TempDir(), "clone", "-q", srcBare, dstWork)
	gitRun(t, dstWork, "push", "-q", dstBare, "main")

	require.NoError(t, exec.cloneRepo(ctx, work, &model.Repo{CloneURL: srcBare}, task, nil))
	require.NoError(t, exec.ensureRemote(ctx, work, dstRepo))

	shas := map[string]string{}
	err = exec.resolveLeaseExpectations(ctx, work, []string{"refs/heads/main"}, shas, dstRepo, nil)
	require.NoError(t, err)
	assert.NotEmpty(t, shas["refs/heads/main"], "existing branch must get a lease expectation")
}

// TestResolveLeaseExpectations_AbsentRef 确认不存在:留空不进 lease,
// 创建竞态由协议 create-CAS 保护。
func TestResolveLeaseExpectations_AbsentRef(t *testing.T) {
	src, srcBare, dstBare := newLocalSyncLab(t)
	work := filepath.Join(t.TempDir(), "work")
	commitToSrc(t, src, "v1", "c1")

	svc := newMockService()
	exec, err := NewExecutor(svc)
	require.NoError(t, err)

	task := &model.SyncTask{Key: "lease-absent", SourceBranch: "main", TargetBranch: "new-branch"}
	dstRepo := &model.Repo{CloneURL: dstBare}
	ctx := context.Background()

	require.NoError(t, exec.cloneRepo(ctx, work, &model.Repo{CloneURL: srcBare}, task, nil))
	require.NoError(t, exec.ensureRemote(ctx, work, dstRepo))

	shas := map[string]string{}
	err = exec.resolveLeaseExpectations(context.Background(), work, []string{"refs/heads/new-branch"}, shas, dstRepo, nil)
	require.NoError(t, err)
	assert.Empty(t, shas["refs/heads/new-branch"], "absent ref must stay out of the lease")
}

// TestResolveLeaseExpectations_UnreachableFailsClosed 目标端不可达 ⇒
// fail-closed 中止(不静默退回裸 --force)。
func TestResolveLeaseExpectations_UnreachableFailsClosed(t *testing.T) {
	src, srcBare, _ := newLocalSyncLab(t)
	work := filepath.Join(t.TempDir(), "work")
	commitToSrc(t, src, "v1", "c1")

	svc := newMockService()
	exec, err := NewExecutor(svc)
	require.NoError(t, err)

	task := &model.SyncTask{Key: "lease-unreachable", SourceBranch: "main", TargetBranch: "main"}
	deadRepo := &model.Repo{CloneURL: filepath.Join(t.TempDir(), "does-not-exist.git")}
	ctx := context.Background()

	require.NoError(t, exec.cloneRepo(ctx, work, &model.Repo{CloneURL: srcBare}, task, nil))
	require.NoError(t, exec.ensureRemote(ctx, work, deadRepo))

	shas := map[string]string{}
	err = exec.resolveLeaseExpectations(ctx, work, []string{"refs/heads/main"}, shas, deadRepo, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "target unreachable")
}
