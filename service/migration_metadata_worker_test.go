package service

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/pkg/errors"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/model"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
)

func enqueueEventJobForTest(t *testing.T, fx *migrationParityFixture, eventUUID string, payload map[string]any) *model.MigrationEventJob {
	t.Helper()
	ev := createWebhookEventRow(t, fx.svc, fx.srcRepo.Key, eventUUID, "issue.updated", payload)
	require.NoError(t, fx.svc.enqueueMigrationEvent(context.Background(), fx.srcRepo.Key, ev))
	var job model.MigrationEventJob
	require.NoError(t, fx.svc.db.Where("repo_id = ? AND event_id = ?", fx.mr.ID, ev.ID).First(&job).Error)
	return &job
}

// TestMigrationWorker_ProcessJobsOnce_ClaimsAndCompletes 覆盖认领→处理→Complete
// 全链路,并验证未到 next_attempt_at 的作业不会被认领。
func TestMigrationWorker_ProcessJobsOnce_ClaimsAndCompletes(t *testing.T) {
	fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
	fx.fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Old"})
	seedMigrationFixtureTargets(t, fx)
	fx.fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "New"})

	job := enqueueEventJobForTest(t, fx, "worker-claim-1", gitlabIssueWebhookBody(1, "update"))

	future := time.Now().Add(10 * time.Minute)
	futureEventID := uint(999999)
	futureJob := &model.MigrationEventJob{
		CampaignID: fx.c.ID, RepoID: fx.mr.ID, EventID: &futureEventID,
		Kind: model.MigrationEventKindEvent, ObjectType: model.MigrationObjectIssue, SourceKey: "1",
		Status: model.MigrationEventStatusPending, NextAttemptAt: &future,
	}
	require.NoError(t, fx.svc.db.Create(futureJob).Error)

	processed, err := fx.svc.processMigrationJobsOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, processed, "future next_attempt_at job must not be claimed")

	var got model.MigrationEventJob
	require.NoError(t, fx.svc.db.First(&got, job.ID).Error)
	require.Equal(t, model.MigrationEventStatusSucceeded, got.Status)
	require.Equal(t, 1, got.Attempt)
	require.Equal(t, fx.svc.instanceID, got.Owner)
	require.Nil(t, got.LeaseUntil)
	require.Empty(t, got.LastError)

	var futureGot model.MigrationEventJob
	require.NoError(t, fx.svc.db.First(&futureGot, futureJob.ID).Error)
	require.Equal(t, model.MigrationEventStatusPending, futureGot.Status)
	require.Equal(t, 0, futureGot.Attempt)

	tgtNum := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1").TargetNumber
	require.Equal(t, "New", fx.fm.storedIssue("dst-group", "app", tgtNum).Title)

	processed, err = fx.svc.processMigrationJobsOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 0, processed, "no due jobs on second tick")
}

// TestMigrationWorker_FailureRequeuesThenExhausts 覆盖失败作业指数退避重排与
// 达到最大尝试次数后进入 exhausted 终态。
func TestMigrationWorker_FailureRequeuesThenExhausts(t *testing.T) {
	fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
	fx.fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Old"})
	seedMigrationFixtureTargets(t, fx)
	fx.fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "New"})
	fx.fm.setMethodError("UpdateIssue", errors.New("boom"))

	job := enqueueEventJobForTest(t, fx, "worker-fail-1", gitlabIssueWebhookBody(1, "update"))

	before := time.Now()
	processed, err := fx.svc.processMigrationJobsOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, processed)

	var got model.MigrationEventJob
	require.NoError(t, fx.svc.db.First(&got, job.ID).Error)
	require.Equal(t, model.MigrationEventStatusPending, got.Status)
	require.Equal(t, 1, got.Attempt)
	require.NotNil(t, got.NextAttemptAt)
	require.True(t, got.NextAttemptAt.After(before.Add(25*time.Second)), "next attempt should back off ~30s")
	require.Contains(t, got.LastError, "boom")
	require.Empty(t, got.Owner)
	require.Nil(t, got.LeaseUntil)

	// 直接推到最大尝试次数前的最后一次尝试且到期可认领。
	require.NoError(t, fx.svc.db.Model(&model.MigrationEventJob{}).Where("id = ?", got.ID).
		Updates(map[string]any{
			"attempt":         model.MigrationEventMaxAttempts - 1,
			"next_attempt_at": time.Now().Add(-time.Second),
		}).Error)

	processed, err = fx.svc.processMigrationJobsOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, processed)

	require.NoError(t, fx.svc.db.First(&got, job.ID).Error)
	require.Equal(t, model.MigrationEventStatusExhausted, got.Status)
	require.Equal(t, model.MigrationEventMaxAttempts, got.Attempt)
	require.Contains(t, got.LastError, "boom")
	require.Empty(t, got.Owner)
	require.Nil(t, got.LeaseUntil)

	processed, err = fx.svc.processMigrationJobsOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 0, processed, "exhausted job must not be claimed again")
}

// TestMigrationWorker_ClaimLeaseTakeover 验证租约过期 running 作业可被接管,
// 且租约未过期的 running 作业不会被其它实例抢走。
func TestMigrationWorker_ClaimLeaseTakeover(t *testing.T) {
	fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
	now := time.Now()
	futureLease := now.Add(5 * time.Minute)
	pastLease := now.Add(-time.Second)

	active := &model.MigrationEventJob{
		CampaignID: fx.c.ID, RepoID: fx.mr.ID, Kind: model.MigrationEventKindEvent,
		ObjectType: "unknown", SourceKey: "x", Status: model.MigrationEventStatusRunning,
		Attempt: 1, Owner: "other-instance", LeaseUntil: &futureLease,
	}
	require.NoError(t, fx.svc.db.Create(active).Error)

	expired := &model.MigrationEventJob{
		CampaignID: fx.c.ID, RepoID: fx.mr.ID, Kind: model.MigrationEventKindEvent,
		ObjectType: "unknown", SourceKey: "y", Status: model.MigrationEventStatusRunning,
		Attempt: 1, Owner: "dead-instance", LeaseUntil: &pastLease,
	}
	require.NoError(t, fx.svc.db.Create(expired).Error)

	processed, err := fx.svc.processMigrationJobsOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, processed)

	var activeGot model.MigrationEventJob
	require.NoError(t, fx.svc.db.First(&activeGot, active.ID).Error)
	require.Equal(t, model.MigrationEventStatusRunning, activeGot.Status)
	require.Equal(t, "other-instance", activeGot.Owner)
	require.Equal(t, 1, activeGot.Attempt)

	var expiredGot model.MigrationEventJob
	require.NoError(t, fx.svc.db.First(&expiredGot, expired.ID).Error)
	require.Equal(t, model.MigrationEventStatusSucceeded, expiredGot.Status)
	require.Equal(t, 2, expiredGot.Attempt)
	require.Equal(t, fx.svc.instanceID, expiredGot.Owner)
	require.Nil(t, expiredGot.LeaseUntil)
}

// TestMigrationWorker_Lifecycle 覆盖 worker 生命周期开关:禁用时不启动后台
// goroutine,启用时启动且 Stop 能干净退出。
func TestMigrationWorker_Lifecycle(t *testing.T) {
	t.Setenv("ENCRYPTION_KEY", "0123456789abcdef0123456789abcdef")
	newSvc := func(opts ...Option) *Service {
		cfg := &model.Config{
			Database: model.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "worker.db")},
			Git:      model.GitConfig{TempDir: t.TempDir()},
		}
		svc, err := NewService(cfg, opts...)
		require.NoError(t, err)
		return svc
	}

	t.Run("disabled does not start worker", func(t *testing.T) {
		svc := newSvc(WithMigrationWorkerEnabled(false))
		require.NotNil(t, svc.migrationJobs)
		require.False(t, svc.migrationWorkerStarted)
		svc.Stop()
	})

	t.Run("enabled starts and stops cleanly", func(t *testing.T) {
		svc := newSvc()
		require.True(t, svc.migrationWorkerStarted)
		n, err := svc.processMigrationJobsOnce(context.Background())
		require.NoError(t, err)
		require.Equal(t, 0, n)

		done := make(chan struct{})
		async.GoSafe(func() {
			svc.Stop()
			close(done)
		})
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("Service.Stop did not return within 5s")
		}
		// Stop 幂等,再次调用不阻塞/不 panic。
		svc.Stop()
	})
}

// blockingIssueMeta 在 GetIssue 阻塞直到 ctx 取消,用于模拟作业执行中停机。
type blockingIssueMeta struct {
	migrationMetadata
	started chan struct{}
	once    sync.Once
}

func (b *blockingIssueMeta) GetIssue(ctx context.Context, _ *model.Platform, _, _, _ string) (*sdkmodel.Issue, error) {
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestMigrationWorker_ShutdownReleasesClaimsWithoutAttemptConsumption 验证作业
// 执行中停机/ctx 取消:当前作业归还 pending 且不消耗 attempt,不继续处理后续作业。
func TestMigrationWorker_ShutdownReleasesClaimsWithoutAttemptConsumption(t *testing.T) {
	fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
	blocker := &blockingIssueMeta{migrationMetadata: fx.fm, started: make(chan struct{})}
	fx.svc.migMeta = blocker

	job := &model.MigrationEventJob{
		CampaignID: fx.c.ID, RepoID: fx.mr.ID, Kind: model.MigrationEventKindEvent,
		ObjectType: model.MigrationObjectIssue, SourceKey: "1",
		Status: model.MigrationEventStatusPending,
	}
	require.NoError(t, fx.svc.db.Create(job).Error)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var processed int
	var derr error
	async.GoSafe(func() {
		processed, derr = fx.svc.processMigrationJobsOnce(ctx)
		close(done)
	})
	select {
	case <-blocker.started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("job did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("processMigrationJobsOnce did not return after cancellation")
	}
	require.NoError(t, derr)
	require.Equal(t, 1, processed)

	var got model.MigrationEventJob
	require.NoError(t, fx.svc.db.First(&got, job.ID).Error)
	require.Equal(t, model.MigrationEventStatusPending, got.Status)
	require.Equal(t, 0, got.Attempt, "shutdown release must not consume attempt budget")
	require.Empty(t, got.Owner)
	require.Nil(t, got.LeaseUntil)
	require.Nil(t, got.NextAttemptAt)
}

// TestMigrationWorker_TimeoutForKind 验证 sweep 作业使用 30m 超时,事件作业 2m。
func TestMigrationWorker_TimeoutForKind(t *testing.T) {
	require.Equal(t, 2*time.Minute, migrationJobTimeoutFor(model.MigrationEventKindEvent))
	require.Equal(t, 30*time.Minute, migrationJobTimeoutFor(model.MigrationEventKindSweep))
}
