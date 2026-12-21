package repository

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/oekit/pkg/errors"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/yi-nology/git-ferry-core/model"
)

func setupMigrationMetadataDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+filepath.Join(t.TempDir(), "migmeta.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.MigrationWaiver{}, &model.MigrationEventJob{},
		&model.MigrationRepo{}, &model.MigrationCampaign{},
	))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	return db
}

func timePtr(t time.Time) *time.Time { return &t }

func TestMigrationWaiverRepositoryUpsertListDelete(t *testing.T) {
	db := setupMigrationMetadataDB(t)
	r := NewMigrationWaiverRepository(db)
	ctx := context.Background()

	require.NoError(t, r.Upsert(ctx, &model.MigrationWaiver{
		CampaignID: 7, RepoID: 11, Category: "field", Key: "labels",
		Reason: "accepted", WaivedBy: "alice",
	}))
	got, err := r.ListByRepo(ctx, 11)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "accepted", got[0].Reason)
	require.Equal(t, "alice", got[0].WaivedBy)

	// 同 (repo_id, category, key) 再 upsert:更新 reason/waived_by,不新增行。
	require.NoError(t, r.Upsert(ctx, &model.MigrationWaiver{
		CampaignID: 7, RepoID: 11, Category: "field", Key: "labels",
		Reason: "re-accepted", WaivedBy: "bob",
	}))
	got, err = r.ListByRepo(ctx, 11)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "re-accepted", got[0].Reason)
	require.Equal(t, "bob", got[0].WaivedBy)

	// 不同 key 新增一行;其他 repo 不串数据。
	require.NoError(t, r.Upsert(ctx, &model.MigrationWaiver{
		CampaignID: 7, RepoID: 11, Category: "field", Key: "state",
		Reason: "ok", WaivedBy: "bob",
	}))
	require.NoError(t, r.Upsert(ctx, &model.MigrationWaiver{
		CampaignID: 7, RepoID: 12, Category: "field", Key: "labels",
		Reason: "other", WaivedBy: "carol",
	}))
	got, err = r.ListByRepo(ctx, 11)
	require.NoError(t, err)
	require.Len(t, got, 2)

	require.NoError(t, r.Delete(ctx, 11, "field", "labels"))
	got, err = r.ListByRepo(ctx, 11)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "state", got[0].Key)
	// 删除不存在记录不报错。
	require.NoError(t, r.Delete(ctx, 11, "field", "labels"))
}

func TestMigrationEventJobRepositoryEnqueue(t *testing.T) {
	db := setupMigrationMetadataDB(t)
	r := NewMigrationEventJobRepository(db)
	ctx := context.Background()

	eventID := uint(501)
	job := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 2, EventID: &eventID,
		Kind: model.MigrationEventKindEvent, ObjectType: model.MigrationObjectIssueComment,
		SourceKey: "issue_comment:1",
	}
	ok, err := r.EnqueueEvent(ctx, job)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, model.MigrationEventStatusPending, job.Status)

	dup := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 2, EventID: &eventID,
		Kind: model.MigrationEventKindEvent, ObjectType: model.MigrationObjectIssueComment,
		SourceKey: "issue_comment:1",
	}
	ok, err = r.EnqueueEvent(ctx, dup)
	require.NoError(t, err)
	require.False(t, ok, "same repo/event must be deduplicated")

	// 同 event 不同 repo 可入队。
	otherRepo := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 3, EventID: &eventID,
		Kind: model.MigrationEventKindEvent, ObjectType: model.MigrationObjectIssueComment,
		SourceKey: "issue_comment:1",
	}
	ok, err = r.EnqueueEvent(ctx, otherRepo)
	require.NoError(t, err)
	require.True(t, ok)

	// sweep 允许多条。
	for i := 1; i <= 2; i++ {
		s := &model.MigrationEventJob{
			CampaignID: 1, RepoID: 2, Kind: model.MigrationEventKindSweep,
			ObjectType: model.MigrationMetadataLabel, SourceKey: "sweep:labels",
		}
		require.NoError(t, r.EnqueueSweep(ctx, s))
		require.Equal(t, model.MigrationEventStatusPending, s.Status)
	}
	list, err := r.ListByRepo(ctx, 2, 10)
	require.NoError(t, err)
	require.Len(t, list, 3)

	// limit 生效。
	limited, err := r.ListByRepo(ctx, 2, 1)
	require.NoError(t, err)
	require.Len(t, limited, 1)
}

func TestMigrationEventJobRepositoryClaimComplete(t *testing.T) {
	db := setupMigrationMetadataDB(t)
	r := NewMigrationEventJobRepository(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	// due pending
	duePending := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 1, Kind: model.MigrationEventKindEvent,
		ObjectType: model.MigrationMetadataLabel, SourceKey: "due-pending",
	}
	require.NoError(t, r.EnqueueSweep(ctx, duePending))

	// due failed (next_attempt_at 已到)
	dueFailed := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 1, Kind: model.MigrationEventKindEvent,
		ObjectType: model.MigrationMetadataLabel, SourceKey: "due-failed",
		Status: model.MigrationEventStatusFailed, NextAttemptAt: timePtr(now.Add(-time.Minute)),
	}
	require.NoError(t, r.EnqueueSweep(ctx, dueFailed))

	// pending 但尚未到重试时间
	futurePending := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 1, Kind: model.MigrationEventKindEvent,
		ObjectType: model.MigrationMetadataLabel, SourceKey: "future-pending",
		NextAttemptAt: timePtr(now.Add(time.Minute)),
	}
	require.NoError(t, r.EnqueueSweep(ctx, futurePending))

	// running 且租约仍有效
	activeRunning := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 1, Kind: model.MigrationEventKindEvent,
		ObjectType: model.MigrationMetadataLabel, SourceKey: "active-running",
		Status: model.MigrationEventStatusRunning, Owner: "other",
		LeaseUntil: timePtr(now.Add(time.Minute)), Attempt: 1,
	}
	require.NoError(t, r.EnqueueSweep(ctx, activeRunning))

	// running 且租约过期(崩溃接管)
	expiredRunning := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 1, Kind: model.MigrationEventKindEvent,
		ObjectType: model.MigrationMetadataLabel, SourceKey: "expired-running",
		Status: model.MigrationEventStatusRunning, Owner: "dead",
		LeaseUntil: timePtr(now.Add(-time.Second)), Attempt: 1,
	}
	require.NoError(t, r.EnqueueSweep(ctx, expiredRunning))

	claimed, err := r.ClaimDue(ctx, "worker-a", now, 30*time.Second, 10)
	require.NoError(t, err)
	require.Len(t, claimed, 3)
	gotKeys := map[string]*model.MigrationEventJob{}
	for _, j := range claimed {
		require.Equal(t, model.MigrationEventStatusRunning, j.Status)
		require.Equal(t, "worker-a", j.Owner)
		require.NotNil(t, j.LeaseUntil)
		require.WithinDuration(t, now.Add(30*time.Second), *j.LeaseUntil, time.Second)
		gotKeys[j.SourceKey] = j
	}
	require.Contains(t, gotKeys, "due-pending")
	require.Contains(t, gotKeys, "due-failed")
	require.Contains(t, gotKeys, "expired-running")
	require.Equal(t, 1, gotKeys["due-pending"].Attempt)
	require.Equal(t, 1, gotKeys["due-failed"].Attempt)
	require.Equal(t, 2, gotKeys["expired-running"].Attempt)

	// 认领后持久化状态正确。
	var stored model.MigrationEventJob
	require.NoError(t, db.First(&stored, duePending.ID).Error)
	require.Equal(t, model.MigrationEventStatusRunning, stored.Status)
	require.Equal(t, "worker-a", stored.Owner)
	require.Equal(t, 1, stored.Attempt)
	require.NotNil(t, stored.LeaseUntil)

	var activeStored model.MigrationEventJob
	require.NoError(t, db.First(&activeStored, activeRunning.ID).Error)
	require.Equal(t, "other", activeStored.Owner, "unexpired running job must not be claimed")

	var futureStored model.MigrationEventJob
	require.NoError(t, db.First(&futureStored, futurePending.ID).Error)
	require.Equal(t, model.MigrationEventStatusPending, futureStored.Status)

	// 同一时刻再认领:全部 running 且租约有效 ⇒ 无可认领。
	again, err := r.ClaimDue(ctx, "worker-b", now, 30*time.Second, 10)
	require.NoError(t, err)
	require.Empty(t, again)

	// 租约过期后可被其他实例接管,attempt 递增。
	after, err := r.ClaimDue(ctx, "worker-b", now.Add(31*time.Second), 30*time.Second, 2)
	require.NoError(t, err)
	require.Len(t, after, 2)
	for _, j := range after {
		require.Equal(t, "worker-b", j.Owner)
	}
	require.Equal(t, 2, after[0].Attempt)
	require.Equal(t, 2, after[1].Attempt)

	// Complete:成功终态,清 lease_until / last_error。
	require.NoError(t, db.Model(&model.MigrationEventJob{}).Where("id = ?", duePending.ID).
		Update("last_error", "stale").Error)
	require.NoError(t, r.Complete(ctx, duePending.ID, "worker-b", 2))
	var completed model.MigrationEventJob
	require.NoError(t, db.First(&completed, duePending.ID).Error)
	require.Equal(t, model.MigrationEventStatusSucceeded, completed.Status)
	require.Nil(t, completed.LeaseUntil)
	require.Empty(t, completed.LastError)
}

func TestMigrationEventJobRepositoryRequeueOrExhaust(t *testing.T) {
	db := setupMigrationMetadataDB(t)
	r := NewMigrationEventJobRepository(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	// 第一次失败:attempt=1 ⇒ 30s 退避。
	job := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 1, Kind: model.MigrationEventKindSweep,
		ObjectType: model.MigrationMetadataLabel, SourceKey: "retry",
	}
	require.NoError(t, r.EnqueueSweep(ctx, job))
	claimed, err := r.ClaimDue(ctx, "w1", now, time.Minute, 10)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	require.Equal(t, 1, claimed[0].Attempt)

	require.NoError(t, r.RequeueOrExhaust(ctx, job.ID, "w1", 1, errors.New("boom"), now))
	var stored model.MigrationEventJob
	require.NoError(t, db.First(&stored, job.ID).Error)
	require.Equal(t, model.MigrationEventStatusPending, stored.Status)
	require.Equal(t, "boom", stored.LastError)
	require.Empty(t, stored.Owner)
	require.Nil(t, stored.LeaseUntil)
	require.NotNil(t, stored.NextAttemptAt)
	require.WithinDuration(t, now.Add(30*time.Second), *stored.NextAttemptAt, time.Second)

	// 未到 next_attempt_at 不可认领;到点后可认领,attempt=2。
	none, err := r.ClaimDue(ctx, "w2", now.Add(29*time.Second), time.Minute, 10)
	require.NoError(t, err)
	require.Empty(t, none)
	claimed, err = r.ClaimDue(ctx, "w2", now.Add(30*time.Second), time.Minute, 10)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	require.Equal(t, 2, claimed[0].Attempt)

	// 第二次失败:attempt=2 ⇒ 60s 退避。
	require.NoError(t, r.RequeueOrExhaust(ctx, job.ID, "w2", 2, errors.New("boom2"), now.Add(30*time.Second)))
	require.NoError(t, db.First(&stored, job.ID).Error)
	require.NotNil(t, stored.NextAttemptAt)
	require.WithinDuration(t, now.Add(90*time.Second), *stored.NextAttemptAt, time.Second)

	// attempt 达到上限 ⇒ exhausted(不再重排)。
	exhausted := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 1, Kind: model.MigrationEventKindSweep,
		ObjectType: model.MigrationMetadataLabel, SourceKey: "exhaust",
		Status: model.MigrationEventStatusRunning, Owner: "wx", Attempt: model.MigrationEventMaxAttempts,
	}
	require.NoError(t, r.EnqueueSweep(ctx, exhausted))
	require.NoError(t, r.RequeueOrExhaust(ctx, exhausted.ID, "wx", model.MigrationEventMaxAttempts, errors.New("fatal"), now))
	stored = model.MigrationEventJob{}
	require.NoError(t, db.First(&stored, exhausted.ID).Error)
	require.Equal(t, model.MigrationEventStatusExhausted, stored.Status)
	require.Equal(t, "fatal", stored.LastError)
	require.Empty(t, stored.Owner)
	require.Nil(t, stored.LeaseUntil)

	// 退避上限 4 次尝试内逐级递增:attempt=4 ⇒ 30s*2^3 = 240s。
	backoff4 := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 1, Kind: model.MigrationEventKindSweep,
		ObjectType: model.MigrationMetadataLabel, SourceKey: "backoff4",
		Status: model.MigrationEventStatusRunning, Owner: "wx", Attempt: 4,
	}
	require.NoError(t, r.EnqueueSweep(ctx, backoff4))
	require.NoError(t, r.RequeueOrExhaust(ctx, backoff4.ID, "wx", 4, errors.New("boom4"), now))
	stored = model.MigrationEventJob{}
	require.NoError(t, db.First(&stored, backoff4.ID).Error)
	require.NotNil(t, stored.NextAttemptAt)
	require.WithinDuration(t, now.Add(240*time.Second), *stored.NextAttemptAt, time.Second)
}

func TestMigrationEventJobRepositoryClaimSweepLongLeaseAndRelease(t *testing.T) {
	db := setupMigrationMetadataDB(t)
	r := NewMigrationEventJobRepository(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	sweepJob := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 1, Kind: model.MigrationEventKindSweep,
		ObjectType: "repo", SourceKey: "1",
	}
	require.NoError(t, r.EnqueueSweep(ctx, sweepJob))
	eventID := uint(9001)
	eventJob := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 2, EventID: &eventID, Kind: model.MigrationEventKindEvent,
		ObjectType: model.MigrationObjectIssue, SourceKey: "1",
	}
	created, err := r.EnqueueEvent(ctx, eventJob)
	require.NoError(t, err)
	require.True(t, created)

	baseLease := 2 * time.Minute
	claimed, err := r.ClaimDue(ctx, "w", now, baseLease, 10)
	require.NoError(t, err)
	require.Len(t, claimed, 2)
	leaseByKind := map[string]time.Time{}
	for _, j := range claimed {
		require.NotNil(t, j.LeaseUntil)
		leaseByKind[j.Kind] = *j.LeaseUntil
	}
	require.WithinDuration(t, now.Add(30*time.Minute), leaseByKind[model.MigrationEventKindSweep], time.Second,
		"sweep job must get long lease (30m)")
	require.WithinDuration(t, now.Add(2*time.Minute), leaseByKind[model.MigrationEventKindEvent], time.Second,
		"event job keeps base lease (2m)")

	// ReleaseClaim:归还认领,attempt 回退不消耗重试预算。
	var claimedEvent *model.MigrationEventJob
	for _, j := range claimed {
		if j.ID == eventJob.ID {
			claimedEvent = j
		}
	}
	require.NotNil(t, claimedEvent)
	require.Equal(t, 1, claimedEvent.Attempt)
	require.NoError(t, r.ReleaseClaim(ctx, claimedEvent.ID, claimedEvent.Owner, claimedEvent.Attempt))
	var stored model.MigrationEventJob
	require.NoError(t, db.First(&stored, claimedEvent.ID).Error)
	require.Equal(t, model.MigrationEventStatusPending, stored.Status)
	require.Equal(t, 0, stored.Attempt)
	require.Empty(t, stored.Owner)
	require.Nil(t, stored.LeaseUntil)
	require.Nil(t, stored.NextAttemptAt)
	require.Empty(t, stored.LastError)
}

func TestMigrationRepoRepositoryListActiveAndBySource(t *testing.T) {
	db := setupMigrationMetadataDB(t)
	r := NewMigrationRepoRepository(db)
	ctx := context.Background()

	mk := func(campaignID uint, src, state string) {
		require.NoError(t, r.Create(ctx, &model.MigrationRepo{
			CampaignID: campaignID, SourceRepoKey: src,
			TargetOwner: "dst", TargetName: "repo", State: state,
		}))
	}
	mk(1, "acme/a", model.MigrationPhaseDualWrite)
	mk(1, "acme/b", model.MigrationPhaseVerifying)
	mk(1, "acme/c", model.MigrationPhaseCutover)
	mk(1, "acme/d", model.MigrationRepoStatePending)
	mk(1, "acme/e", model.MigrationPhaseCompleted)
	mk(1, "acme/f", model.MigrationPhaseRolledBack)
	mk(2, "acme/a", model.MigrationPhaseDualWrite)

	active, err := r.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, active, 4)
	for _, mr := range active {
		require.Contains(t, []string{
			model.MigrationPhaseDualWrite, model.MigrationPhaseVerifying, model.MigrationPhaseCutover,
		}, mr.State)
	}

	bySource, err := r.ListBySourceRepo(ctx, "acme/a")
	require.NoError(t, err)
	require.Len(t, bySource, 2)
	require.Equal(t, uint(1), bySource[0].CampaignID)
	require.Equal(t, uint(2), bySource[1].CampaignID)

	none, err := r.ListBySourceRepo(ctx, "acme/missing")
	require.NoError(t, err)
	require.Empty(t, none)
}

func TestMigrationEventJobRepositoryStaleClaimFence(t *testing.T) {
	db := setupMigrationMetadataDB(t)
	r := NewMigrationEventJobRepository(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	job := &model.MigrationEventJob{
		CampaignID: 1, RepoID: 1, Kind: model.MigrationEventKindEvent,
		ObjectType: model.MigrationObjectIssue, SourceKey: "fence",
	}
	require.NoError(t, r.EnqueueSweep(ctx, job))
	first, err := r.ClaimDue(ctx, "worker-a", now, 30*time.Second, 1)
	require.NoError(t, err)
	require.Len(t, first, 1)
	// 租约过期后被 worker-b 接管(attempt=2)。
	second, err := r.ClaimDue(ctx, "worker-b", now.Add(31*time.Second), 30*time.Second, 1)
	require.NoError(t, err)
	require.Len(t, second, 1)
	require.Equal(t, 2, second[0].Attempt)

	// 旧认领者 worker-a(attempt=1)的 Complete/Release/Requeue 必须全部 no-op。
	require.NoError(t, r.Complete(ctx, job.ID, "worker-a", 1))
	require.NoError(t, r.ReleaseClaim(ctx, job.ID, "worker-a", 1))
	require.NoError(t, r.RequeueOrExhaust(ctx, job.ID, "worker-a", 1, errors.New("stale"), now.Add(32*time.Second)))
	var got model.MigrationEventJob
	require.NoError(t, db.First(&got, job.ID).Error)
	require.Equal(t, model.MigrationEventStatusRunning, got.Status)
	require.Equal(t, "worker-b", got.Owner)
	require.Equal(t, 2, got.Attempt)

	require.NoError(t, r.Complete(ctx, job.ID, "worker-b", 2))
	require.NoError(t, db.First(&got, job.ID).Error)
	require.Equal(t, model.MigrationEventStatusSucceeded, got.Status)
}
