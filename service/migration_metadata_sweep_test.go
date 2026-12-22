package service

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/redisx/distlock"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/model"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
	sdkprov "github.com/yi-nology/go-git-platform/provider"
)

func sweepMetadataTypes() []string {
	return []string{
		model.MigrationMetadataLabel, model.MigrationMetadataMilestone,
		model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
		model.MigrationMetadataPullRequest, model.MigrationMetadataCRComment,
		model.MigrationMetadataRelease, model.MigrationMetadataProtectedBranch,
		model.MigrationMetadataMember, model.MigrationMetadataSetting,
	}
}

// seedMinimalSweepSource 构造无降级告警的最小源侧样本(覆盖全部回扫类型)。
func seedMinimalSweepSource(fm *fakeMigrationMetadata) {
	fm.seedLabel("src-group", "app", sdkmodel.Label{Name: "bug", Color: "ff0000", Description: "Bug"})
	fm.seedMilestone("src-group", "app", sdkmodel.Milestone{
		Number: "10", Title: "v1.0", Description: "First", State: sdkmodel.MilestoneStateOpen,
	})
	fm.seedIssue("src-group", "app", sdkmodel.Issue{
		Number: "1", Title: "First issue", Body: "issue one", State: sdkmodel.IssueStateOpen,
		Labels: []string{"bug"}, Milestone: &sdkmodel.MilestoneRef{Number: "10", Title: "v1.0"},
	})
	fm.seedIssue("src-group", "app", sdkmodel.Issue{
		Number: "2", Title: "Second issue", Body: "issue two", State: sdkmodel.IssueStateOpen,
	})
	fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 101, Body: "first comment"})
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "1", Title: "Feature one", Description: "cr one", State: sdkmodel.CRStateOpened,
		SourceBranch: "feat/one", TargetBranch: "main", Labels: []string{"bug"},
	})
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "2", Title: "Feature two", Description: "cr two", State: sdkmodel.CRStateOpened,
		SourceBranch: "feat/two", TargetBranch: "main",
	})
	fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 301, Body: "mr note one"})
	fm.seedRelease("src-group", "app", sdkmodel.ReleaseInfo{
		TagName: "v1.0.0", Title: "Release 1.0.0", Body: "notes one",
	})
	fm.seedRelease("src-group", "app", sdkmodel.ReleaseInfo{
		TagName: "v1.1.0", Title: "Release 1.1.0", Body: "notes two",
	})
	fm.seedRepository("src-group", "app", sdkmodel.PlatformRepo{
		Name: "app", Owner: "src-group", Description: "App repo", DefaultBranch: "main", Private: true,
	})
	fm.seedRepository("dst-group", "app", sdkmodel.PlatformRepo{
		Name: "app", Owner: "dst-group", Description: "", DefaultBranch: "main", Private: false,
	})
	fm.seedProtection("src-group", "app", sdkmodel.BranchProtection{
		BranchName: "main", RuleName: "main", RequiredApprovingReviews: 2,
		RequiredStatusChecks: true, Contexts: []string{"ci"},
	})
	fm.seedCollaborator("src-group", "app", "alice", "developer")
}

func setupMigrationSweepFixture(t *testing.T, propagate bool) *migrationParityFixture {
	t.Helper()
	fx := setupMigrationParityFixture(t, sweepMetadataTypes(), map[string]string{"alice": "alice-tgt"})
	seedMinimalSweepSource(fx.fm)
	activateMigrationFixture(t, fx, propagate)
	seedMigrationFixtureTargets(t, fx)
	return fx
}

func parseSweepSummary(t *testing.T, run *model.MigrationRun) migrationSweepSummary {
	t.Helper()
	var summary migrationSweepSummary
	require.NoError(t, json.Unmarshal([]byte(run.Summary), &summary), "summary=%q", run.Summary)
	return summary
}

func countMigrationRuns(t *testing.T, svc *Service, repoID uint, kind string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, svc.db.Model(&model.MigrationRun{}).
		Where("repo_id = ? AND kind = ?", repoID, kind).Count(&n).Error)
	return n
}

func countOutboxTopic(t *testing.T, svc *Service, topic string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, svc.db.Model(&model.OutboxEvent{}).Where("topic = ?", topic).Count(&n).Error)
	return n
}

// TestMigrationSweep_RepairsTargetDriftAndIsIdempotent 覆盖目标侧人工漂移修复、
// MigrationRun 记录、水位推进、无告警不写 drift outbox 与重复回扫幂等。
func TestMigrationSweep_RepairsTargetDriftAndIsIdempotent(t *testing.T) {
	fx := setupMigrationSweepFixture(t, true)
	ctx := context.Background()

	tgtIssue1 := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1").TargetNumber
	tgtComment101 := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "101").TargetNumber
	tgtCR1 := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1").TargetNumber
	tgtNote301 := getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "301").TargetNumber
	tgtRelease100 := getMappingRow(t, fx.svc, model.MigrationObjectRelease, "v1.0.0").TargetNumber

	dst := fx.fm.bucket("dst-group", "app")
	dst.issues[tgtIssue1].Title = "tampered title"
	dst.issues[tgtIssue1].Body = "tampered body"
	commentID, err := strconv.ParseInt(tgtComment101, 10, 64)
	require.NoError(t, err)
	dst.issueComments[tgtIssue1][commentID].Body = "tampered comment"
	dst.crs[tgtCR1].Title = "tampered mr"
	dst.crNotes[tgtCR1][tgtNote301].Body = "tampered note"
	dst.releases[tgtRelease100].Title = "tampered release"
	dst.repo.Description = "tampered description"
	dst.repo.DefaultBranch = "tampered-branch"
	dst.repo.Private = false

	fx.fm.resetCounts()
	require.NoError(t, fx.svc.SweepMigrationRepo(ctx, fx.mr.ID))

	require.Equal(t, "First issue", dst.issues[tgtIssue1].Title)
	require.Equal(t, "issue one", dst.issues[tgtIssue1].Body)
	require.Equal(t, "first comment", dst.issueComments[tgtIssue1][commentID].Body)
	require.Equal(t, "Feature one", dst.crs[tgtCR1].Title)
	require.Equal(t, "mr note one", dst.crNotes[tgtCR1][tgtNote301].Body)
	require.Equal(t, "Release 1.0.0", dst.releases[tgtRelease100].Title)
	require.Equal(t, "App repo", dst.repo.Description)
	require.Equal(t, "main", dst.repo.DefaultBranch)
	require.True(t, dst.repo.Private)
	require.GreaterOrEqual(t, fx.fm.writeCount("UpdateIssue"), 1)
	require.GreaterOrEqual(t, fx.fm.writeCount("UpdateIssueComment"), 1)
	require.GreaterOrEqual(t, fx.fm.writeCount("UpdateCR"), 1)
	require.GreaterOrEqual(t, fx.fm.writeCount("UpdateCRNote"), 1)
	require.GreaterOrEqual(t, fx.fm.writeCount("UpdateRelease"), 1)
	require.GreaterOrEqual(t, fx.fm.writeCount("UpdateRepo"), 1)

	run := latestMigrationRunByKind(t, fx.svc, fx.c.ID, model.MigrationRunKindSweep)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
	require.Equal(t, fx.mr.ID, run.RepoID)
	summary := parseSweepSummary(t, run)
	require.GreaterOrEqual(t, summary.Updated, 3)
	require.Equal(t, summary.WarningCount, len(summary.Warnings))
	require.Greater(t, summary.WarningCount, 0, "target-side drift must emit warnings: %v", summary.Warnings)
	joinedWarnings := strings.Join(summary.Warnings, "\n")
	for _, want := range []string{
		"target_drift issue/1:", "target_drift issue_comment/101:",
		"target_drift pull_request/1:", "target_drift cr_comment/301:",
		"target_drift release/v1.0.0:",
	} {
		require.Contains(t, joinedWarnings, want)
	}
	require.Zero(t, summary.DegradedCount)
	require.EqualValues(t, 1, countOutboxTopic(t, fx.svc, model.OutboxTopicMigrationDrift))

	reloaded, err := fx.svc.migrationRepos.Get(ctx, fx.mr.ID)
	require.NoError(t, err)
	require.NotEmpty(t, reloaded.MetadataWatermark)
	_, err = time.Parse(time.RFC3339, reloaded.MetadataWatermark)
	require.NoError(t, err)

	// 幂等:目标已无漂移时二次回扫不产生目标写入。
	fx.fm.resetCounts()
	require.NoError(t, fx.svc.SweepMigrationRepo(ctx, fx.mr.ID))
	require.Equal(t, 0, fx.fm.totalWrites(), "second sweep must be write-free")
	require.EqualValues(t, 2, countMigrationRuns(t, fx.svc, fx.mr.ID, model.MigrationRunKindSweep))
	run2 := latestMigrationRunByKind(t, fx.svc, fx.c.ID, model.MigrationRunKindSweep)
	summary2 := parseSweepSummary(t, run2)
	require.Zero(t, summary2.Created)
	require.Zero(t, summary2.Updated)
	require.Zero(t, summary2.Deleted)
	require.Zero(t, summary2.WarningCount)
	require.EqualValues(t, 1, countOutboxTopic(t, fx.svc, model.OutboxTopicMigrationDrift),
		"repaired second sweep must not emit another drift outbox")
}

// TestMigrationSweep_DeletePropagationEnabled 覆盖源删除传播:issue/MR 关闭、
// 评论/备注/release 删除,重复回扫幂等。
func TestMigrationSweep_DeletePropagationEnabled(t *testing.T) {
	fx := setupMigrationSweepFixture(t, true)
	ctx := context.Background()

	tgtIssue1 := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1").TargetNumber
	tgtIssue2 := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "2").TargetNumber
	tgtCR1 := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1").TargetNumber
	tgtCR2 := getMappingRow(t, fx.svc, model.MigrationObjectPR, "2").TargetNumber
	tgtComment101 := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "101").TargetNumber
	tgtNote301 := getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "301").TargetNumber
	tgtRelease100 := getMappingRow(t, fx.svc, model.MigrationObjectRelease, "v1.0.0").TargetNumber

	bucket := fx.fm.bucket("src-group", "app")
	delete(bucket.issues, "2")
	delete(bucket.issueComments["1"], int64(101))
	delete(bucket.crs, "2")
	delete(bucket.crNotes["1"], "301")
	delete(bucket.releases, "v1.0.0")

	fx.fm.resetCounts()
	require.NoError(t, fx.svc.SweepMigrationRepo(ctx, fx.mr.ID))

	dst := fx.fm.bucket("dst-group", "app")
	require.Equal(t, sdkmodel.IssueStateClosed, dst.issues[tgtIssue2].State)
	require.Equal(t, sdkmodel.IssueStateOpen, dst.issues[tgtIssue1].State)
	require.Equal(t, sdkmodel.CRStateClosed, dst.crs[tgtCR2].State)
	require.Equal(t, sdkmodel.CRStateOpened, dst.crs[tgtCR1].State)

	require.Nil(t, findFakeCommentByID(fx.fm.issueComments("dst-group", "app", tgtIssue1), tgtComment101))
	require.Nil(t, findFakeCommentByID(fx.fm.crNotes("dst-group", "app", tgtCR1), tgtNote301))
	require.Nil(t, fx.fm.storedRelease("dst-group", "app", tgtRelease100))
	require.NotNil(t, fx.fm.storedRelease("dst-group", "app", "v1.1.0"))

	run := latestMigrationRunByKind(t, fx.svc, fx.c.ID, model.MigrationRunKindSweep)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
	summary := parseSweepSummary(t, run)
	require.GreaterOrEqual(t, summary.Deleted, 3, "deleted comments/notes/release")
	require.GreaterOrEqual(t, summary.Updated, 2, "closed issues/MRs counted as state updates")
	require.Zero(t, summary.WarningCount, "warnings: %v", summary.Warnings)

	fx.fm.resetCounts()
	require.NoError(t, fx.svc.SweepMigrationRepo(ctx, fx.mr.ID))
	require.Equal(t, 0, fx.fm.totalWrites(), "propagated deletes must be idempotent")
}

// TestMigrationSweep_DeletePropagationDisabledWarns 覆盖 propagate_deletes=false:
// 源删除对象保留在目标侧并产生 source_missing 告警;目标多余对象仅告警
// target_drift 不删除;label/milestone/protection/member 源缺失仅告警;
// 告警写 migration.drift outbox。
func TestMigrationSweep_DeletePropagationDisabledWarns(t *testing.T) {
	fx := setupMigrationSweepFixture(t, false)
	ctx := context.Background()

	tgtIssue1 := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1").TargetNumber
	tgtIssue2 := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "2").TargetNumber
	tgtCR2 := getMappingRow(t, fx.svc, model.MigrationObjectPR, "2").TargetNumber
	tgtCR1 := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1").TargetNumber
	tgtComment101 := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "101").TargetNumber
	tgtNote301 := getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "301").TargetNumber
	tgtRelease100 := getMappingRow(t, fx.svc, model.MigrationObjectRelease, "v1.0.0").TargetNumber

	// 目标侧人工多余评论(无 mapping)→ target_drift 告警,不删除。
	fx.fm.seedIssueComment("dst-group", "app", tgtIssue1, sdkmodel.IssueComment{ID: 999, Body: "manual target comment"})

	bucket := fx.fm.bucket("src-group", "app")
	delete(bucket.issues, "2")
	delete(bucket.issueComments["1"], int64(101))
	delete(bucket.crs, "2")
	delete(bucket.crNotes["1"], "301")
	delete(bucket.releases, "v1.0.0")
	delete(bucket.labels, "bug")
	delete(bucket.milestones, "10")
	delete(bucket.protections, "main")
	delete(bucket.collaborators, "alice")

	fx.fm.resetCounts()
	require.NoError(t, fx.svc.SweepMigrationRepo(ctx, fx.mr.ID))

	dst := fx.fm.bucket("dst-group", "app")
	require.Equal(t, sdkmodel.IssueStateOpen, dst.issues[tgtIssue2].State, "issue must be kept")
	require.Equal(t, sdkmodel.CRStateOpened, dst.crs[tgtCR2].State, "MR must be kept")
	require.NotNil(t, findFakeCommentByID(fx.fm.issueComments("dst-group", "app", tgtIssue1), tgtComment101))
	require.NotNil(t, findFakeCommentByID(fx.fm.crNotes("dst-group", "app", tgtCR1), tgtNote301))
	require.NotNil(t, fx.fm.storedRelease("dst-group", "app", tgtRelease100))
	require.NotNil(t, fx.fm.storedLabel("dst-group", "app", "bug"))
	require.GreaterOrEqual(t, fx.fm.milestoneCount("dst-group", "app"), 1)
	require.NotNil(t, fx.fm.storedProtection("dst-group", "app", "main"))
	require.NotNil(t, fx.fm.collaborator("dst-group", "app", "alice-tgt"))
	require.NotNil(t, findFakeCommentByID(fx.fm.issueComments("dst-group", "app", tgtIssue1), "999"),
		"target-only unmapped comment must not be deleted")
	require.Equal(t, 0, fx.fm.writeCount("DeleteIssueComment"))
	require.Equal(t, 0, fx.fm.writeCount("DeleteCRNote"))
	require.Equal(t, 0, fx.fm.writeCount("DeleteRelease"))
	require.Equal(t, 0, fx.fm.writeCount("CloseIssue"))
	require.Equal(t, 0, fx.fm.writeCount("CloseCR"))

	run := latestMigrationRunByKind(t, fx.svc, fx.c.ID, model.MigrationRunKindSweep)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
	summary := parseSweepSummary(t, run)
	require.Greater(t, summary.WarningCount, 0)
	joined := strings.Join(summary.Warnings, "\n")
	for _, want := range []string{
		"source_missing issue/2",
		"source_missing pull_request/2",
		"source_missing issue_comment/101",
		"source_missing cr_comment/301",
		"source_missing release/v1.0.0",
		"source_missing label/bug",
		"source_missing milestone/v1.0",
		"source_missing protected_branch/main",
		"source_missing member/alice",
		"target_drift issue_comment/" + tgtIssue1 + ":999",
	} {
		require.Contains(t, joined, want)
	}
	require.Equal(t, summary.WarningCount, len(summary.Warnings))

	var outbox model.OutboxEvent
	require.NoError(t, fx.svc.db.Where("topic = ?", model.OutboxTopicMigrationDrift).First(&outbox).Error)
	require.Equal(t, "migration:"+fx.c.Key, outbox.TaskKey)
	require.Equal(t, "drift", outbox.Status)
	require.Contains(t, outbox.Payload, "source_missing release/v1.0.0")
}

// TestMigrationScheduleDueMigrationSweeps 覆盖周期回扫调度:到期/未到期、
// 默认间隔、HasActiveSweep 去重、非活动阶段跳过以及 worker 处理 sweep 作业。
func TestMigrationScheduleDueMigrationSweeps(t *testing.T) {
	ctx := context.Background()

	t.Run("enqueues once and worker applies sweep", func(t *testing.T) {
		fx := setupMigrationSweepFixture(t, true)
		now := time.Now().UTC()

		n, err := fx.svc.scheduleDueMigrationSweeps(ctx, now)
		require.NoError(t, err)
		require.Equal(t, 1, n)

		var job model.MigrationEventJob
		require.NoError(t, fx.svc.db.Where("repo_id = ? AND kind = ?", fx.mr.ID, model.MigrationEventKindSweep).First(&job).Error)
		require.Equal(t, fx.c.ID, job.CampaignID)
		require.Equal(t, "repo", job.ObjectType)
		require.Equal(t, strconv.FormatUint(uint64(fx.mr.ID), 10), job.SourceKey)
		require.Equal(t, model.MigrationEventStatusPending, job.Status)
		require.Nil(t, job.EventID)

		active, err := fx.svc.migrationJobs.HasActiveSweep(ctx, fx.mr.ID)
		require.NoError(t, err)
		require.True(t, active)
		n, err = fx.svc.scheduleDueMigrationSweeps(ctx, now)
		require.NoError(t, err)
		require.Equal(t, 0, n, "pending sweep must not be duplicated")

		processed, err := fx.svc.processMigrationJobsOnce(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, processed)
		require.NoError(t, fx.svc.db.First(&job, job.ID).Error)
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
		require.EqualValues(t, 1, countMigrationRuns(t, fx.svc, fx.mr.ID, model.MigrationRunKindSweep))
		reloaded, err := fx.svc.migrationRepos.Get(ctx, fx.mr.ID)
		require.NoError(t, err)
		require.NotEmpty(t, reloaded.MetadataWatermark)
		_, perr := time.Parse(time.RFC3339, reloaded.MetadataWatermark)
		require.NoError(t, perr)

		// 水位刚更新,间隔内不再入队。
		n, err = fx.svc.scheduleDueMigrationSweeps(ctx, time.Now().UTC().Add(10*time.Second))
		require.NoError(t, err)
		require.Equal(t, 0, n)
	})

	t.Run("honors interval and default", func(t *testing.T) {
		fx := setupMigrationSweepFixture(t, true)
		now := time.Now().UTC()
		require.NoError(t, fx.svc.migrationRepos.UpdateFields(ctx, fx.mr.ID, map[string]any{
			"metadata_watermark": now.Format(time.RFC3339),
		}))

		n, err := fx.svc.scheduleDueMigrationSweeps(ctx, now.Add(299*time.Second))
		require.NoError(t, err)
		require.Equal(t, 0, n)
		n, err = fx.svc.scheduleDueMigrationSweeps(ctx, now.Add(301*time.Second))
		require.NoError(t, err)
		require.Equal(t, 1, n)

		// 清掉待执行 sweep,改为自定义 60s 间隔验证策略生效。
		require.NoError(t, fx.svc.db.Where("repo_id = ? AND kind = ?", fx.mr.ID, model.MigrationEventKindSweep).
			Delete(&model.MigrationEventJob{}).Error)
		policy, err := model.ParseMigrationPolicy(fx.c.Policy)
		require.NoError(t, err)
		policy.SweepIntervalSec = 60
		raw, err := policy.Marshal()
		require.NoError(t, err)
		require.NoError(t, fx.svc.migrationCampaigns.UpdateFields(ctx, fx.c.ID, map[string]any{"policy": raw}))

		n, err = fx.svc.scheduleDueMigrationSweeps(ctx, now.Add(59*time.Second))
		require.NoError(t, err)
		require.Equal(t, 0, n)
		n, err = fx.svc.scheduleDueMigrationSweeps(ctx, now.Add(61*time.Second))
		require.NoError(t, err)
		require.Equal(t, 1, n)
	})

	t.Run("skips inactive campaign phase", func(t *testing.T) {
		fx := setupMigrationSweepFixture(t, true)
		require.NoError(t, fx.svc.migrationCampaigns.UpdateFields(ctx, fx.c.ID, map[string]any{
			"phase": model.MigrationPhaseCompleted,
		}))
		n, err := fx.svc.scheduleDueMigrationSweeps(ctx, time.Now().UTC())
		require.NoError(t, err)
		require.Equal(t, 0, n)
	})

	t.Run("skips empty metadata types", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, nil, true)
		n, err := fx.svc.scheduleDueMigrationSweeps(ctx, time.Now().UTC())
		require.NoError(t, err)
		require.Equal(t, 0, n)
	})
}

// TestMigrationSweepPhaseNoop 覆盖阶段不允许时 SweepMigrationRepo no-op、
// 不记录 run、不推进水位,以及不存在仓库返回 ErrMigrationNotFound。
func TestMigrationSweepPhaseNoop(t *testing.T) {
	fx := setupMigrationSweepFixture(t, true)
	ctx := context.Background()

	require.NoError(t, fx.svc.migrationCampaigns.UpdateFields(ctx, fx.c.ID, map[string]any{
		"phase": model.MigrationPhaseCompleted,
	}))
	runsBefore := countMigrationRuns(t, fx.svc, fx.mr.ID, model.MigrationRunKindSweep)
	require.NoError(t, fx.svc.SweepMigrationRepo(ctx, fx.mr.ID))
	require.Equal(t, runsBefore, countMigrationRuns(t, fx.svc, fx.mr.ID, model.MigrationRunKindSweep))

	err := fx.svc.SweepMigrationRepo(ctx, 999999)
	require.ErrorIs(t, err, ErrMigrationNotFound)
}

// TestMigrationSweep_DegradedNotesDoNotPublishDrift 验证降级说明与 drift 告警
// 分离:仅有 degraded(如 release assets)时不写 migration.drift outbox。
func TestMigrationSweep_DegradedNotesDoNotPublishDrift(t *testing.T) {
	fx := setupMigrationSweepFixture(t, true)
	ctx := context.Background()

	fx.fm.seedRelease("src-group", "app", sdkmodel.ReleaseInfo{
		TagName: "v2.0.0", Title: "Release 2.0.0", Body: "with assets",
		Assets: []*sdkmodel.ReleaseAsset{{Name: "app.tar.gz"}},
	})
	require.NoError(t, fx.svc.SweepMigrationRepo(ctx, fx.mr.ID))

	run := latestMigrationRunByKind(t, fx.svc, fx.c.ID, model.MigrationRunKindSweep)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
	summary := parseSweepSummary(t, run)
	require.Zero(t, summary.WarningCount)
	require.Empty(t, summary.Warnings)
	require.Greater(t, summary.DegradedCount, 0)
	require.Equal(t, summary.DegradedCount, len(summary.Degraded))
	require.Contains(t, strings.Join(summary.Degraded, "\n"), "release assets not replicated")
	require.Zero(t, countOutboxTopic(t, fx.svc, model.OutboxTopicMigrationDrift),
		"degraded notes alone must not publish drift outbox")
}

// TestMigrationSweep_CampaignLockSerialization 验证回扫调度与执行使用活动锁:
// 跨实例锁冲突时调度跳过该仓库、回扫返回冲突错误;同实例并发回扫按锁串行。
func TestMigrationSweep_CampaignLockSerialization(t *testing.T) {
	ctx := context.Background()

	t.Run("cross-instance conflict skips schedule and sweep returns conflict", func(t *testing.T) {
		fx := setupMigrationSweepFixture(t, true)
		fx.svc.migrationLocker = fakeRemoteLocker{err: distlock.ErrLockNotAcquired}

		n, err := fx.svc.scheduleDueMigrationSweeps(ctx, time.Now().UTC())
		require.NoError(t, err, "conflict on one campaign must skip repo without error")
		require.Equal(t, 0, n)
		require.EqualValues(t, 0, countMigrationJobs(t, fx.svc))

		err = fx.svc.SweepMigrationRepo(ctx, fx.mr.ID)
		require.ErrorIs(t, err, ErrMigrationConflict)
	})

	t.Run("same-instance sweep waits for campaign lock", func(t *testing.T) {
		fx := setupMigrationSweepFixture(t, true)
		release, err := fx.svc.lockMigrationCampaign(ctx, fx.c.ID)
		require.NoError(t, err)

		done := make(chan error, 1)
		async.GoSafe(func() { done <- fx.svc.SweepMigrationRepo(ctx, fx.mr.ID) })
		select {
		case serr := <-done:
			release()
			t.Fatalf("sweep should wait for campaign lock, returned %v", serr)
		case <-time.After(40 * time.Millisecond):
		}
		release()
		select {
		case serr := <-done:
			require.NoError(t, serr)
		case <-time.After(5 * time.Second):
			t.Fatal("sweep did not finish after campaign lock release")
		}
		require.EqualValues(t, 1, countMigrationRuns(t, fx.svc, fx.mr.ID, model.MigrationRunKindSweep))
	})
}

// TestMigrationSweep_ToleratesStaleTargetParentNotFound 验证遍历保留映射的
// 陈旧目标父对象时 ListIssueComments 返回 not-found 不会中断整次回扫。
func TestMigrationSweep_ToleratesStaleTargetParentNotFound(t *testing.T) {
	fx := setupMigrationSweepFixture(t, true)
	ctx := context.Background()

	bucket := fx.fm.bucket("src-group", "app")
	delete(bucket.issues, "1")
	delete(bucket.issues, "2")
	fx.fm.setMethodError("ListIssueComments", sdkprov.ErrNotFound)

	require.NoError(t, fx.svc.SweepMigrationRepo(ctx, fx.mr.ID))
	run := latestMigrationRunByKind(t, fx.svc, fx.c.ID, model.MigrationRunKindSweep)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
}
