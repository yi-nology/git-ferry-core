package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/oekit/pkg/errors"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/model"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
)

func withFastMigrationPolls(t *testing.T) {
	t.Helper()
	oldPoll := migrationTaskPollInterval
	oldMin := migrationTaskRetryMin
	oldMax := migrationTaskRetryMax
	migrationTaskPollInterval = 10 * time.Millisecond
	migrationTaskRetryMin = time.Millisecond
	migrationTaskRetryMax = 5 * time.Millisecond
	t.Cleanup(func() {
		migrationTaskPollInterval = oldPoll
		migrationTaskRetryMin = oldMin
		migrationTaskRetryMax = oldMax
	})
}

func TestAddMigrationRepo_RejectsRepoFromOtherProject(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m1", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
		CallbackURL: "https://ferry.example/hook",
	})
	require.NoError(t, err)

	foreign := &model.Repo{Key: "src/foreign", ProjectID: 2, Name: "foreign", PlatformID: src.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "src-group", PlatformRepo: "foreign"}
	require.NoError(t, svc.db.Create(foreign).Error)
	_, err = svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: foreign.Key, TargetOwner: "dst-group", TargetName: "foreign",
	})
	require.Error(t, err)
	require.Equal(t, ErrorClassValidation, Classify(err))
	require.Contains(t, err.Error(), "project")

	// 0→默认项目归一化后视为同项目,应允许。
	legacy := &model.Repo{Key: "src/legacy", ProjectID: 0, Name: "legacy", PlatformID: src.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "src-group", PlatformRepo: "legacy"}
	require.NoError(t, svc.db.Create(legacy).Error)
	cDefault, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 0, Name: "m-default", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
	})
	require.NoError(t, err)
	require.EqualValues(t, model.DefaultProjectID, cDefault.ProjectID)
	_, err = svc.AddMigrationRepo(ctx, cDefault.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: legacy.Key, TargetOwner: "dst-group", TargetName: "legacy",
	})
	require.NoError(t, err)
}

func TestPrepareMigration_RejectsRepoFromOtherProject(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	fp.repoByPath["src-group/foreign"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "foreign", CloneURL: "https://old.gitlab.example/src-group/foreign.git", DefaultBranch: "main",
	}
	foreign := &model.Repo{Key: "src/foreign", ProjectID: 2, Name: "foreign", PlatformID: src.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "src-group", PlatformRepo: "foreign"}
	require.NoError(t, svc.db.Create(foreign).Error)

	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m1", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
		CallbackURL: "https://ferry.example/hook",
	})
	require.NoError(t, err)
	// 绕过 AddMigrationRepo 校验直接落库,模拟遗留/被篡改数据。
	require.NoError(t, svc.migrationRepos.Create(ctx, &model.MigrationRepo{
		CampaignID: c.ID, SourceRepoKey: foreign.Key, TargetOwner: "dst-group", TargetName: "foreign",
		State: model.MigrationRepoStatePending,
	}))

	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.False(t, rep.Passed)
	require.Contains(t, rep.Repos[0].Error, "does not match campaign project")
	_, total, err := svc.ListTasks(ctx, "", 0, 10)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, fp.webhooks)
}

func TestPrepareMigration_ScopedTargetRepoReuse(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src := &model.Platform{Key: "src-gl", Name: "src", Type: model.PlatformTypeGitLab,
		InstanceURL: "old.gitlab.example", APIURL: "https://old.gitlab.example/api/v4"}
	tgt := &model.Platform{Key: "tgt-gl", Name: "tgt", Type: model.PlatformTypeGitLab,
		InstanceURL: "new.gitlab.example", APIURL: "https://new.gitlab.example/api/v4"}
	require.NoError(t, svc.db.Create(src).Error)
	require.NoError(t, svc.db.Create(tgt).Error)
	require.NoError(t, svc.db.Create(&model.Repo{Key: "src/app", ProjectID: 7, Name: "app", PlatformID: src.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "src-group", PlatformRepo: "app"}).Error)

	cloneURL := "https://new.gitlab.example/dst-group/app.git"
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
	}
	fp.created = &sdkmodel.PlatformRepo{Owner: "dst-group", Name: "app", CloneURL: cloneURL, DefaultBranch: "main"}
	fp.branchesByPath["dst-group/app"] = nil

	decoyWrongProject := &model.Repo{Key: "decoy/proj", ProjectID: 8, PlatformID: tgt.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "dst-group", PlatformRepo: "app", CloneURL: cloneURL}
	decoyWrongPlatform := &model.Repo{Key: "decoy/plat", ProjectID: 7, PlatformID: src.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "dst-group", PlatformRepo: "app", CloneURL: cloneURL}
	require.NoError(t, svc.db.Create(decoyWrongProject).Error)
	require.NoError(t, svc.db.Create(decoyWrongPlatform).Error)

	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 7, Name: "m7", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
		CallbackURL: "https://ferry.example/hook",
	})
	require.NoError(t, err)
	_, err = svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: "src/app", TargetOwner: "dst-group", TargetName: "app",
	})
	require.NoError(t, err)

	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "report: %+v", rep)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.NotEqual(t, decoyWrongProject.Key, mrs[0].TargetRepoKey)
	require.NotEqual(t, decoyWrongPlatform.Key, mrs[0].TargetRepoKey)
	tgtRepo, err := svc.GetRepo(ctx, mrs[0].TargetRepoKey)
	require.NoError(t, err)
	require.EqualValues(t, 7, tgtRepo.ProjectID)
	require.Equal(t, tgt.ID, tgtRepo.PlatformID)
}

func TestPrepareMigration_ReusesMatchingTargetRepo(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	cloneURL := "https://new.gitlab.example/dst-group/app.git"
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
	}
	fp.created = &sdkmodel.PlatformRepo{Owner: "dst-group", Name: "app", CloneURL: cloneURL, DefaultBranch: "main"}
	fp.branchesByPath["dst-group/app"] = nil
	existing := &model.Repo{Key: "existing/app", ProjectID: 1, PlatformID: tgt.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "dst-group", PlatformRepo: "app", CloneURL: cloneURL}
	require.NoError(t, svc.db.Create(existing).Error)
	c := createMigrationCampaignWithRepo(t, svc, src.ID, tgt.ID)

	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "report: %+v", rep)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.Equal(t, existing.Key, mrs[0].TargetRepoKey)
}

func TestSetCampaignPhase_CASConflict(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m1", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
	})
	require.NoError(t, err)
	// 模拟并发实例已把 DB 阶段推进到 dual_write;本地 c 仍停在 prepare。
	require.NoError(t, svc.migrationCampaigns.UpdateFields(ctx, c.ID, map[string]any{
		"phase": model.MigrationPhaseDualWrite,
	}))

	err = svc.setCampaignPhase(ctx, c, model.MigrationPhaseDualWrite)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrMigrationConflict)
	require.Equal(t, ErrorClassConflict, Classify(err))
	require.Equal(t, model.MigrationPhasePrepare, c.Phase, "CAS 失败不得改写内存阶段")
	require.Nil(t, c.StartedAt)

	reloaded, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseDualWrite, reloaded.Phase)
}

func TestUpdateMigrationCampaign_RejectsTerminalPhases(t *testing.T) {
	for _, phase := range []string{
		model.MigrationPhaseCompleted, model.MigrationPhaseRolledBack, model.MigrationPhaseFailed,
	} {
		t.Run(phase, func(t *testing.T) {
			svc, _, _ := newMigrationTestService(t)
			ctx := context.Background()
			src, tgt, _ := seedMigrationPlatforms(t, svc)
			c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
				ProjectID: 1, Name: "orig", Description: "orig-desc", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
			})
			require.NoError(t, err)
			require.NoError(t, svc.migrationCampaigns.UpdateFields(ctx, c.ID, map[string]any{
				"phase": phase, "name": "kept", "description": "kept-desc",
			}))

			_, err = svc.UpdateMigrationCampaign(ctx, c.ID, &model.UpdateMigrationCampaignRequest{
				Name: "new", Description: "new-desc",
			})
			require.Error(t, err)
			require.Equal(t, ErrorClassValidation, Classify(err))
			require.Contains(t, err.Error(), "terminal")

			reloaded, err := svc.GetMigrationCampaign(ctx, c.ID)
			require.NoError(t, err)
			require.Equal(t, "kept", reloaded.Name)
			require.Equal(t, "kept-desc", reloaded.Description)
			require.Equal(t, phase, reloaded.Phase)
		})
	}
}

func TestUpdateMigrationCampaign_WritesOnlyDisplayFields(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "orig", Description: "orig-desc", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
	})
	require.NoError(t, err)
	require.NoError(t, svc.migrationCampaigns.UpdateFields(ctx, c.ID, map[string]any{
		"phase": model.MigrationPhaseDualWrite, "policy": "sentinel-policy",
	}))

	updated, err := svc.UpdateMigrationCampaign(ctx, c.ID, &model.UpdateMigrationCampaignRequest{Name: "renamed"})
	require.NoError(t, err)
	require.Equal(t, "renamed", updated.Name)
	require.Empty(t, updated.Description, "空 description 语义保持:显式清空")

	reloaded, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, "renamed", reloaded.Name)
	require.Empty(t, reloaded.Description)
	require.Equal(t, model.MigrationPhaseDualWrite, reloaded.Phase)
	require.Equal(t, "sentinel-policy", reloaded.Policy)
}

func TestCutoverMigration_CancelledRequestStillRollsBack(t *testing.T) {
	svc, fp, fg, c := setupReadyForVerify(t)
	ctx := context.Background()
	_, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)

	reqCtx, cancel := context.WithCancel(context.Background())
	fg.runHook = func(string) error {
		cancel() // 模拟客户端断连/请求超时
		return errors.New("client disconnected")
	}
	cut, err := svc.CutoverMigration(reqCtx, c.ID)
	require.NoError(t, err)
	require.False(t, cut.Completed)
	require.Equal(t, []string{"src-group/app"}, fp.archived)
	require.Equal(t, []string{"src-group/app"}, fp.unarchived, "rollback compensation must run on detached ctx")

	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseDualWrite, got.Phase)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.Equal(t, model.MigrationPhaseDualWrite, mrs[0].State)
	require.Nil(t, mrs[0].SourceFrozenAt)
	require.False(t, mrs[0].TargetWritable)
	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindCutover)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusFailed, run.Status)
}

func TestRollbackMigration_CancelledRequestStillConverges(t *testing.T) {
	svc, fp, fg, c := setupReadyForVerify(t)
	ctx := context.Background()
	_, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	frozenAt := time.Now()
	require.NoError(t, svc.migrationRepos.UpdateFields(ctx, mrs[0].ID, map[string]any{
		"source_frozen_at": &frozenAt, "target_writable": true,
	}))

	reqCtx, cancel := context.WithCancel(context.Background())
	fp.unarchiveHook = func(string, string) { cancel() }
	require.NoError(t, svc.RollbackMigration(reqCtx, c.ID, "abort"))
	require.Equal(t, []string{"src-group/app"}, fp.unarchived)
	require.Equal(t, []int64{77}, fp.deletedWebhooks)
	require.Equal(t, []string{mrs[0].SyncTaskKey}, fg.disabled)
	rules, err := svc.ListRules(ctx, "src/app")
	require.NoError(t, err)
	require.Empty(t, rules)

	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseRolledBack, got.Phase)
	mrs, err = svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseRolledBack, mrs[0].State)
	require.Nil(t, mrs[0].SourceFrozenAt)
	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindRollback)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
}

func TestWaitTaskRunSuccess_WatermarkIgnoresPreExistingRuns(t *testing.T) {
	withFastMigrationPolls(t)
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	taskKey := "mig-wm"
	preSuccess := &model.SyncRun{TaskKey: taskKey, TriggerSource: "manual", Status: model.StatusSuccess}
	require.NoError(t, svc.db.Create(preSuccess).Error)
	preFailed := &model.SyncRun{TaskKey: taskKey, TriggerSource: "manual", Status: model.StatusFailed, ErrorMessage: "old failure"}
	require.NoError(t, svc.db.Create(preFailed).Error)
	baseID := preFailed.ID

	timeoutCtx, cancel := context.WithTimeout(ctx, 120*time.Millisecond)
	defer cancel()
	err := svc.waitTaskRunSuccess(timeoutCtx, taskKey, baseID)
	require.ErrorIs(t, err, context.DeadlineExceeded, "pre-existing runs must not satisfy the watermark")

	waitCtx, waitCancel := context.WithTimeout(ctx, 2*time.Second)
	defer waitCancel()
	go func() {
		time.Sleep(20 * time.Millisecond)
		_ = svc.db.Create(&model.SyncRun{TaskKey: taskKey, TriggerSource: "manual", Status: model.StatusSuccess}).Error
	}()
	require.NoError(t, svc.waitTaskRunSuccess(waitCtx, taskKey, baseID))
}

type captureMigrationOps struct {
	calls      int
	afterRunID uint
}

func (o *captureMigrationOps) WaitTaskRun(_ context.Context, _ string, afterRunID uint) error {
	o.calls++
	o.afterRunID = afterRunID
	return nil
}

func TestDefaultMigrationGitSyncer_DrainsErrTaskRunning(t *testing.T) {
	withFastMigrationPolls(t)
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	taskKey := "mig-drain"
	pre := &model.SyncRun{TaskKey: taskKey, TriggerSource: "manual", Status: model.StatusSuccess}
	require.NoError(t, svc.db.Create(pre).Error)
	ops := &captureMigrationOps{}
	svc.migOps = ops

	attempts := 0
	syncer := &defaultMigrationGitSyncer{
		svc: svc,
		runTask: func(_ context.Context, key string) error {
			attempts++
			require.Equal(t, taskKey, key)
			if attempts < 3 {
				return ErrTaskRunning
			}
			return nil
		},
	}
	require.NoError(t, syncer.RunAndWait(ctx, taskKey))
	require.Equal(t, 3, attempts, "must retry until the task accepts the run")
	require.Equal(t, 1, ops.calls)
	require.Equal(t, pre.ID, ops.afterRunID, "watermark must be captured before triggering")
}

func TestDefaultMigrationGitSyncer_DrainRespectsContext(t *testing.T) {
	withFastMigrationPolls(t)
	svc, _, _ := newMigrationTestService(t)
	ops := &captureMigrationOps{}
	svc.migOps = ops
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	syncer := &defaultMigrationGitSyncer{
		svc: svc,
		runTask: func(context.Context, string) error {
			return ErrTaskRunning
		},
	}
	err := syncer.RunAndWait(ctx, "mig-drain-ctx")
	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, 0, ops.calls, "must not wait for a run that was never accepted")
}

func TestDefaultMigrationGitSyncer_DurableQueueIgnoresPreExistingRun(t *testing.T) {
	withFastMigrationPolls(t)
	svc, _, _ := newMigrationTestService(t)
	svc.migOps = &sdkMigrationOps{svc: svc}
	taskKey := "mig-queue"
	pre := &model.SyncRun{TaskKey: taskKey, TriggerSource: "manual", Status: model.StatusSuccess}
	require.NoError(t, svc.db.Create(pre).Error)
	enqueue := func(context.Context, string) error { return nil } // 模拟 durable queue 仅入队
	syncer := &defaultMigrationGitSyncer{svc: svc, runTask: enqueue}

	ctx1, cancel1 := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel1()
	err := syncer.RunAndWait(ctx1, taskKey)
	require.ErrorIs(t, err, context.DeadlineExceeded, "pre-existing success run must not satisfy a queued trigger")

	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	go func() {
		time.Sleep(20 * time.Millisecond)
		_ = svc.db.Create(&model.SyncRun{TaskKey: taskKey, TriggerSource: "manual", Status: model.StatusSuccess}).Error
	}()
	require.NoError(t, syncer.RunAndWait(ctx2, taskKey))
}

func TestPrepareMigration_ReusesExistingWebhookSecret(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	require.NoError(t, svc.repos.SetWebhookSecret("src/app", "preset-secret"))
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
	require.Equal(t, []string{"preset-secret"}, fp.webhookSecrets, "must reuse existing repo secret for new webhook")
	srcRepo, err := svc.GetRepo(ctx, "src/app")
	require.NoError(t, err)
	require.Equal(t, "preset-secret", srcRepo.WebhookSecret, "stored secret must not be rotated")
}

func TestPrepareMigration_DefaultBranchAlignFailureRetryable(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "develop",
	}
	fp.created = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
	}
	fp.branchesByPath["dst-group/app"] = nil
	fp.defaultBranchErr = errors.New("default branch update denied")
	c := createMigrationCampaignWithRepo(t, svc, src.ID, tgt.ID)

	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.False(t, rep.Passed)
	require.Contains(t, rep.Repos[0].Error, "default branch")
	got, _ := svc.GetMigrationCampaign(ctx, c.ID)
	require.Equal(t, model.MigrationPhasePrepare, got.Phase)

	fp.defaultBranchErr = nil
	rep2, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep2.Passed, "report: %+v", rep2)
	require.Equal(t, "develop", fp.defaultBranches["dst-group/app"])
}

func TestPrepareMigration_TaskNameFitsColumn(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	longKey := "src/" + strings.Repeat("x", 160)
	require.NoError(t, svc.db.Create(&model.Repo{
		Key: longKey, ProjectID: 1, Name: "long", PlatformID: src.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "src-group", PlatformRepo: "long",
	}).Error)
	fp.repoByPath["src-group/long"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "long", CloneURL: "https://old.gitlab.example/src-group/long.git", DefaultBranch: "main",
	}
	fp.created = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "long", CloneURL: "https://new.gitlab.example/dst-group/long.git", DefaultBranch: "main",
	}
	fp.branchesByPath["dst-group/long"] = nil
	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "long-name", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
		CallbackURL: "https://ferry.example/hook",
	})
	require.NoError(t, err)
	_, err = svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: longKey, TargetOwner: "dst-group", TargetName: "long",
	})
	require.NoError(t, err)
	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "report: %+v", rep)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	task, err := svc.GetTask(ctx, mrs[0].SyncTaskKey)
	require.NoError(t, err)
	require.LessOrEqual(t, len(task.Name), 100)
}

func TestCutoverMigration_PersistFrozenErrorRollsBackAndFailsClosed(t *testing.T) {
	svc, fp, _, c := setupReadyForVerify(t)
	ctx := context.Background()
	_, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	require.NoError(t, svc.db.Exec(`CREATE TRIGGER fail_frozen BEFORE UPDATE OF source_frozen_at ON migration_repos
		WHEN NEW.source_frozen_at IS NOT NULL
		BEGIN SELECT RAISE(ABORT, 'persist frozen failed'); END`).Error)

	cut, err := svc.CutoverMigration(ctx, c.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "persist source_frozen_at")
	require.NotNil(t, cut)
	require.False(t, cut.Completed)
	require.Equal(t, []string{"src-group/app"}, fp.archived)
	require.Equal(t, []string{"src-group/app"}, fp.unarchived, "must unarchive after frozen marker persist failure")

	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseFailed, got.Phase)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.Equal(t, model.MigrationPhaseDualWrite, mrs[0].State)
	require.Nil(t, mrs[0].SourceFrozenAt)
	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindCutover)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusFailed, run.Status)
}

func TestCutoverMigration_CleanupStateErrorReportedWarning(t *testing.T) {
	svc, _, _, c := setupReadyForVerify(t)
	ctx := context.Background()
	_, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	require.NoError(t, svc.db.Exec(`CREATE TRIGGER fail_completed BEFORE UPDATE OF state ON migration_repos
		WHEN NEW.state = 'completed'
		BEGIN SELECT RAISE(ABORT, 'completed persist failed'); END`).Error)

	cut, err := svc.CutoverMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, cut.Completed)
	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseCompleted, got.Phase)
	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindCutover)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
	require.Contains(t, run.Summary, "cleanup_warnings")
	require.Contains(t, run.Summary, "update repo state completed")
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.NotEqual(t, model.MigrationPhaseCompleted, mrs[0].State)
}

func TestRollbackMigration_DisableErrorFailsClosed(t *testing.T) {
	svc, fp, fg, c := setupReadyForVerify(t)
	ctx := context.Background()
	_, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	frozenAt := time.Now()
	require.NoError(t, svc.migrationRepos.UpdateFields(ctx, mrs[0].ID, map[string]any{
		"source_frozen_at": &frozenAt, "target_writable": true,
	}))
	fg.disableErr = errors.New("disable failed")

	err = svc.RollbackMigration(ctx, c.ID, "abort")
	require.Error(t, err)
	require.Contains(t, err.Error(), "disable failed")
	require.Equal(t, []string{"src-group/app"}, fp.unarchived)
	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseFailed, got.Phase)
	mrs, err = svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.NotEqual(t, model.MigrationPhaseRolledBack, mrs[0].State)
	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindRollback)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusFailed, run.Status)
	require.Contains(t, run.Error, "disable failed")
}

func TestRollbackMigration_StatePersistErrorFailsClosed(t *testing.T) {
	svc, _, _, c := setupReadyForVerify(t)
	ctx := context.Background()
	_, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	frozenAt := time.Now()
	require.NoError(t, svc.migrationRepos.UpdateFields(ctx, mrs[0].ID, map[string]any{
		"source_frozen_at": &frozenAt, "target_writable": true,
	}))
	require.NoError(t, svc.db.Exec(`CREATE TRIGGER fail_rolled_back BEFORE UPDATE OF state ON migration_repos
		WHEN NEW.state = 'rolled_back'
		BEGIN SELECT RAISE(ABORT, 'state persist failed'); END`).Error)

	err = svc.RollbackMigration(ctx, c.ID, "abort")
	require.Error(t, err)
	require.Contains(t, err.Error(), "persist repo rolled_back state")
	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseFailed, got.Phase)
	mrs, err = svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.NotEqual(t, model.MigrationPhaseRolledBack, mrs[0].State)
	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindRollback)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusFailed, run.Status)
}

func TestVerifyAndCutoverMigration_RejectZeroRepos(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "empty", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
		CallbackURL: "https://ferry.example/hook",
	})
	require.NoError(t, err)

	_, err = svc.PrepareMigration(ctx, c.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "no repos")
	require.Equal(t, ErrorClassValidation, Classify(err))

	require.NoError(t, svc.migrationCampaigns.UpdateFields(ctx, c.ID, map[string]any{"phase": model.MigrationPhaseDualWrite}))
	_, err = svc.VerifyMigration(ctx, c.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "no repos")
	require.Equal(t, ErrorClassValidation, Classify(err))

	require.NoError(t, svc.migrationCampaigns.UpdateFields(ctx, c.ID, map[string]any{"phase": model.MigrationPhaseVerifying}))
	_, err = svc.CutoverMigration(ctx, c.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "no repos")
	require.Equal(t, ErrorClassValidation, Classify(err))
}

func TestCreateMigrationCampaign_RejectsSameInstanceURLVariants(t *testing.T) {
	for _, variant := range []string{"https://GitLab.Example/", "HTTP://gitlab.example", "gitlab.example/"} {
		t.Run(variant, func(t *testing.T) {
			svc, _, _ := newMigrationTestService(t)
			ctx := context.Background()
			p1 := &model.Platform{Key: "gl-a", Name: "a", Type: model.PlatformTypeGitLab,
				InstanceURL: "gitlab.example", APIURL: "https://gitlab.example/api/v4"}
			p2 := &model.Platform{Key: "gl-b", Name: "b", Type: model.PlatformTypeGitLab,
				InstanceURL: variant, APIURL: "https://gitlab.example/api/v4"}
			require.NoError(t, svc.db.Create(p1).Error)
			require.NoError(t, svc.db.Create(p2).Error)
			_, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
				Name: "same-host", SourcePlatformID: p1.ID, TargetPlatformID: p2.ID,
			})
			require.Error(t, err)
			require.Contains(t, err.Error(), "same GitLab instance")
			require.Equal(t, ErrorClassValidation, Classify(err))
		})
	}
}
