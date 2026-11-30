package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	"gorm.io/gorm"
)

// newDistTestService 分发组测试服务(带 repos/tasks/distribution)。
func newDistTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	svc, db := newPolicyEngineService(t)
	require.NoError(t, db.AutoMigrate(&model.DistributionGroup{}, &model.ReconcileRecord{}, &model.SyncRun{}))
	// AutoMigrate 补 sync_tasks 的 distribution_group_id 列(模型已带)。
	require.NoError(t, db.AutoMigrate(&model.SyncTask{}))
	svc.distribution = repository.NewDistributionGroupRepository(db)
	return svc, db
}

// distSetupRepos 造源仓 + 目标仓。
func distSetupRepos(t *testing.T, db *gorm.DB, src string, targets []string) {
	t.Helper()
	repoDAO, err := repository.NewRepoRepository(db)
	require.NoError(t, err)
	for _, key := range append([]string{src}, targets...) {
		require.NoError(t, repoDAO.Create(&model.Repo{
			Key: key, Name: key, Platform: "github", Status: model.RepoStatusActive,
		}))
	}
}

func TestDistributionGroup_CreateExpandsMembers(t *testing.T) {
	svc, db := newDistTestService(t)
	ctx := context.Background()
	distSetupRepos(t, db, "src-repo", []string{"tgt-gh", "tgt-gl", "tgt-bb"})

	res, err := svc.CreateDistributionGroup(ctx, CreateDistributionGroupRequest{
		Name:          "oss-mirror",
		SourceRepoKey: "src-repo",
		SourceBranch:  "main",
		TargetBranch:  "main",
		Targets: []model.DistributionTargetSpec{
			{TargetRepoKey: "tgt-gh", Enabled: true},
			{TargetRepoKey: "tgt-gl", Enabled: true},
			{TargetRepoKey: "tgt-bb", Enabled: true},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, res.Group)
	assert.Len(t, res.Members, 3, "一次操作创建三任务(#54 验收)")

	// 成员任务:组关系 + 组级分支映射下发 + 仍是普通任务
	for _, m := range res.Members {
		assert.Equal(t, res.Group.ID, m.DistributionGroupID)
		assert.Equal(t, "src-repo", m.SourceRepoKey)
	}
	assert.Equal(t, "tgt-gh", res.Members[0].TargetRepoKey)

	// 成员仍可独立触发(普通任务能力不破坏)
	err = svc.DeleteTask(ctx, res.Members[0].Key)
	require.NoError(t, err)
}

func TestDistributionGroup_StatusAggregate(t *testing.T) {
	svc, db := newDistTestService(t)
	ctx := context.Background()
	distSetupRepos(t, db, "src", []string{"a", "b", "c"})

	res, err := svc.CreateDistributionGroup(ctx, CreateDistributionGroupRequest{
		Name: "g1", SourceRepoKey: "src",
		Targets: []model.DistributionTargetSpec{
			{TargetRepoKey: "a", Enabled: true},
			{TargetRepoKey: "b", Enabled: true},
			{TargetRepoKey: "c", Enabled: true},
		},
	})
	require.NoError(t, err)

	// 模拟成员运行态:a=success / b=failed / c=未跑
	now := time.Now()
	require.NoError(t, svc.tasks.taskRepository.UpdateLastRun(res.Members[0].Key, &now, model.StatusSuccess))
	require.NoError(t, svc.tasks.taskRepository.UpdateLastRun(res.Members[1].Key, &now, model.StatusFailed))

	st, err := svc.GetDistributionGroupStatus(ctx, "g1")
	require.NoError(t, err)
	require.Len(t, st.Members, 3)
	assert.Equal(t, 1, st.Healthy)
	assert.Equal(t, 1, st.Degraded)
	assert.Equal(t, 1, st.Unrun)
	assert.InDelta(t, 33.33, st.SuccessRate, 0.1)
	assert.Equal(t, "github", st.Members[0].TargetPlatform)
	// 排序确定性
	assert.True(t, st.Members[0].TaskKey <= st.Members[1].TaskKey)
}

func TestDistributionGroup_DeleteUnbinds(t *testing.T) {
	svc, db := newDistTestService(t)
	ctx := context.Background()
	distSetupRepos(t, db, "src", []string{"x", "y"})
	res, err := svc.CreateDistributionGroup(ctx, CreateDistributionGroupRequest{
		Name: "g2", SourceRepoKey: "src",
		Targets: []model.DistributionTargetSpec{
			{TargetRepoKey: "x", Enabled: true},
			{TargetRepoKey: "y", Enabled: true},
		},
	})
	require.NoError(t, err)

	unbound, err := svc.DeleteDistributionGroup(ctx, "g2")
	require.NoError(t, err)
	assert.Equal(t, int64(2), unbound, "成员任务解绑保留(#54 验收:不破坏既有习惯)")

	// 成员任务仍在(未删)
	for _, m := range res.Members {
		task, gerr := svc.tasks.FindTaskByKey(m.Key)
		require.NoError(t, gerr)
		require.NotNil(t, task, "成员任务必须保留")
		assert.Equal(t, uint(0), task.DistributionGroupID, "已解绑")
	}

	// 组已删
	_, err = svc.GetDistributionGroupStatus(ctx, "g2")
	require.Error(t, err)
}

func TestDistributionGroup_AddTargetIncremental(t *testing.T) {
	svc, db := newDistTestService(t)
	ctx := context.Background()
	distSetupRepos(t, db, "src", []string{"t1", "t2"})
	_, err := svc.CreateDistributionGroup(ctx, CreateDistributionGroupRequest{
		Name: "g3", SourceRepoKey: "src",
		Targets: []model.DistributionTargetSpec{{TargetRepoKey: "t1", Enabled: true}},
	})
	require.NoError(t, err)

	member, err := svc.AddDistributionTarget(ctx, "g3", model.DistributionTargetSpec{TargetRepoKey: "t2", Enabled: true})
	require.NoError(t, err)
	require.NotNil(t, member)
	assert.Equal(t, "t2", member.TargetRepoKey)

	// 重复目标拒绝
	_, err = svc.AddDistributionTarget(ctx, "g3", model.DistributionTargetSpec{TargetRepoKey: "t2", Enabled: true})
	require.Error(t, err)
}

func TestDistributionGroup_CreateRollsBackOnError(t *testing.T) {
	svc, db := newDistTestService(t)
	ctx := context.Background()
	distSetupRepos(t, db, "src", []string{"ok1"})
	_, err := svc.CreateDistributionGroup(ctx, CreateDistributionGroupRequest{
		Name: "g4", SourceRepoKey: "src",
		Targets: []model.DistributionTargetSpec{
			{TargetRepoKey: "ok1", Enabled: true},
			{TargetRepoKey: "missing-repo", Enabled: true}, // 第二个失败
		},
	})
	require.Error(t, err)

	// 整体回滚:组不存在、第一个成员也已删
	sums, lerr := svc.ListDistributionGroups(ctx)
	require.NoError(t, lerr)
	assert.Empty(t, sums, "半成品组不得存在")
}
