package service

import (
	"context"
	"testing"
	"time"

	"github.com/oekit/pkg/errors"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/migration"
	"github.com/yi-nology/git-ferry-core/model"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
)

func seedMigrationPlatforms(t *testing.T, svc *Service) (*model.Platform, *model.Platform, *model.Repo) {
	t.Helper()
	src := &model.Platform{Key: "src-gl", Name: "src", Type: model.PlatformTypeGitLab,
		InstanceURL: "old.gitlab.example", APIURL: "https://old.gitlab.example/api/v4"}
	tgt := &model.Platform{Key: "tgt-gl", Name: "tgt", Type: model.PlatformTypeGitLab,
		InstanceURL: "new.gitlab.example", APIURL: "https://new.gitlab.example/api/v4"}
	require.NoError(t, svc.db.Create(src).Error)
	require.NoError(t, svc.db.Create(tgt).Error)
	repo := &model.Repo{Key: "src/app", ProjectID: 1, Name: "app", PlatformID: src.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "src-group", PlatformRepo: "app"}
	require.NoError(t, svc.db.Create(repo).Error)
	return src, tgt, repo
}

func TestCreateMigrationCampaignAndAddRepo(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, repo := seedMigrationPlatforms(t, svc)

	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m1", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
		CallbackURL: "https://ferry.example/api/webhook/receive/{repo_key}",
	})
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhasePrepare, c.Phase)
	require.NotEmpty(t, c.Key)

	_, err = svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		Name: "same-instance", SourcePlatformID: src.ID, TargetPlatformID: src.ID,
	})
	require.Error(t, err, "source and target must be different platforms")

	mr, err := svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: repo.Key, TargetOwner: "dst-group", TargetName: "app",
	})
	require.NoError(t, err)
	require.Equal(t, model.MigrationRepoStatePending, mr.State)
	require.Equal(t, "dst-group", mr.TargetOwner)

	_, err = svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: repo.Key, TargetOwner: "dst-group", TargetName: "app",
	})
	require.Error(t, err, "duplicate source repo in same campaign must be rejected")

	upd, err := svc.UpdateMigrationCampaign(ctx, c.ID, &model.UpdateMigrationCampaignRequest{Name: "renamed"})
	require.NoError(t, err)
	require.Equal(t, "renamed", upd.Name)
}

func TestCreateMigrationCampaign_RejectsNonGitLab(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	gh1 := &model.Platform{Key: "gh1", Name: "gh1", Type: model.PlatformTypeGitHub,
		InstanceURL: "github.com", APIURL: "https://api.github.com"}
	gh2 := &model.Platform{Key: "gh2", Name: "gh2", Type: model.PlatformTypeGitHub,
		InstanceURL: "ghe.example.com", APIURL: "https://ghe.example.com/api/v3"}
	require.NoError(t, svc.db.Create(gh1).Error)
	require.NoError(t, svc.db.Create(gh2).Error)
	_, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		Name: "bad", SourcePlatformID: gh1.ID, TargetPlatformID: gh2.ID,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "GitLab -> GitLab")
}

func TestCreateMigrationCampaign_RejectsSameGitLabInstance(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	p1 := &model.Platform{Key: "gl-1", Name: "gl-1", Type: model.PlatformTypeGitLab,
		InstanceURL: "gitlab.example", APIURL: "https://gitlab.example/api/v4"}
	p2 := &model.Platform{Key: "gl-2", Name: "gl-2", Type: model.PlatformTypeGitLab,
		InstanceURL: "gitlab.example", APIURL: "https://gitlab.example/api/v4"}
	require.NoError(t, svc.db.Create(p1).Error)
	require.NoError(t, svc.db.Create(p2).Error)
	require.NotEqual(t, p1.ID, p2.ID)

	_, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		Name: "same-instance", SourcePlatformID: p1.ID, TargetPlatformID: p2.ID,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "same GitLab instance")
	require.Equal(t, ErrorClassValidation, Classify(err))
}

func TestCreateMigrationCampaign_RejectsUnsupportedSeedStrategy(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)

	_, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		Name: "bad-seed", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
		SeedStrategy: "gitlab_native_import",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "seed_strategy")
	require.Contains(t, err.Error(), "gitlab_native_import")
}

func TestAddMigrationRepo_RejectsNonPreparePhase(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, repo := seedMigrationPlatforms(t, svc)
	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m1", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
	})
	require.NoError(t, err)
	require.NoError(t, svc.setCampaignPhase(ctx, c, model.MigrationPhaseDualWrite))

	_, err = svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: repo.Key, TargetOwner: "dst-group", TargetName: "app",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "phase=prepare")
}

func TestAddMigrationRepo_RejectsRepoFromOtherPlatform(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	other := &model.Platform{Key: "other-gl", Name: "other", Type: model.PlatformTypeGitLab,
		InstanceURL: "other.gitlab.example", APIURL: "https://other.gitlab.example/api/v4"}
	require.NoError(t, svc.db.Create(other).Error)
	foreign := &model.Repo{Key: "other/thing", ProjectID: 1, Name: "thing", PlatformID: other.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "other", PlatformRepo: "thing"}
	require.NoError(t, svc.db.Create(foreign).Error)

	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m1", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
	})
	require.NoError(t, err)

	_, err = svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: foreign.Key, TargetOwner: "dst-group", TargetName: "thing",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "campaign source platform")
}

func TestSetCampaignPhase(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m1", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
	})
	require.NoError(t, err)
	require.Nil(t, c.StartedAt)

	// 非法转换:prepare -> verifying 被拒绝,内存/DB 状态不变。
	require.Error(t, svc.setCampaignPhase(ctx, c, model.MigrationPhaseVerifying))
	require.Equal(t, model.MigrationPhasePrepare, c.Phase)
	reloaded, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhasePrepare, reloaded.Phase)

	// 合法转换:prepare -> dual_write 设置 StartedAt 并落库。
	require.NoError(t, svc.setCampaignPhase(ctx, c, model.MigrationPhaseDualWrite))
	require.Equal(t, model.MigrationPhaseDualWrite, c.Phase)
	require.NotNil(t, c.StartedAt)
	started := *c.StartedAt
	reloaded, err = svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseDualWrite, reloaded.Phase)
	require.NotNil(t, reloaded.StartedAt)

	// 同态幂等:不报错、不覆盖 StartedAt。
	require.NoError(t, svc.setCampaignPhase(ctx, c, model.MigrationPhaseDualWrite))
	require.Equal(t, started, *c.StartedAt)

	// 合法链路到 completed:设置 CompletedAt。
	require.NoError(t, svc.setCampaignPhase(ctx, c, model.MigrationPhaseVerifying))
	require.NoError(t, svc.setCampaignPhase(ctx, c, model.MigrationPhaseCutover))
	require.NoError(t, svc.setCampaignPhase(ctx, c, model.MigrationPhaseCompleted))
	require.Equal(t, model.MigrationPhaseCompleted, c.Phase)
	require.NotNil(t, c.CompletedAt)
	reloaded, err = svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseCompleted, reloaded.Phase)
	require.NotNil(t, reloaded.CompletedAt)
}

func TestMigrationRunStartAndFinish(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()

	run, err := svc.startMigrationRun(ctx, 7, 3, model.MigrationRunKindSeedGit, "manual", "seeding")
	require.NoError(t, err)
	require.NotZero(t, run.ID)
	require.Equal(t, model.MigrationRunStatusRunning, run.Status)
	require.NotNil(t, run.StartedAt)

	svc.finishMigrationRun(ctx, run, model.MigrationRunStatusSuccess, "done", nil)
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
	require.Equal(t, "done", run.Summary)
	require.NotNil(t, run.FinishedAt)
	require.Empty(t, run.Error)
	require.GreaterOrEqual(t, run.DurationMs, int64(0))

	failed, err := svc.startMigrationRun(ctx, 7, 3, model.MigrationRunKindVerify, "manual", "verify")
	require.NoError(t, err)
	require.Equal(t, model.MigrationRunStatusRunning, failed.Status)
	require.NotNil(t, failed.StartedAt)
	svc.finishMigrationRun(ctx, failed, model.MigrationRunStatusFailed, "", errors.New("boom"))
	require.Equal(t, model.MigrationRunStatusFailed, failed.Status)
	require.Equal(t, "verify", failed.Summary)
	require.Equal(t, "boom", failed.Error)
	require.NotNil(t, failed.FinishedAt)
	require.GreaterOrEqual(t, failed.DurationMs, int64(0))

	runs, total, err := svc.ListMigrationRuns(ctx, 7, 3, 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, runs, 2)
	require.Equal(t, model.MigrationRunStatusFailed, runs[0].Status)
	require.Equal(t, "boom", runs[0].Error)
	require.Equal(t, model.MigrationRunStatusSuccess, runs[1].Status)
}

func TestWaitTaskRunSuccess_TerminalFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
	}{
		{name: "partial", status: model.StatusPartial},
		{name: "unknown", status: model.StatusUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _ := newMigrationTestService(t)
			taskKey := "mig-task-" + tc.name
			require.NoError(t, svc.db.Create(&model.SyncRun{
				TaskKey: taskKey, TriggerSource: "manual", Status: tc.status,
				ErrorMessage: "push result undetermined",
			}).Error)

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			start := time.Now()
			err := svc.waitTaskRunSuccess(ctx, taskKey, 0)
			require.Error(t, err)
			require.NotErrorIs(t, err, context.DeadlineExceeded)
			require.Contains(t, err.Error(), tc.status)
			require.Contains(t, err.Error(), "push result undetermined")
			require.Less(t, time.Since(start), time.Second)
		})
	}
}

func TestWaitTaskRunSuccess_Success(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	taskKey := "mig-task-ok"
	require.NoError(t, svc.db.Create(&model.SyncRun{
		TaskKey: taskKey, TriggerSource: "manual", Status: model.StatusSuccess,
	}).Error)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	require.NoError(t, svc.waitTaskRunSuccess(ctx, taskKey, 0))
	require.Less(t, time.Since(start), time.Second)
}

func createMigrationCampaignWithRepo(t *testing.T, svc *Service, srcID, tgtID uint) *model.MigrationCampaign {
	t.Helper()
	ctx := context.Background()
	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m1", SourcePlatformID: srcID, TargetPlatformID: tgtID,
		CallbackURL: "https://ferry.example/api/webhook/receive/{repo_key}",
	})
	require.NoError(t, err)
	_, err = svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: "src/app", TargetOwner: "dst-group", TargetName: "app",
	})
	require.NoError(t, err)
	return c
}

func TestPrepareMigration_SeedsGitAndWiresWebhook(t *testing.T) {
	svc, fp, fg := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
	}
	fp.created = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
	}
	fp.branchesByPath["dst-group/app"] = nil
	c := createMigrationCampaignWithRepo(t, svc, src.ID, tgt.ID)

	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "report: %+v", rep)

	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseDualWrite, got.Phase)

	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	mr := mrs[0]
	require.Equal(t, model.MigrationPhaseDualWrite, mr.State)
	require.NotEmpty(t, mr.SyncTaskKey)
	require.NotEmpty(t, mr.TargetRepoKey)
	require.EqualValues(t, 77, mr.SourceWebhookID)
	require.Equal(t, []string{mr.SyncTaskKey}, fg.ran)

	task, err := svc.GetTask(ctx, mr.SyncTaskKey)
	require.NoError(t, err)
	require.LessOrEqual(t, len(task.Name), 100, "task name must fit varchar(100)")
	require.Equal(t, "*", task.SourceBranch)
	require.Equal(t, "all", task.SyncMode)
	require.True(t, task.GitTags)
	require.True(t, task.GitPushPrune)
	require.True(t, task.Submodules)
	require.True(t, task.GitForce)
	require.Equal(t, "allow", task.ForcePushPolicy)
	require.Equal(t, "*/10 * * * *", task.Cron)

	rules, err := svc.ListRules(ctx, "src/app")
	require.NoError(t, err)
	require.Len(t, rules, 1)
	require.Equal(t, "push,branch.*,tag.*", rules[0].EventType)
	require.Equal(t, []string{mr.SyncTaskKey}, rules[0].GetTaskKeys())

	// 目标 Repo 记录已建
	tgtRepo, err := svc.GetRepo(ctx, mr.TargetRepoKey)
	require.NoError(t, err)
	require.Equal(t, tgt.ID, tgtRepo.PlatformID)
	require.Equal(t, "dst-group", tgtRepo.PlatformOwner)

	// 源仓 webhook 密钥已持久化(供入站验签),且与新建 webhook 使用同一密钥。
	srcRepo, err := svc.GetRepo(ctx, "src/app")
	require.NoError(t, err)
	require.NotEmpty(t, srcRepo.WebhookSecret)
	require.Equal(t, []string{srcRepo.WebhookSecret}, fp.webhookSecrets)
	// 目标仓默认分支已对齐为源仓默认分支。
	require.Equal(t, "main", fp.defaultBranches["dst-group/app"])

	// prepare 可重入(已完成仓库对直接跳过,不再重复建任务/规则)
	rep2, err := svc.PrepareMigration(ctx, c.ID)
	require.Error(t, err, "prepare after dual_write must be rejected by phase guard")
	require.Nil(t, rep2)
}

func TestCreateMigrationCampaign_RejectsInvalidMetadataTypes(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)

	cases := [][]string{
		{"bogus"},
		{model.MigrationMetadataIssueComment},
		{model.MigrationMetadataCRComment},
	}
	for _, types := range cases {
		_, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
			ProjectID: 1, Name: "bad-meta", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
			MetadataTypes: types, CallbackURL: "https://ferry.example/hook",
		})
		require.Error(t, err, "metadata types %v must be rejected", types)
		require.ErrorIs(t, err, ErrMigrationInvalid)
		require.Equal(t, ErrorClassValidation, Classify(err))
	}
}

func TestPrepareMigration_RejectsInvalidMetadataTypes(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{Owner: "src-group", Name: "app", DefaultBranch: "main"}
	c := createMigrationCampaignWithRepo(t, svc, src.ID, tgt.ID)

	// 模拟活动策略被写成非法元数据类型(旧数据/手工改库):Prepare 必须按参数校验错误拒绝。
	policy, err := model.ParseMigrationPolicy(c.Policy)
	require.NoError(t, err)
	policy.MetadataTypes = []string{"bogus"}
	raw, err := policy.Marshal()
	require.NoError(t, err)
	require.NoError(t, svc.migrationCampaigns.UpdateFields(ctx, c.ID, map[string]any{"policy": raw}))

	_, err = svc.PrepareMigration(ctx, c.ID)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrMigrationInvalid)
	require.Equal(t, ErrorClassValidation, Classify(err))
	require.Contains(t, err.Error(), "bogus")
	require.Empty(t, fp.webhooks, "invalid metadata types must fail before wiring")
	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhasePrepare, got.Phase)
}

func TestPrepareMigration_RejectsNonEmptyTarget(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{Owner: "src-group", Name: "app", DefaultBranch: "main"}
	fp.created = &sdkmodel.PlatformRepo{Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git"}
	fp.branchesByPath["dst-group/app"] = []*sdkmodel.PlatformBranch{{Name: "main"}}
	c := createMigrationCampaignWithRepo(t, svc, src.ID, tgt.ID)

	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.False(t, rep.Passed)
	require.Contains(t, rep.Repos[0].Error, "not empty")
	got, _ := svc.GetMigrationCampaign(ctx, c.ID)
	require.Equal(t, model.MigrationPhasePrepare, got.Phase)

	// 重试仍须被空仓闸门拒绝:target_repo_key 已持久化不得绕过校验,
	// 且失败路径不得创建任务/webhook/规则。
	rep2, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.False(t, rep2.Passed)
	require.Contains(t, rep2.Repos[0].Error, "not empty")
	_, total, err := svc.ListTasks(ctx, "", 0, 10)
	require.NoError(t, err)
	require.Zero(t, total, "rejected prepare must not create sync task")
	require.Empty(t, fp.webhooks, "rejected prepare must not create source webhook")
	rules, err := svc.ListRules(ctx, "src/app")
	require.NoError(t, err)
	require.Empty(t, rules, "rejected prepare must not create webhook rule")
	got, _ = svc.GetMigrationCampaign(ctx, c.ID)
	require.Equal(t, model.MigrationPhasePrepare, got.Phase)
}

// errMigrationGitSyncer 给 fakeMigrationGitSyncer 注入可切换的种子执行错误。
type errMigrationGitSyncer struct {
	*fakeMigrationGitSyncer
	err error
}

func (e *errMigrationGitSyncer) RunAndWait(ctx context.Context, taskKey string) error {
	if e.err != nil {
		return e.err
	}
	return e.fakeMigrationGitSyncer.RunAndWait(ctx, taskKey)
}

func TestPrepareMigration_PartialSeedFailureIsRetryable(t *testing.T) {
	svc, fp, fg := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
	}
	fp.created = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
	}
	fp.branchesByPath["dst-group/app"] = nil
	c := createMigrationCampaignWithRepo(t, svc, src.ID, tgt.ID)

	syncer := &errMigrationGitSyncer{fakeMigrationGitSyncer: fg, err: errors.New("push interrupted")}
	svc.migGit = syncer

	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.False(t, rep.Passed)
	require.Contains(t, rep.Repos[0].Error, "push interrupted")
	require.NotEmpty(t, rep.Repos[0].TargetRepoKey, "failure report must carry persisted target repo key")

	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	mr := mrs[0]
	require.Equal(t, model.MigrationPhaseFailed, mr.State)
	require.NotEmpty(t, mr.TargetRepoKey, "target_repo_key must be persisted before seed")
	require.NotEmpty(t, mr.SyncTaskKey, "sync_task_key must be persisted before seed")
	require.EqualValues(t, 77, mr.SourceWebhookID, "source_webhook_id must be persisted before seed")
	require.Len(t, fp.webhooks, 1, "first attempt creates exactly one webhook")
	srcRepo, err := svc.GetRepo(ctx, "src/app")
	require.NoError(t, err)
	require.NotEmpty(t, srcRepo.WebhookSecret)
	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhasePrepare, got.Phase)

	// 模拟部分种子已写入目标仓(目标分支非空):重试应跳过空仓闸门并收敛。
	fp.branchesByPath["dst-group/app"] = []*sdkmodel.PlatformBranch{{Name: "main"}}
	syncer.err = nil
	rep2, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep2.Passed, "report: %+v", rep2)

	mrs, err = svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	mr2 := mrs[0]
	require.Equal(t, model.MigrationPhaseDualWrite, mr2.State)
	require.Equal(t, mr.SyncTaskKey, mr2.SyncTaskKey, "retry must reuse same sync task")
	require.EqualValues(t, 77, mr2.SourceWebhookID, "retry must reuse same source webhook")
	require.Len(t, fp.webhooks, 1, "retry must not create a second source webhook")
	require.Equal(t, []string{mr.SyncTaskKey}, fg.ran)

	_, total, err := svc.ListTasks(ctx, "", 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), total, "retry must not create a duplicate sync task")
	rules, err := svc.ListRules(ctx, "src/app")
	require.NoError(t, err)
	require.Len(t, rules, 1, "retry must not create a duplicate webhook rule")
	require.Equal(t, []string{mr.SyncTaskKey}, rules[0].GetTaskKeys())

	got, err = svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseDualWrite, got.Phase)
}

func TestPrepareMigration_ReusesExistingTargetRepoOnCreateConflict(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
	}
	// 目标平台仓已存在:CreateRepo 失败(无 created 夹具),CheckRepo 探测命中后复用。
	fp.repoByPath["dst-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
	}
	c := createMigrationCampaignWithRepo(t, svc, src.ID, tgt.ID)

	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "report: %+v", rep)

	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	tgtRepo, err := svc.GetRepo(ctx, mrs[0].TargetRepoKey)
	require.NoError(t, err)
	require.Equal(t, tgt.ID, tgtRepo.PlatformID)
	require.Equal(t, "dst-group", tgtRepo.PlatformOwner)
	require.Equal(t, "app", tgtRepo.PlatformRepo)
	require.Equal(t, "https://new.gitlab.example/dst-group/app.git", tgtRepo.CloneURL)
}

func setupReadyForVerify(t *testing.T) (*Service, *fakeMigrationPlatform, *fakeMigrationGitSyncer, *model.MigrationCampaign) {
	t.Helper()
	svc, fp, fg := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
	}
	fp.created = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
	}
	fp.branchesByPath["dst-group/app"] = nil
	refs := migration.RefSnapshot{
		DefaultBranch: "main",
		Branches:      map[string]string{"main": "aaa", "dev": "bbb"},
		Tags:          map[string]string{"v1.0.0": "ccc"},
	}
	fp.refsByPath["src-group/app"] = refs
	fp.refsByPath["dst-group/app"] = refs
	c := createMigrationCampaignWithRepo(t, svc, src.ID, tgt.ID)
	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed)
	return svc, fp, fg, c
}

func TestVerifyAndCutoverMigration_Success(t *testing.T) {
	svc, fp, fg, c := setupReadyForVerify(t)
	ctx := context.Background()

	parity, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, parity.Passed, "blocking: %v", parity.Blocking)

	got, _ := svc.GetMigrationCampaign(ctx, c.ID)
	require.Equal(t, model.MigrationPhaseVerifying, got.Phase)

	cut, err := svc.CutoverMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, cut.Completed, "cutover report: %+v", cut)
	require.Equal(t, []string{"src-group/app"}, fp.archived)
	require.Equal(t, []int64{77}, fp.deletedWebhooks)
	require.Len(t, fg.ran, 2, "seed + final sync")
	require.Len(t, fg.disabled, 1)
	rules, err := svc.ListRules(ctx, "src/app")
	require.NoError(t, err)
	require.Empty(t, rules, "migration webhook rule must be deleted on cutover cleanup")

	got, _ = svc.GetMigrationCampaign(ctx, c.ID)
	require.Equal(t, model.MigrationPhaseCompleted, got.Phase)
	mrs, _ := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.Len(t, mrs, 1)
	require.Equal(t, model.MigrationPhaseCompleted, mrs[0].State)
	require.True(t, mrs[0].TargetWritable)
	require.NotNil(t, mrs[0].SourceFrozenAt)
}

func TestVerifyMigration_FailsOnDivergentRefs(t *testing.T) {
	svc, fp, _, c := setupReadyForVerify(t)
	ctx := context.Background()
	fp.refsByPath["dst-group/app"] = migration.RefSnapshot{
		DefaultBranch: "main",
		Branches:      map[string]string{"main": "different"},
		Tags:          map[string]string{},
	}
	parity, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	require.False(t, parity.Passed)
	require.NotEmpty(t, parity.Blocking)
	got, _ := svc.GetMigrationCampaign(ctx, c.ID)
	require.Equal(t, model.MigrationPhaseDualWrite, got.Phase)
}

func TestCutoverMigration_RollsBackWhenFinalParityFails(t *testing.T) {
	svc, fp, _, c := setupReadyForVerify(t)
	ctx := context.Background()
	parity, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, parity.Passed)

	// verifying 通过后目标侧发生漂移:冻结后的最终门禁必须抓到并回滚。
	fp.refsByPath["dst-group/app"] = migration.RefSnapshot{
		DefaultBranch: "main",
		Branches:      map[string]string{"main": "aaa"},
		Tags:          map[string]string{"v1.0.0": "ccc"},
	}
	cut, err := svc.CutoverMigration(ctx, c.ID)
	require.NoError(t, err)
	require.False(t, cut.Completed)
	require.Equal(t, []string{"src-group/app"}, fp.archived)
	require.Equal(t, []string{"src-group/app"}, fp.unarchived, "source must be unarchived on rollback")
	require.Empty(t, fp.deletedWebhooks, "webhook must remain for resumed dual-write")

	got, _ := svc.GetMigrationCampaign(ctx, c.ID)
	require.Equal(t, model.MigrationPhaseDualWrite, got.Phase)
	mrs, _ := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.Len(t, mrs, 1)
	require.False(t, mrs[0].TargetWritable)
	require.Nil(t, mrs[0].SourceFrozenAt)
}

func TestCutoverMigration_AbortsWhenArchiveFails(t *testing.T) {
	svc, fp, fg, c := setupReadyForVerify(t)
	ctx := context.Background()
	_, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	fp.archiveErr = errors.New("archive denied")
	beforeRuns := len(fg.ran)

	cut, err := svc.CutoverMigration(ctx, c.ID)
	require.NoError(t, err)
	require.False(t, cut.Completed)
	require.Empty(t, fp.unarchived, "nothing archived, nothing to unarchive")
	require.Len(t, fg.ran, beforeRuns, "final sync must not run when freeze fails")
	got, _ := svc.GetMigrationCampaign(ctx, c.ID)
	require.Equal(t, model.MigrationPhaseVerifying, got.Phase, "archive failure leaves source untouched so campaign stays verifying")
}

func setupTwoRepoReadyForVerify(t *testing.T) (*Service, *fakeMigrationPlatform, *fakeMigrationGitSyncer, *model.MigrationCampaign) {
	t.Helper()
	svc, fp, fg := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	require.NoError(t, svc.db.Create(&model.Repo{
		Key: "src/app2", ProjectID: 1, Name: "app2", PlatformID: src.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "src-group", PlatformRepo: "app2",
	}).Error)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
	}
	fp.repoByPath["src-group/app2"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app2", CloneURL: "https://old.gitlab.example/src-group/app2.git", DefaultBranch: "main",
	}
	fp.createdByPath["dst-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
	}
	fp.createdByPath["dst-group/app2"] = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "app2", CloneURL: "https://new.gitlab.example/dst-group/app2.git", DefaultBranch: "main",
	}
	fp.branchesByPath["dst-group/app"] = nil
	fp.branchesByPath["dst-group/app2"] = nil
	refs := migration.RefSnapshot{
		DefaultBranch: "main",
		Branches:      map[string]string{"main": "aaa", "dev": "bbb"},
		Tags:          map[string]string{"v1.0.0": "ccc"},
	}
	fp.refsByPath["src-group/app"] = refs
	fp.refsByPath["dst-group/app"] = refs
	fp.refsByPath["src-group/app2"] = refs
	fp.refsByPath["dst-group/app2"] = refs
	c := createMigrationCampaignWithRepo(t, svc, src.ID, tgt.ID)
	_, err := svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: "src/app2", TargetOwner: "dst-group", TargetName: "app2",
	})
	require.NoError(t, err)
	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "report: %+v", rep)
	return svc, fp, fg, c
}

func latestMigrationRunByKind(t *testing.T, svc *Service, campaignID uint, kind string) *model.MigrationRun {
	t.Helper()
	runs, _, err := svc.ListMigrationRuns(context.Background(), campaignID, 0, 0, 100)
	require.NoError(t, err)
	for _, r := range runs {
		if r.Kind == kind {
			return r
		}
	}
	return nil
}

func TestCutoverMigration_MultiRepoRollbackAcrossRepos(t *testing.T) {
	svc, fp, fg, c := setupTwoRepoReadyForVerify(t)
	ctx := context.Background()
	parity, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, parity.Passed, "blocking: %v", parity.Blocking)

	// 仓库 A 通过并启用目标;仓库 B 最终门禁失败 → 必须回滚 A 的冻结与 target_writable。
	fp.refsByPath["dst-group/app2"] = migration.RefSnapshot{
		DefaultBranch: "main",
		Branches:      map[string]string{"main": "aaa"},
		Tags:          map[string]string{"v1.0.0": "ccc"},
	}
	cut, err := svc.CutoverMigration(ctx, c.ID)
	require.NoError(t, err)
	require.False(t, cut.Completed)
	require.Equal(t, []string{"src-group/app", "src-group/app2"}, fp.archived)
	require.Equal(t, []string{"src-group/app", "src-group/app2"}, fp.unarchived)
	require.Empty(t, fp.deletedWebhooks)
	require.Empty(t, fg.disabled)

	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseDualWrite, got.Phase)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 2)
	for _, mr := range mrs {
		require.Equal(t, model.MigrationPhaseDualWrite, mr.State)
		require.False(t, mr.TargetWritable)
		require.Nil(t, mr.SourceFrozenAt)
	}
}

func TestCutoverMigration_MultiRepoArchiveFailureRollsBackFrozen(t *testing.T) {
	svc, fp, fg, c := setupTwoRepoReadyForVerify(t)
	ctx := context.Background()
	parity, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, parity.Passed, "blocking: %v", parity.Blocking)

	fp.archiveErrByPath["src-group/app2"] = errors.New("archive denied")
	cut, err := svc.CutoverMigration(ctx, c.ID)
	require.NoError(t, err)
	require.False(t, cut.Completed)
	require.Equal(t, []string{"src-group/app"}, fp.archived)
	require.Equal(t, []string{"src-group/app"}, fp.unarchived)
	require.Empty(t, fp.deletedWebhooks)
	require.Empty(t, fg.disabled)

	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseVerifying, got.Phase)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 2)
	require.Equal(t, model.MigrationPhaseDualWrite, mrs[0].State, "earlier frozen repo rolled back")
	require.Nil(t, mrs[0].SourceFrozenAt)
	require.False(t, mrs[0].TargetWritable)
	require.Equal(t, model.MigrationPhaseVerifying, mrs[1].State, "failed-to-archive repo untouched")
	require.Nil(t, mrs[1].SourceFrozenAt)
	require.False(t, mrs[1].TargetWritable)
}

func TestRollbackMigration_FromVerifying(t *testing.T) {
	svc, fp, fg, c := setupReadyForVerify(t)
	ctx := context.Background()
	parity, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, parity.Passed)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	frozenAt := time.Now()
	require.NoError(t, svc.migrationRepos.UpdateFields(ctx, mrs[0].ID, map[string]any{
		"source_frozen_at": &frozenAt, "target_writable": true,
	}))

	require.NoError(t, svc.RollbackMigration(ctx, c.ID, "operator abort"))
	require.Equal(t, []string{"src-group/app"}, fp.unarchived)
	require.Equal(t, []string{mrs[0].SyncTaskKey}, fg.disabled)
	require.Equal(t, []int64{77}, fp.deletedWebhooks, "rollback must delete migration webhook")
	rules, err := svc.ListRules(ctx, "src/app")
	require.NoError(t, err)
	require.Empty(t, rules, "rollback must delete migration webhook rule")

	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseRolledBack, got.Phase)
	mrs, err = svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.Equal(t, model.MigrationPhaseRolledBack, mrs[0].State)
	require.Nil(t, mrs[0].SourceFrozenAt)
	require.False(t, mrs[0].TargetWritable)
	require.Equal(t, "operator abort", mrs[0].LastError)

	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindRollback)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
	require.NotNil(t, run.FinishedAt, "rollback run must be finished")
}

func TestRollbackMigration_FromFailed(t *testing.T) {
	svc, _, _, c := setupReadyForVerify(t)
	ctx := context.Background()
	require.NoError(t, svc.migrationCampaigns.UpdateFields(ctx, c.ID, map[string]any{"phase": model.MigrationPhaseFailed}))

	require.NoError(t, svc.RollbackMigration(ctx, c.ID, "after failure"))
	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseRolledBack, got.Phase)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.Equal(t, model.MigrationPhaseRolledBack, mrs[0].State)
	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindRollback)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
	require.NotNil(t, run.FinishedAt)
}

func TestRollbackMigration_UnarchiveFailure(t *testing.T) {
	svc, fp, fg, c := setupReadyForVerify(t)
	ctx := context.Background()
	parity, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, parity.Passed)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	frozenAt := time.Now()
	require.NoError(t, svc.migrationRepos.UpdateFields(ctx, mrs[0].ID, map[string]any{
		"source_frozen_at": &frozenAt, "target_writable": true,
	}))
	fp.unarchiveErr = errors.New("unarchive denied")

	err = svc.RollbackMigration(ctx, c.ID, "abort")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unarchive denied")
	require.Empty(t, fp.unarchived)
	require.Empty(t, fg.disabled, "task must not be disabled when unarchive fails")

	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseFailed, got.Phase)
	mrs, err = svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.NotEqual(t, model.MigrationPhaseRolledBack, mrs[0].State)
	require.NotNil(t, mrs[0].SourceFrozenAt, "source_frozen_at must be preserved on unarchive failure")
	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindRollback)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusFailed, run.Status)
	require.NotNil(t, run.FinishedAt)
	require.Contains(t, run.Error, "unarchive denied")
}

func TestRollbackMigration_RejectsTerminalPhase(t *testing.T) {
	svc, fp, fg, c := setupReadyForVerify(t)
	ctx := context.Background()
	require.NoError(t, svc.migrationCampaigns.UpdateFields(ctx, c.ID, map[string]any{"phase": model.MigrationPhaseCompleted}))

	err := svc.RollbackMigration(ctx, c.ID, "too late")
	require.Error(t, err)
	require.Empty(t, fp.unarchived)
	require.Empty(t, fg.disabled)
	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseCompleted, got.Phase)
	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindRollback)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusFailed, run.Status)
	require.NotNil(t, run.FinishedAt)
}

func TestListMigrationReposAndGetMigrationRepo(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, repo := seedMigrationPlatforms(t, svc)

	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m-list-repos", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
	})
	require.NoError(t, err)
	mr, err := svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: repo.Key, TargetOwner: "dst-group", TargetName: "app",
	})
	require.NoError(t, err)

	repos, err := svc.ListMigrationRepos(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, repos, 1)
	require.Equal(t, mr.ID, repos[0].ID)
	require.Equal(t, repo.Key, repos[0].SourceRepoKey)
	require.Equal(t, "dst-group", repos[0].TargetOwner)

	got, err := svc.GetMigrationRepo(ctx, mr.ID)
	require.NoError(t, err)
	require.Equal(t, mr.ID, got.ID)
	require.Equal(t, c.ID, got.CampaignID)

	_, err = svc.ListMigrationRepos(ctx, 999999)
	require.ErrorIs(t, err, ErrMigrationNotFound, "unknown campaign must map to ErrMigrationNotFound")

	_, err = svc.GetMigrationRepo(ctx, 999999)
	require.ErrorIs(t, err, ErrMigrationNotFound, "unknown repo must map to ErrMigrationNotFound")
}
