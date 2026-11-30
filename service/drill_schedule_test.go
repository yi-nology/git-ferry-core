package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	"gorm.io/gorm"
)

// newDrillTestService 造带演练排程 + outbox 的轻量服务。
func newDrillTestService(t *testing.T, backupDir string) *Service {
	t.Helper()
	t.Setenv("ENCRYPTION_KEY", "0123456789abcdef0123456789abcdef")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.SyncTask{}, &model.SyncRun{}, &model.SyncRunStep{}, &model.Repo{},
		&model.OutboxEvent{}, &model.DrillSchedule{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	repoDAO, err := repository.NewRepoRepository(db)
	require.NoError(t, err)
	outboxRepo := repository.NewOutboxEventRepository(db)
	taskSvc := NewTaskService(repository.NewSyncTaskRepository(db), repository.NewSyncRunRepository(db),
		repository.NewSyncRunStepRepository(db), repoDAO)

	return &Service{
		config:           &model.Config{Sync: model.SyncConfig{BackupDir: backupDir}},
		repos:            NewRepoService(repoDAO, nil, nil),
		tasks:            taskSvc,
		outbox:           outboxRepo,
		drillSchedules:   repository.NewDrillScheduleRepository(db),
		durableConsumers: map[string]func(RunEvent) error{},
		bgCtx:            context.Background(),
	}
}

// makeDrillBundle 造一个可演练成功的真 bundle(service 侧复制 executor 的做法)。
func makeDrillBundle(t *testing.T, dir, name string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o750))
	src := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = src
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x",
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	run("init", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(src, "a.txt"), []byte("hello"), 0o640))
	run("add", ".")
	run("commit", "-m", "init")
	run("bundle", "create", filepath.Join(dir, name), "main")
	return filepath.Join(dir, name)
}

// TestDrillSchedule_UpsertListDelete 计划 CRUD:cron 校验、任务 key 校验、
// 全局计划(空 key)合法。
func TestDrillSchedule_UpsertListDelete(t *testing.T) {
	svc := newDrillTestService(t, "")
	ctx := context.Background()

	// 非法 cron 拒绝
	require.Error(t, svc.UpsertDrillSchedule(ctx, "", "not-a-cron"))
	// 非法任务 key 拒绝
	require.Error(t, svc.UpsertDrillSchedule(ctx, "../evil", "0 2 * * *"))
	// 合法:全局 + 任务级
	require.NoError(t, svc.UpsertDrillSchedule(ctx, DrillScheduleGlobalKey, "0 3 * * *"))
	require.NoError(t, svc.UpsertDrillSchedule(ctx, "task-a", "30 3 * * *"))

	scheds, err := svc.ListDrillSchedules(ctx)
	require.NoError(t, err)
	require.Len(t, scheds, 2)
	keys := map[string]string{}
	for _, sc := range scheds {
		keys[sc.TaskKey] = sc.Cron
	}
	assert.Equal(t, "0 3 * * *", keys[DrillScheduleGlobalKey])
	assert.Equal(t, "30 3 * * *", keys["task-a"])

	// 更新:同 key 覆盖 cron,不新增行
	require.NoError(t, svc.UpsertDrillSchedule(ctx, "task-a", "0 4 * * *"))
	scheds, err = svc.ListDrillSchedules(ctx)
	require.NoError(t, err)
	require.Len(t, scheds, 2)
	for _, sc := range scheds {
		if sc.TaskKey == "task-a" {
			assert.Equal(t, "0 4 * * *", sc.Cron)
		}
	}

	// 启停 + 删除
	require.NoError(t, svc.SetDrillScheduleEnabled(ctx, "task-a", false))
	scheds, _ = svc.ListDrillSchedules(ctx)
	for _, sc := range scheds {
		if sc.TaskKey == "task-a" {
			assert.False(t, sc.Enabled)
			assert.Nil(t, sc.NextFireAt, "停用清播种")
		}
	}
	require.NoError(t, svc.DeleteDrillSchedule(ctx, "task-a"))
	scheds, _ = svc.ListDrillSchedules(ctx)
	assert.Len(t, scheds, 1)
}

// TestDrillSchedule_TickSeedsAndClaims 调度循环语义(#40 同型):
// 未播种 → 播种;未到点不动;到点抢占(多实例单胜者由 SQL 条件保证,
// 这里验证单实例路径)。
func TestDrillSchedule_TickSeedsAndClaims(t *testing.T) {
	svc := newDrillTestService(t, t.TempDir())
	ctx := context.Background()
	require.NoError(t, svc.UpsertDrillSchedule(ctx, DrillScheduleGlobalKey, "0 3 * * *"))

	// 第一轮:播种(next_fire_at 为 nil → 按 now 播种,不触发)
	require.NoError(t, svc.runDrillTick(ctx))
	scheds, _ := svc.ListDrillSchedules(ctx)
	require.Len(t, scheds, 1)
	require.NotNil(t, scheds[0].NextFireAt, "第一轮必须播种")

	// 未到点:不动
	before := *scheds[0].NextFireAt
	require.NoError(t, svc.runDrillTick(ctx))
	scheds, _ = svc.ListDrillSchedules(ctx)
	assert.Equal(t, before, *scheds[0].NextFireAt)

	// 到点:抢占推进(next_fire_at 被推到未来)
	require.NoError(t, svc.drillSchedules.DB().Model(&model.DrillSchedule{}).
		Where("1=1").Update("next_fire_at", time.Now().Add(-time.Minute)).Error)
	require.NoError(t, svc.runDrillTick(ctx))
	scheds, _ = svc.ListDrillSchedules(ctx)
	require.NotNil(t, scheds[0].NextFireAt)
	assert.True(t, scheds[0].NextFireAt.After(time.Now()), "抢占后 next_fire_at 必须推进到未来")
}

// TestDrillSchedule_RunScheduledDrill_SkippedEmpty 空目录 → skipped(不算失败不告警)。
func TestDrillSchedule_RunScheduledDrill_SkippedEmpty(t *testing.T) {
	svc := newDrillTestService(t, t.TempDir())
	ctx := context.Background()
	require.NoError(t, svc.UpsertDrillSchedule(ctx, DrillScheduleGlobalKey, "0 3 * * *"))
	scheds, _ := svc.ListDrillSchedules(ctx)

	svc.runScheduledDrill(&scheds[0])
	scheds, _ = svc.ListDrillSchedules(ctx)
	assert.Equal(t, model.DrillStatusSkipped, scheds[0].LastStatus)

	// 无告警事件
	n, err := svc.outbox.CountUnpublished(context.Background())
	require.NoError(t, err)
	assert.Zero(t, n)
}

// TestDrillSchedule_RunScheduledDrill_FailAlerts 坏 bundle → failed +
// outbox 告警事件 + 订阅者可收(端到端:publishDueOutbox 分发)。
func TestDrillSchedule_RunScheduledDrill_FailAlerts(t *testing.T) {
	svc := newDrillTestService(t, t.TempDir())
	ctx := context.Background()
	require.NoError(t, svc.UpsertDrillSchedule(ctx, "task-bad", "0 3 * * *"))
	// 任务存在(前缀解析命中)+ 坏 bundle
	require.NoError(t, svc.tasks.taskRepository.Create(&model.SyncTask{
		Key: "task-bad", Name: "bad", Enabled: true, SourceBranch: "main", TargetBranch: "main",
	}))
	badDir := svc.config.Sync.BackupDir
	require.NoError(t, os.WriteFile(filepath.Join(badDir, "task-bad-main-20260101-000000.bundle"),
		[]byte("not a bundle"), 0o640))

	scheds, _ := svc.ListDrillSchedules(ctx)
	svc.runScheduledDrill(&scheds[0])

	scheds, _ = svc.ListDrillSchedules(ctx)
	assert.Equal(t, model.DrillStatusFailed, scheds[0].LastStatus)
	assert.NotEmpty(t, scheds[0].LastError)

	// 告警事件已落 outbox,订阅者经派发器可收
	got := make(chan DrillFailure, 1)
	cancel := svc.SubscribeDrillFailures(func(f DrillFailure) { got <- f })
	defer cancel()
	svc.publishDueOutbox(0)
	select {
	case f := <-got:
		assert.Equal(t, "task-bad", f.TaskKey)
		assert.Contains(t, f.BundleName, "task-bad")
		assert.NotEmpty(t, f.Errors)
	case <-time.After(2 * time.Second):
		t.Fatal("演练失败事件必须经派发器送达订阅者")
	}
}

// TestDrillSchedule_RunScheduledDrill_Success 全成功 → success,无告警,
// 排程行留成功态。
func TestDrillSchedule_RunScheduledDrill_Success(t *testing.T) {
	svc := newDrillTestService(t, t.TempDir())
	ctx := context.Background()
	require.NoError(t, svc.tasks.taskRepository.Create(&model.SyncTask{
		Key: "task-ok", Name: "ok", Enabled: true, SourceBranch: "main", TargetBranch: "main",
	}))
	makeDrillBundle(t, svc.config.Sync.BackupDir, fmt.Sprintf("task-ok-main-%s.bundle",
		time.Now().Format("20060102-150405")))
	require.NoError(t, svc.UpsertDrillSchedule(ctx, "task-ok", "0 3 * * *"))

	scheds, _ := svc.ListDrillSchedules(ctx)
	svc.runScheduledDrill(&scheds[0])

	scheds, _ = svc.ListDrillSchedules(ctx)
	assert.Equal(t, model.DrillStatusSuccess, scheds[0].LastStatus, "真 bundle 演练应成功")
	assert.Empty(t, scheds[0].LastError)
	n, err := svc.outbox.CountUnpublished(context.Background())
	require.NoError(t, err)
	assert.Zero(t, n, "成功不产生告警事件")
}

// TestDrillDashboard_Metrics 聚合指标:覆盖率 / 最近演练 / 实测 RTO
// (只取成功演练耗时,无成功演练时显式为空,不回退估算)。
func TestDrillDashboard_Metrics(t *testing.T) {
	dir := t.TempDir()
	svc := newDrillTestService(t, dir)
	ctx := context.Background()

	// 任务面:2 启用任务,1 启用冷备 ⇒ 覆盖率 50%
	require.NoError(t, svc.tasks.taskRepository.Create(&model.SyncTask{
		Key: "cov-yes", Name: "yes", Enabled: true, GitBundle: true, WebhookToken: "tok-cov-yes",
		SourceBranch: "main", TargetBranch: "main",
	}))
	require.NoError(t, svc.tasks.taskRepository.Create(&model.SyncTask{
		Key: "cov-no", Name: "no", Enabled: true, WebhookToken: "tok-cov-no",
		SourceBranch: "main", TargetBranch: "main",
	}))

	// 演练面:一次成功演练(真 bundle)。
	makeDrillBundle(t, dir, fmt.Sprintf("cov-yes-main-%s.bundle", time.Now().Format("20060102-150405")))
	reports, _, err := svc.BatchDRDrill(ctx, nil, 0)
	require.NoError(t, err)
	require.Len(t, reports, 1)

	m, err := svc.DRDashboard(ctx, 86400)
	require.NoError(t, err)
	assert.Equal(t, 1, m.ProtectionCoverage.EnabledTasks)
	assert.Equal(t, 2, m.ProtectionCoverage.TotalTasks)
	assert.InDelta(t, 50.0, m.ProtectionCoverage.Percent, 0.01)

	assert.True(t, m.RestoreVerification.HasDrill, "演练历史非空")
	assert.True(t, m.RestoreVerification.ChainValid)
	assert.Greater(t, m.RestoreVerification.DrillCount, 0)
	assert.True(t, m.RestoreVerification.LastSuccess)
	assert.Greater(t, m.RestoreVerification.LastDurationMS, int64(0), "实测 RTO = 最近成功演练耗时")
	assert.NotEmpty(t, m.RestoreVerification.MeasuredRTOHuman)
	// RPO 面:备份目录有 bundle ⇒ 有指标
	require.NotNil(t, m.RPO)
	assert.NotEmpty(t, m.RPO.Metrics)
}

// TestDrillDashboard_AllFailedRTOExplicitlyEmpty 全部演练失败:实测 RTO
// 显式为空(无成功演练即无 RTO 事实,禁止回退到文件大小/配置推断),
// LastSuccess=false 前置可见。
func TestDrillDashboard_AllFailedRTOExplicitlyEmpty(t *testing.T) {
	dir := t.TempDir()
	svc := newDrillTestService(t, dir)
	ctx := context.Background()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "junk-20260101-000000.bundle"),
		[]byte("junk"), 0o640))
	_, _, err := svc.BatchDRDrill(ctx, nil, 0)
	require.NoError(t, err)

	m, err := svc.DRDashboard(ctx, 0)
	require.NoError(t, err)
	assert.True(t, m.RestoreVerification.HasDrill)
	assert.False(t, m.RestoreVerification.LastSuccess, "最近演练失败必须前置可见")
	assert.Empty(t, m.RestoreVerification.MeasuredRTOHuman, "无成功演练 ⇒ 实测 RTO 显式为空")
	assert.Equal(t, int64(0), m.RestoreVerification.LastDurationMS)
}

// TestDrillDashboard_BackupDisabledRPONil 备份未配置时 RPO=nil(不算错误),
// 覆盖率照常聚合。
func TestDrillDashboard_BackupDisabledRPONil(t *testing.T) {
	svc := newDrillTestService(t, "")
	ctx := context.Background()
	m, err := svc.DRDashboard(ctx, 0)
	require.NoError(t, err)
	assert.Nil(t, m.RPO)
	assert.Equal(t, 0, m.ProtectionCoverage.TotalTasks)
}
