package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/oekit/pkg/errors"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/migration"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
)

type migrationSeedFixture struct {
	svc     *Service
	meta    *fakeMigrationMetadata
	c       *model.MigrationCampaign
	policy  model.MigrationPolicy
	mr      *model.MigrationRepo
	srcPlat *model.Platform
	tgtPlat *model.Platform
	srcRepo *model.Repo
	tgtRepo *model.Repo
}

func setupMigrationSeedFixture(t *testing.T, metadataTypes []string, memberMap map[string]string) *migrationSeedFixture {
	t.Helper()
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	srcPlat, tgtPlat, srcRepo := seedMigrationPlatforms(t, svc)
	tgtRepo := &model.Repo{
		Key: "dst/app", ProjectID: 1, Name: "app", PlatformID: tgtPlat.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "dst-group", PlatformRepo: "app",
	}
	require.NoError(t, svc.db.Create(tgtRepo).Error)

	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m2", SourcePlatformID: srcPlat.ID, TargetPlatformID: tgtPlat.ID,
		MetadataTypes: metadataTypes, CallbackURL: "https://ferry.example/hook",
	})
	require.NoError(t, err)
	policy, err := model.ParseMigrationPolicy(c.Policy)
	require.NoError(t, err)
	if memberMap != nil {
		policy.MemberMap = memberMap
	}
	mr, err := svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: srcRepo.Key, TargetOwner: "dst-group", TargetName: "app",
	})
	require.NoError(t, err)
	require.NoError(t, svc.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{"target_repo_key": tgtRepo.Key}))
	mr.TargetRepoKey = tgtRepo.Key

	return &migrationSeedFixture{
		svc:     svc,
		meta:    svc.migMeta.(*fakeMigrationMetadata),
		c:       c,
		policy:  policy,
		mr:      mr,
		srcPlat: srcPlat,
		tgtPlat: tgtPlat,
		srcRepo: srcRepo,
		tgtRepo: tgtRepo,
	}
}

func (fx *migrationSeedFixture) seed(t *testing.T) (*metaSync, error) {
	t.Helper()
	return fx.svc.runSeedRepoMetadata(context.Background(), fx.c, fx.policy, fx.mr,
		fx.srcPlat, fx.tgtPlat, fx.srcRepo, fx.tgtRepo)
}

func getMappingRow(t *testing.T, svc *Service, objType, sourceNumber string) *model.MigrationMapping {
	t.Helper()
	m, err := svc.migrationMappings.Find(model.PlatformTypeGitLab, "src-group/app", objType, sourceNumber)
	require.NoError(t, err)
	return m
}

func assertMappingAbsent(t *testing.T, svc *Service, objType, sourceNumber string) {
	t.Helper()
	_, err := svc.migrationMappings.Find(model.PlatformTypeGitLab, "src-group/app", objType, sourceNumber)
	require.ErrorIs(t, err, repository.ErrNotFound)
}

func seedMappingRow(t *testing.T, svc *Service, campaignID uint, objType, sourceNumber, targetNumber, status string) {
	t.Helper()
	m := &model.MigrationMapping{
		CampaignID:     campaignID,
		SourcePlatform: model.PlatformTypeGitLab,
		SourceRepo:     "src-group/app",
		ObjectType:     objType,
		SourceNumber:   sourceNumber,
		TargetPlatform: model.PlatformTypeGitLab,
		TargetRepo:     "dst-group/app",
		TargetNumber:   targetNumber,
		Status:         status,
	}
	require.NoError(t, svc.migrationMappings.Save(m))
}

func seedPendingMappingRow(t *testing.T, svc *Service, campaignID uint, objType, sourceNumber, targetNumber string) {
	t.Helper()
	seedMappingRow(t, svc, campaignID, objType, sourceNumber, targetNumber, model.MigrationMappingPending)
}

func seedFailedMappingRow(t *testing.T, svc *Service, campaignID uint, objType, sourceNumber string) {
	t.Helper()
	seedMappingRow(t, svc, campaignID, objType, sourceNumber, "", model.MigrationMappingFailed)
}

func TestSeedRepoMetadata_LabelsMilestonesIssuesComments(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{
		model.MigrationMetadataLabel, model.MigrationMetadataMilestone,
		model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
	}, map[string]string{"alice": "bob"})
	fm := fx.meta

	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)

	fm.seedLabel("src-group", "app", sdkmodel.Label{Name: "bug", Color: "ff0000", Description: "Bug label"})
	fm.seedLabel("src-group", "app", sdkmodel.Label{Name: "enhancement", Color: "00ff00"})
	fm.seedMilestone("src-group", "app", sdkmodel.Milestone{
		Number: "10", Title: "v1.0", Description: "First release", State: sdkmodel.MilestoneStateOpen,
	})
	fm.seedMilestone("src-group", "app", sdkmodel.Milestone{
		Number: "11", Title: "v2.0", State: sdkmodel.MilestoneStateClosed,
	})
	srcIssue1 := fm.seedIssue("src-group", "app", sdkmodel.Issue{
		Number: "1", Title: "First issue", Body: "hello", State: sdkmodel.IssueStateOpen,
		Labels: []string{"enhancement", "bug"}, Assignees: []string{"alice", "carol"},
		Milestone: &sdkmodel.MilestoneRef{Number: "10", Title: "v1.0"}, UpdatedAt: t1,
	})
	srcIssue2 := fm.seedIssue("src-group", "app", sdkmodel.Issue{
		Number: "2", Title: "Second issue", Body: "bye", State: sdkmodel.IssueStateClosed,
		Labels: []string{"bug"}, Assignees: []string{"dave"}, UpdatedAt: t2,
	})
	// GitHub 风格:issue 列表混入 PR,必须被过滤。
	fm.seedIssue("src-group", "app", sdkmodel.Issue{
		Number: "3", Title: "A pull request", IsPullRequest: true,
	})
	fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{
		ID: 101, Body: "first comment", UpdatedAt: t1,
	})
	fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{
		ID: 102, Body: "system note", System: true,
	})
	fm.seedIssueComment("src-group", "app", "2", sdkmodel.IssueComment{
		ID: 201, Body: "second comment", UpdatedAt: t2,
	})

	// 目标侧成员:bob 与 dave 存在,carol 不存在。
	fm.seedCollaborator("dst-group", "app", "bob", "developer")
	fm.seedCollaborator("dst-group", "app", "dave", "reporter")

	e, err := fx.seed(t)
	require.NoError(t, err)
	require.NotEmpty(t, e.degraded, "carol must be reported as degraded assignee")
	require.Contains(t, e.degraded[0], "carol")

	// 标签:同名创建,映射回填。
	require.Equal(t, 2, fm.labelCount("dst-group", "app"))
	bug := fm.storedLabel("dst-group", "app", "bug")
	require.NotNil(t, bug)
	require.Equal(t, "ff0000", bug.Color)
	require.Equal(t, "Bug label", bug.Description)
	require.NotNil(t, fm.storedLabel("dst-group", "app", "enhancement"))

	for _, name := range []string{"bug", "enhancement"} {
		m := getMappingRow(t, fx.svc, model.MigrationObjectLabel, name)
		require.Equal(t, model.MigrationMappingConverged, m.Status)
		require.Equal(t, fx.c.ID, m.CampaignID)
		require.Equal(t, model.PlatformTypeGitLab, m.SourcePlatform)
		require.Equal(t, "src-group/app", m.SourceRepo)
		require.Equal(t, model.PlatformTypeGitLab, m.TargetPlatform)
		require.Equal(t, "dst-group/app", m.TargetRepo)
		require.Equal(t, name, m.TargetNumber)
		require.NotEmpty(t, m.ContentFingerprint)
		require.NotNil(t, m.MigratedAt)
	}

	// 里程碑:源 v1/v2 按 Title 映射到目标编号;closed 状态收敛。
	require.Equal(t, 2, fm.milestoneCount("dst-group", "app"))
	mV1 := getMappingRow(t, fx.svc, model.MigrationObjectMilestone, "v1.0")
	mV2 := getMappingRow(t, fx.svc, model.MigrationObjectMilestone, "v2.0")
	require.Equal(t, model.MigrationMappingConverged, mV1.Status)
	require.Equal(t, fx.c.ID, mV1.CampaignID)
	require.NotEmpty(t, mV1.TargetNumber)
	targetV1 := fm.storedMilestone("dst-group", "app", mV1.TargetNumber)
	require.NotNil(t, targetV1)
	require.Equal(t, "v1.0", targetV1.Title)
	require.Equal(t, "First release", targetV1.Description)
	require.Equal(t, sdkmodel.MilestoneStateOpen, targetV1.State)
	targetV2 := fm.storedMilestone("dst-group", "app", mV2.TargetNumber)
	require.NotNil(t, targetV2)
	require.Equal(t, "v2.0", targetV2.Title)
	require.Equal(t, sdkmodel.MilestoneStateClosed, targetV2.State)

	// Issue:PR 被过滤,其余 2 条创建并回填编号。
	require.Equal(t, 2, fm.issueCount("dst-group", "app"))
	mIssue1 := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1")
	require.Equal(t, model.MigrationMappingConverged, mIssue1.Status)
	require.Equal(t, fx.c.ID, mIssue1.CampaignID)
	require.NotEmpty(t, mIssue1.TargetNumber)
	require.Equal(t, t1, mIssue1.SourceUpdatedAt)
	require.Equal(t, migration.IssueFingerprint(srcIssue1), mIssue1.ContentFingerprint)
	require.NotNil(t, mIssue1.MigratedAt)

	tgtIssue1 := fm.storedIssue("dst-group", "app", mIssue1.TargetNumber)
	require.NotNil(t, tgtIssue1)
	require.Equal(t, "First issue", tgtIssue1.Title)
	require.Equal(t, "hello", tgtIssue1.Body)
	require.Equal(t, sdkmodel.IssueStateOpen, tgtIssue1.State)
	require.ElementsMatch(t, []string{"bug", "enhancement"}, tgtIssue1.Labels)
	require.Equal(t, []string{"bob"}, tgtIssue1.Assignees, "alice must map through member_map; carol is unmapped")
	require.NotNil(t, tgtIssue1.Milestone)
	require.Equal(t, mV1.TargetNumber, tgtIssue1.Milestone.Number)

	mIssue2 := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "2")
	require.Equal(t, model.MigrationMappingConverged, mIssue2.Status)
	require.Equal(t, t2, mIssue2.SourceUpdatedAt)
	require.Equal(t, migration.IssueFingerprint(srcIssue2), mIssue2.ContentFingerprint)
	tgtIssue2 := fm.storedIssue("dst-group", "app", mIssue2.TargetNumber)
	require.NotNil(t, tgtIssue2)
	require.Equal(t, sdkmodel.IssueStateClosed, tgtIssue2.State)
	require.Equal(t, []string{"bug"}, tgtIssue2.Labels)
	require.Equal(t, []string{"dave"}, tgtIssue2.Assignees, "same-name target member fallback")
	require.Nil(t, tgtIssue2.Milestone)

	assertMappingAbsent(t, fx.svc, model.MigrationObjectIssue, "3")

	// Issue 评论:system 跳过;映射 key = 源 comment ID。
	comments1 := fm.issueComments("dst-group", "app", mIssue1.TargetNumber)
	require.Len(t, comments1, 1)
	require.Equal(t, "first comment", comments1[0].Body)
	mComment101 := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "101")
	require.Equal(t, model.MigrationMappingConverged, mComment101.Status)
	require.Equal(t, fx.c.ID, mComment101.CampaignID)
	require.Equal(t, "1", mComment101.TargetNumber)
	require.Equal(t, t1, mComment101.SourceUpdatedAt)
	assertMappingAbsent(t, fx.svc, model.MigrationObjectIssueComment, "102")

	comments2 := fm.issueComments("dst-group", "app", mIssue2.TargetNumber)
	require.Len(t, comments2, 1)
	require.Equal(t, "second comment", comments2[0].Body)
	mComment201 := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "201")
	require.Equal(t, model.MigrationMappingConverged, mComment201.Status)
	require.NotEmpty(t, mComment201.TargetNumber)
}

func TestSeedRepoMetadata_IdempotentRerunAndConvergence(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{
		model.MigrationMetadataLabel, model.MigrationMetadataMilestone,
		model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
	}, nil)
	fm := fx.meta

	fm.seedLabel("src-group", "app", sdkmodel.Label{Name: "bug", Color: "ff0000"})
	fm.seedMilestone("src-group", "app", sdkmodel.Milestone{Number: "1", Title: "v1", State: sdkmodel.MilestoneStateOpen})
	fm.seedIssue("src-group", "app", sdkmodel.Issue{
		Number: "1", Title: "old title", Body: "body", State: sdkmodel.IssueStateOpen,
		Labels: []string{"bug"}, Assignees: []string{"alice"},
		Milestone: &sdkmodel.MilestoneRef{Number: "1", Title: "v1"},
	})
	fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 301, Body: "hello"})
	fm.seedCollaborator("dst-group", "app", "alice", "read")

	_, err := fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 1, fm.writeCount("CreateLabel"))
	require.Equal(t, 1, fm.writeCount("CreateMilestone"))
	require.Equal(t, 1, fm.writeCount("CreateIssue"))
	require.Equal(t, 1, fm.writeCount("CreateIssueComment"))
	require.Equal(t, 4, fm.totalWrites(), "first seed must only create the four source objects")
	require.Equal(t, 1, fm.issueCount("dst-group", "app"))

	// 第二次 seed:零写入。
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 4, fm.totalWrites(), "re-running seed must be idempotent")
	require.Equal(t, 1, fm.issueCount("dst-group", "app"))

	// 修改源 title 后重跑:只触发一次 UpdateIssue。
	srcIssue := fm.storedIssue("src-group", "app", "1")
	require.NotNil(t, srcIssue)
	srcIssue.Title = "new title"
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 1, fm.writeCount("UpdateIssue"))
	require.Equal(t, 5, fm.totalWrites())
	require.Equal(t, 1, fm.issueCount("dst-group", "app"))
	tgtIssue := fm.storedIssue("dst-group", "app", "1")
	require.NotNil(t, tgtIssue)
	require.Equal(t, "new title", tgtIssue.Title)
	require.Equal(t, []string{"alice"}, tgtIssue.Assignees)
	require.NotNil(t, tgtIssue.Milestone)
	require.Equal(t, "1", tgtIssue.Milestone.Number)

	// 源关闭 → CloseIssue 一次。
	srcIssue.State = sdkmodel.IssueStateClosed
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 1, fm.writeCount("CloseIssue"))
	require.Equal(t, 6, fm.totalWrites())
	require.Equal(t, sdkmodel.IssueStateClosed, fm.storedIssue("dst-group", "app", "1").State)

	// 评论正文修改 → UpdateIssueComment 一次。
	srcComment := fm.storedIssueComment("src-group", "app", "1", 301)
	require.NotNil(t, srcComment)
	srcComment.Body = "hello updated"
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 1, fm.writeCount("UpdateIssueComment"))
	require.Equal(t, 7, fm.totalWrites())
	comments := fm.issueComments("dst-group", "app", "1")
	require.Len(t, comments, 1)
	require.Equal(t, "hello updated", comments[0].Body)

	// 稳态:再跑无任何写。
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 7, fm.totalWrites(), "steady state rerun must not write")

	rows, err := fx.svc.migrationMappings.ListByCampaign(context.Background(), fx.c.ID)
	require.NoError(t, err)
	require.Len(t, rows, 4)
	for _, row := range rows {
		require.Equal(t, model.MigrationMappingConverged, row.Status, "object %s/%s", row.ObjectType, row.SourceNumber)
	}
}

func TestSeedRepoMetadata_PendingMappingResume(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{
		model.MigrationMetadataLabel, model.MigrationMetadataMilestone,
		model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
	}, nil)
	fm := fx.meta

	fm.seedLabel("src-group", "app", sdkmodel.Label{Name: "bug", Color: "ff0000"})
	fm.seedMilestone("src-group", "app", sdkmodel.Milestone{Number: "1", Title: "v1"})
	fm.seedIssue("src-group", "app", sdkmodel.Issue{
		Number: "1", Title: "Issue one", Body: "body", State: sdkmodel.IssueStateOpen,
		Labels: []string{"bug"}, Milestone: &sdkmodel.MilestoneRef{Number: "1", Title: "v1"},
	})
	fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 101, Body: "comment body"})

	// 目标侧已有对象(上次运行崩溃前已创建,映射仍是 pending 未回填编号)。
	fm.seedLabel("dst-group", "app", sdkmodel.Label{Name: "bug", Color: "ff0000"})
	fm.seedMilestone("dst-group", "app", sdkmodel.Milestone{Number: "9", Title: "v1"})
	fm.seedIssue("dst-group", "app", sdkmodel.Issue{
		Number: "5", Title: "Issue one", Body: "body", State: sdkmodel.IssueStateOpen,
		Labels: []string{"bug"}, Milestone: &sdkmodel.MilestoneRef{Number: "9", Title: "v1"},
	})
	fm.seedIssueComment("dst-group", "app", "5", sdkmodel.IssueComment{ID: 50, Body: "comment body"})

	seedPendingMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectLabel, "bug", "")
	seedPendingMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectMilestone, "v1", "")
	seedPendingMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectIssue, "1", "")
	seedPendingMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectIssueComment, "101", "")

	_, err := fx.seed(t)
	require.NoError(t, err)

	require.Equal(t, 0, fm.writeCount("CreateLabel"))
	require.Equal(t, 0, fm.writeCount("CreateMilestone"))
	require.Equal(t, 0, fm.writeCount("CreateIssue"))
	require.Equal(t, 0, fm.writeCount("CreateIssueComment"))
	require.Equal(t, 0, fm.totalWrites(), "pending mapping resume must not create or update target objects")

	require.Equal(t, 1, fm.labelCount("dst-group", "app"))
	require.Equal(t, 1, fm.milestoneCount("dst-group", "app"))
	require.Equal(t, 1, fm.issueCount("dst-group", "app"))

	mLabel := getMappingRow(t, fx.svc, model.MigrationObjectLabel, "bug")
	require.Equal(t, model.MigrationMappingConverged, mLabel.Status)
	require.Equal(t, "bug", mLabel.TargetNumber)
	mMilestone := getMappingRow(t, fx.svc, model.MigrationObjectMilestone, "v1")
	require.Equal(t, model.MigrationMappingConverged, mMilestone.Status)
	require.Equal(t, "9", mMilestone.TargetNumber)
	mIssue := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1")
	require.Equal(t, model.MigrationMappingConverged, mIssue.Status)
	require.Equal(t, "5", mIssue.TargetNumber)
	mComment := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "101")
	require.Equal(t, model.MigrationMappingConverged, mComment.Status)
	require.Equal(t, "50", mComment.TargetNumber)
}

func TestSeedRepoMetadata_AdoptedIssueConvergeFailureRetryNoDuplicate(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataIssue}, nil)
	fm := fx.meta

	fm.seedLabel("src-group", "app", sdkmodel.Label{Name: "bug", Color: "ff0000"})
	fm.seedIssue("src-group", "app", sdkmodel.Issue{
		Number: "1", Title: "Issue one", Body: "body", State: sdkmodel.IssueStateOpen,
		Labels: []string{"bug"},
	})
	// 目标侧已有同标题/正文 issue #5(上次创建后未回填编号),但 labels 不一致,
	// 收养后的收敛需要调用 UpdateIssue。
	fm.seedIssue("dst-group", "app", sdkmodel.Issue{
		Number: "5", Title: "Issue one", Body: "body", State: sdkmodel.IssueStateOpen,
	})
	seedPendingMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectIssue, "1", "")
	fm.setMethodError("UpdateIssue", errors.New("boom converge update"))

	_, err := fx.seed(t)
	require.Error(t, err)
	require.Contains(t, err.Error(), "boom converge update")

	failed := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1")
	require.Equal(t, model.MigrationMappingFailed, failed.Status)
	require.Equal(t, "5", failed.TargetNumber, "adopted target number must be persisted before convergence")
	require.Equal(t, 1, fm.issueCount("dst-group", "app"))

	fm.clearMethodError("UpdateIssue")
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 0, fm.writeCount("CreateIssue"), "retry after adopted converge failure must not create a duplicate issue")
	require.Equal(t, 1, fm.writeCount("UpdateIssue"))
	require.Equal(t, 1, fm.issueCount("dst-group", "app"))
	tgt := fm.storedIssue("dst-group", "app", "5")
	require.NotNil(t, tgt)
	require.Equal(t, []string{"bug"}, tgt.Labels)
	converged := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1")
	require.Equal(t, model.MigrationMappingConverged, converged.Status)
	require.Equal(t, "5", converged.TargetNumber)
}

func TestSeedRepoMetadata_FailedEmptyTargetRetryAdoption(t *testing.T) {
	t.Run("issue", func(t *testing.T) {
		fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataIssue}, nil)
		fm := fx.meta
		fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Issue one", Body: "body"})
		// 上次 CreateIssue 报错但平台侧已创建目标 issue #5;映射 failed 且 target_number 为空。
		fm.seedIssue("dst-group", "app", sdkmodel.Issue{Number: "5", Title: "Issue one", Body: "body"})
		seedFailedMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectIssue, "1")

		_, err := fx.seed(t)
		require.NoError(t, err)
		require.Equal(t, 0, fm.writeCount("CreateIssue"), "failed-empty-target retry must adopt existing target issue")
		require.Equal(t, 1, fm.issueCount("dst-group", "app"))
		row := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1")
		require.Equal(t, model.MigrationMappingConverged, row.Status)
		require.Equal(t, "5", row.TargetNumber)
	})

	t.Run("comment", func(t *testing.T) {
		fx := setupMigrationSeedFixture(t, []string{
			model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
		}, nil)
		fm := fx.meta
		fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Issue one", Body: "body"})
		fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 101, Body: "comment body"})
		fm.seedIssue("dst-group", "app", sdkmodel.Issue{Number: "5", Title: "Issue one", Body: "body"})
		// 上次 CreateIssueComment 报错但目标评论已创建(ID 50);映射 failed 且 target_number 为空。
		fm.seedIssueComment("dst-group", "app", "5", sdkmodel.IssueComment{ID: 50, Body: "comment body"})
		seedMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectIssue, "1", "5", model.MigrationMappingConverged)
		seedFailedMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectIssueComment, "101")

		_, err := fx.seed(t)
		require.NoError(t, err)
		require.Equal(t, 0, fm.writeCount("CreateIssue"))
		require.Equal(t, 0, fm.writeCount("CreateIssueComment"), "failed-empty-target retry must adopt existing target comment")
		require.Equal(t, 1, fm.issueCount("dst-group", "app"))
		comments := fm.issueComments("dst-group", "app", "5")
		require.Len(t, comments, 1)
		row := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "101")
		require.Equal(t, model.MigrationMappingConverged, row.Status)
		require.Equal(t, "50", row.TargetNumber)
	})
}

func TestSeedRepoMetadata_ErrorPropagationAndRetry(t *testing.T) {
	ctx := context.Background()

	t.Run("create failure marks mapping failed and retries", func(t *testing.T) {
		fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataLabel}, nil)
		fm := fx.meta
		fm.seedLabel("src-group", "app", sdkmodel.Label{Name: "bug", Color: "ff0000"})
		fm.setMethodError("CreateLabel", errors.New("boom create label"))

		err := fx.svc.seedRepoMetadata(ctx, fx.c, fx.policy, fx.mr,
			fx.srcPlat, fx.tgtPlat, fx.srcRepo, fx.tgtRepo)
		require.Error(t, err)
		require.Contains(t, err.Error(), "boom create label")

		failed := getMappingRow(t, fx.svc, model.MigrationObjectLabel, "bug")
		require.Equal(t, model.MigrationMappingFailed, failed.Status)
		require.Contains(t, failed.LastError, "boom create label")
		require.Equal(t, 0, fm.labelCount("dst-group", "app"))

		fm.clearMethodError("CreateLabel")
		require.NoError(t, fx.svc.seedRepoMetadata(ctx, fx.c, fx.policy, fx.mr,
			fx.srcPlat, fx.tgtPlat, fx.srcRepo, fx.tgtRepo))
		require.Equal(t, 1, fm.labelCount("dst-group", "app"))
		require.Equal(t, 1, fm.writeCount("CreateLabel"))
		converged := getMappingRow(t, fx.svc, model.MigrationObjectLabel, "bug")
		require.Equal(t, model.MigrationMappingConverged, converged.Status)
		require.Empty(t, converged.LastError)
	})

	t.Run("missing metadata adapter", func(t *testing.T) {
		fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataLabel}, nil)
		fx.svc.migMeta = nil
		err := fx.svc.seedRepoMetadata(ctx, fx.c, fx.policy, fx.mr,
			fx.srcPlat, fx.tgtPlat, fx.srcRepo, fx.tgtRepo)
		require.Error(t, err)
		require.Contains(t, err.Error(), "not configured")
	})

	t.Run("source list failure propagates", func(t *testing.T) {
		fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataIssue}, nil)
		fm := fx.meta
		fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Issue"})
		fm.setMethodError("ListIssues", errors.New("boom list issues"))
		err := fx.svc.seedRepoMetadata(ctx, fx.c, fx.policy, fx.mr,
			fx.srcPlat, fx.tgtPlat, fx.srcRepo, fx.tgtRepo)
		require.Error(t, err)
		require.Contains(t, err.Error(), "boom list issues")
		require.Equal(t, 0, fm.issueCount("dst-group", "app"))
	})

	t.Run("target member set unavailable degrades assignee", func(t *testing.T) {
		fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataIssue}, nil)
		fm := fx.meta
		fm.seedIssue("src-group", "app", sdkmodel.Issue{
			Number: "1", Title: "Issue", Assignees: []string{"alice"},
		})
		fm.setMethodError("ListCollaborators", errors.New("collaborators unsupported"))
		e, err := fx.seed(t)
		require.NoError(t, err)
		degraded := strings.Join(e.degraded, "\n")
		require.Contains(t, degraded, "unavailable")
		require.Contains(t, degraded, "alice")
		tgt := fm.storedIssue("dst-group", "app", "1")
		require.NotNil(t, tgt)
		require.Empty(t, tgt.Assignees)
	})

	t.Run("member map applies without target member set", func(t *testing.T) {
		fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataIssue}, map[string]string{"alice": "bob"})
		fm := fx.meta
		fm.seedIssue("src-group", "app", sdkmodel.Issue{
			Number: "1", Title: "Issue", Assignees: []string{"alice"},
		})
		fm.setMethodError("ListCollaborators", errors.New("collaborators unsupported"))
		e, err := fx.seed(t)
		require.NoError(t, err)
		require.Empty(t, e.degraded)
		require.Equal(t, []string{"bob"}, fm.storedIssue("dst-group", "app", "1").Assignees)
	})
}
