package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oekit/pkg/errors"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/migration"
	"github.com/yi-nology/git-ferry-core/model"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
	sdkprov "github.com/yi-nology/go-git-platform/provider"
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
	var m model.MigrationMapping
	require.NoError(t, svc.db.Where("source_platform = ? AND source_repo = ? AND object_type = ? AND source_number = ?",
		model.PlatformTypeGitLab, "src-group/app", objType, sourceNumber).Order("id DESC").Take(&m).Error)
	return &m
}

func assertMappingAbsent(t *testing.T, svc *Service, objType, sourceNumber string) {
	t.Helper()
	err := svc.db.Where("source_platform = ? AND source_repo = ? AND object_type = ? AND source_number = ?",
		model.PlatformTypeGitLab, "src-group/app", objType, sourceNumber).Take(&model.MigrationMapping{}).Error
	require.Error(t, err)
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

func TestSeedRepoMetadata_ChangeRequestsStatesDraftAndMapping(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataPullRequest}, nil)
	fm := fx.meta
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "1", Title: "Open MR", Description: "open body", State: sdkmodel.CRStateOpened,
		SourceBranch: "feat/open", TargetBranch: "main", UpdatedAt: t1,
	})
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "2", Title: "Closed MR", Description: "closed body", State: sdkmodel.CRStateClosed,
		SourceBranch: "feat/closed", TargetBranch: "main",
	})
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "3", Title: "Merged MR", Description: "merged body", State: sdkmodel.CRStateMerged,
		SourceBranch: "feat/merged", TargetBranch: "main", HeadSHA: "abc123",
	})
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "4", Title: "Draft MR", Description: "draft body", State: sdkmodel.CRStateOpened,
		SourceBranch: "feat/draft", TargetBranch: "main", Draft: true,
	})

	e, err := fx.seed(t)
	require.NoError(t, err)
	degraded := strings.Join(e.degraded, "\n")
	require.Contains(t, degraded, "draft")
	require.Contains(t, degraded, "!4")

	require.Equal(t, sdkmodel.CRStateOpened, fm.storedCR("dst-group", "app", "1").State)
	require.Equal(t, sdkmodel.CRStateClosed, fm.storedCR("dst-group", "app", "2").State)
	require.Equal(t, sdkmodel.CRStateClosed, fm.storedCR("dst-group", "app", "3").State)
	require.Equal(t, sdkmodel.CRStateOpened, fm.storedCR("dst-group", "app", "4").State)

	for _, num := range []string{"1", "2", "3", "4"} {
		m := getMappingRow(t, fx.svc, model.MigrationObjectPR, num)
		require.Equal(t, model.MigrationMappingConverged, m.Status)
		require.Equal(t, num, m.TargetNumber)
		require.Equal(t, migration.CRFingerprint(fm.storedCR("src-group", "app", num)), m.ContentFingerprint)
	}
	require.Equal(t, t1, getMappingRow(t, fx.svc, model.MigrationObjectPR, "1").SourceUpdatedAt)

	notes := fm.crNotes("dst-group", "app", "3")
	require.Len(t, notes, 1)
	require.Equal(t, "Mirrored from source merged MR !3 (abc123)", notes[0].Body)
	require.Equal(t, 1, fm.writeCount("CreateCRNote"))
	require.Equal(t, 2, fm.writeCount("CloseCR"), "closed and merged MRs close once each")

	// 重跑:幂等零写入(合并说明不重复追加、状态不再关闭)。
	fm.resetCounts()
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 0, fm.totalWrites(), "re-running CR seed must be idempotent")
	require.Len(t, fm.crNotes("dst-group", "app", "3"), 1)
}

func TestSeedRepoMetadata_ChangeRequestConvergenceAndNotes(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{
		model.MigrationMetadataPullRequest, model.MigrationMetadataCRComment,
	}, nil)
	fm := fx.meta
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	fm.seedLabel("src-group", "app", sdkmodel.Label{Name: "bug", Color: "ff0000"})
	fm.seedLabel("src-group", "app", sdkmodel.Label{Name: "enhancement", Color: "00ff00"})
	fm.seedLabel("dst-group", "app", sdkmodel.Label{Name: "bug", Color: "ff0000"})
	fm.seedLabel("dst-group", "app", sdkmodel.Label{Name: "enhancement", Color: "00ff00"})
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "1", Title: "Old title", Description: "old desc", State: sdkmodel.CRStateOpened,
		SourceBranch: "feat/x", TargetBranch: "main", Labels: []string{"bug"}, UpdatedAt: t1,
	})
	fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 101, Body: "note one", UpdatedAt: t1})
	fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 102, Body: "system note", System: true})
	fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 103, Body: "note two", UpdatedAt: t1})

	_, err := fx.seed(t)
	require.NoError(t, err)
	mCR := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1")
	require.Equal(t, model.MigrationMappingConverged, mCR.Status)
	targetCRNum := mCR.TargetNumber
	require.NotEmpty(t, targetCRNum)
	require.Equal(t, "Old title", fm.storedCR("dst-group", "app", targetCRNum).Title)
	require.Equal(t, []string{"bug"}, fm.storedCR("dst-group", "app", targetCRNum).Labels)
	require.Len(t, fm.crNotes("dst-group", "app", targetCRNum), 2)
	require.Equal(t, 2, fm.writeCount("CreateCRNote"))

	m101 := getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "101")
	require.Equal(t, model.MigrationMappingConverged, m101.Status)
	require.Equal(t, "1", m101.TargetNumber)
	require.Equal(t, migration.CRCommentFingerprint(&sdkmodel.IssueComment{Body: "note one"}), m101.ContentFingerprint)
	m103 := getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "103")
	require.Equal(t, model.MigrationMappingConverged, m103.Status)
	require.Equal(t, "2", m103.TargetNumber)
	assertMappingAbsent(t, fx.svc, model.MigrationObjectCRComment, "102")

	// 源变更:标题/描述/标签/状态关闭,备注 101 改正文、103 不变。
	srcCR := fm.storedCR("src-group", "app", "1")
	srcCR.Title = "New title"
	srcCR.Description = "new desc"
	srcCR.Labels = []string{"bug", "enhancement"}
	srcCR.State = sdkmodel.CRStateClosed
	fm.bucket("src-group", "app").crNotes["1"]["101"].Body = "note one updated"
	fm.resetCounts()

	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 0, fm.writeCount("CreateCR"))
	require.Equal(t, 1, fm.writeCount("UpdateCR"))
	require.Equal(t, 1, fm.writeCount("UpdateCRLabels"))
	require.Equal(t, 1, fm.writeCount("CloseCR"))
	require.Equal(t, 1, fm.writeCount("UpdateCRNote"))
	require.Equal(t, 0, fm.writeCount("CreateCRNote"))
	require.Equal(t, 0, fm.writeCount("CreateLabel"))
	curCR := fm.storedCR("dst-group", "app", targetCRNum)
	require.Equal(t, "New title", curCR.Title)
	require.Equal(t, "new desc", curCR.Description)
	require.ElementsMatch(t, []string{"bug", "enhancement"}, curCR.Labels)
	require.Equal(t, sdkmodel.CRStateClosed, curCR.State)
	notes := fm.crNotes("dst-group", "app", targetCRNum)
	require.Equal(t, "note one updated", notes[0].Body)
	require.Equal(t, "note two", notes[1].Body)
	require.Equal(t, migration.CRCommentFingerprint(&sdkmodel.IssueComment{Body: "note one updated"}),
		getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "101").ContentFingerprint)

	// 源重新打开 → ReopenCR 一次。
	srcCR.State = sdkmodel.CRStateOpened
	fm.resetCounts()
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 1, fm.writeCount("ReopenCR"))
	require.Equal(t, 0, fm.writeCount("CloseCR"))
	require.Equal(t, sdkmodel.CRStateOpened, fm.storedCR("dst-group", "app", targetCRNum).State)

	// 源目标分支变更 → UpdateCR 收敛 TargetBranch(否则指纹长期不一致)。
	srcCR.TargetBranch = "develop"
	fm.resetCounts()
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 1, fm.writeCount("UpdateCR"))
	require.Equal(t, "develop", fm.storedCR("dst-group", "app", targetCRNum).TargetBranch)

	// 稳态重跑无写入。
	fm.resetCounts()
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 0, fm.totalWrites())
}

func TestSeedRepoMetadata_InterleavesIssuesAndChangeRequestsByIID(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{
		model.MigrationMetadataIssue, model.MigrationMetadataPullRequest,
	}, nil)
	fm := fx.meta
	fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Issue 1"})
	fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "3", Title: "Issue 3"})
	fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "10", Title: "GitHub PR", IsPullRequest: true})
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "2", Title: "MR 2", SourceBranch: "feat/2", TargetBranch: "main",
	})

	_, err := fx.seed(t)
	require.NoError(t, err)

	var order []string
	for _, call := range fm.callLog {
		if call == "CreateIssue" || call == "CreateCR" {
			order = append(order, call)
		}
	}
	require.Equal(t, []string{"CreateIssue", "CreateCR", "CreateIssue"}, order,
		"issues and change requests must interleave by numeric IID ascending")
	require.Equal(t, 2, fm.issueCount("dst-group", "app"))
	require.Len(t, fm.bucket("dst-group", "app").crs, 1)
	require.Equal(t, model.MigrationMappingConverged, getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1").Status)
	require.Equal(t, model.MigrationMappingConverged, getMappingRow(t, fx.svc, model.MigrationObjectPR, "2").Status)
	require.Equal(t, model.MigrationMappingConverged, getMappingRow(t, fx.svc, model.MigrationObjectIssue, "3").Status)
	assertMappingAbsent(t, fx.svc, model.MigrationObjectIssue, "10")
}

func TestSeedRepoMetadata_ReleasesCreateUpdateAndAssetsWarning(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataRelease}, nil)
	fm := fx.meta
	fm.seedRelease("src-group", "app", sdkmodel.ReleaseInfo{
		TagName: "v1.0.0", Title: "First", Body: "notes",
		Assets: []*sdkmodel.ReleaseAsset{{ID: 1, Name: "bin.tar.gz"}},
	})
	fm.seedRelease("src-group", "app", sdkmodel.ReleaseInfo{
		TagName: "v2.0.0", Title: "New title", Body: "new body", Draft: true, Prerelease: true,
	})
	fm.seedRelease("dst-group", "app", sdkmodel.ReleaseInfo{
		TagName: "v2.0.0", Title: "Old title", Body: "old body",
	})

	e, err := fx.seed(t)
	require.NoError(t, err)
	degraded := strings.Join(e.degraded, "\n")
	require.Contains(t, degraded, "release assets not replicated")
	require.Contains(t, degraded, "v1.0.0")

	created := fm.storedRelease("dst-group", "app", "v1.0.0")
	require.NotNil(t, created)
	require.Equal(t, "First", created.Title)
	require.Equal(t, "notes", created.Body)
	require.False(t, created.Draft)
	require.False(t, created.Prerelease)
	updated := fm.storedRelease("dst-group", "app", "v2.0.0")
	require.NotNil(t, updated)
	require.Equal(t, "New title", updated.Title)
	require.Equal(t, "new body", updated.Body)
	require.True(t, updated.Draft)
	require.True(t, updated.Prerelease)
	require.Equal(t, 1, fm.writeCount("CreateRelease"))
	require.Equal(t, 1, fm.writeCount("UpdateRelease"))

	for _, tag := range []string{"v1.0.0", "v2.0.0"} {
		m := getMappingRow(t, fx.svc, model.MigrationObjectRelease, tag)
		require.Equal(t, model.MigrationMappingConverged, m.Status)
		require.Equal(t, tag, m.TargetNumber)
		require.Equal(t, migration.ReleaseFingerprint(fm.storedRelease("src-group", "app", tag)), m.ContentFingerprint)
	}

	fm.resetCounts()
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 0, fm.totalWrites(), "re-running release seed must be idempotent")
}

func TestSeedRepoMetadata_SettingsDifferencesApplied(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataSetting}, nil)
	fm := fx.meta
	fm.seedRepository("src-group", "app", sdkmodel.PlatformRepo{
		FullName: "src-group/app", Description: "new desc", DefaultBranch: "main", Private: true,
	})
	fm.seedRepository("dst-group", "app", sdkmodel.PlatformRepo{
		FullName: "dst-group/app", Description: "old desc", DefaultBranch: "master", Private: false,
	})

	_, err := fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 1, fm.writeCount("UpdateRepo"))
	tgt := fm.storedRepo("dst-group", "app")
	require.NotNil(t, tgt)
	require.Equal(t, "new desc", tgt.Description)
	require.Equal(t, "main", tgt.DefaultBranch)
	require.True(t, tgt.Private)

	rows, err := fx.svc.migrationMappings.ListByCampaign(context.Background(), fx.c.ID)
	require.NoError(t, err)
	require.Empty(t, rows, "settings convergence must not create mapping rows")

	fm.resetCounts()
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 0, fm.totalWrites(), "identical settings must not trigger UpdateRepo")
}

func TestSeedRepoMetadata_ProtectedBranchesCreateUpdate(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataProtectedBranch}, nil)
	fm := fx.meta
	fm.seedProtection("src-group", "app", sdkmodel.BranchProtection{
		BranchName: "main", RequiredApprovingReviews: 2, RequiredStatusChecks: true,
		AllowDeletions: true, EnablePushWhitelist: true,
		PushWhitelistUsernames: []string{"alice"}, PushWhitelistTeams: []string{"core"},
		PushWhitelistDeployKeys: true, RequireSignedCommits: true, ProtectedFilePatterns: "*.lock",
	})
	fm.seedProtection("src-group", "app", sdkmodel.BranchProtection{
		RuleName: "release/*", RequiredApprovingReviews: 1, AllowDeletions: true,
	})

	_, err := fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 2, fm.writeCount("CreateBranchProtection"))
	mainBP := fm.storedProtection("dst-group", "app", "main")
	require.NotNil(t, mainBP)
	require.Equal(t, 2, mainBP.RequiredApprovingReviews)
	require.True(t, mainBP.RequiredStatusChecks)
	require.True(t, mainBP.AllowDeletions)
	require.True(t, mainBP.EnablePushWhitelist)
	require.Equal(t, []string{"alice"}, mainBP.PushWhitelistUsernames)
	require.Equal(t, []string{"core"}, mainBP.PushWhitelistTeams)
	require.True(t, mainBP.PushWhitelistDeployKeys)
	require.True(t, mainBP.RequireSignedCommits)
	require.Equal(t, "*.lock", mainBP.ProtectedFilePatterns)
	wildBP := fm.storedProtection("dst-group", "app", "release/*")
	require.NotNil(t, wildBP)
	require.Equal(t, 1, wildBP.RequiredApprovingReviews)
	require.True(t, wildBP.AllowDeletions)

	for _, key := range []string{"main", "release/*"} {
		m := getMappingRow(t, fx.svc, model.MigrationObjectProtectedBranch, key)
		require.Equal(t, model.MigrationMappingConverged, m.Status)
		require.Equal(t, key, m.TargetNumber)
		require.Equal(t, migration.BranchProtectionFingerprint(fm.storedProtection("src-group", "app", key)), m.ContentFingerprint)
	}

	// 修改源 main 规则:审批数、删除权限、推送白名单。
	srcMain := fm.storedProtection("src-group", "app", "main")
	srcMain.RequiredApprovingReviews = 3
	srcMain.AllowDeletions = false
	srcMain.PushWhitelistUsernames = []string{"alice", "bob"}
	fm.resetCounts()
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 1, fm.writeCount("UpdateBranchProtection"))
	updated := fm.storedProtection("dst-group", "app", "main")
	require.Equal(t, 3, updated.RequiredApprovingReviews)
	require.False(t, updated.AllowDeletions)
	require.ElementsMatch(t, []string{"alice", "bob"}, updated.PushWhitelistUsernames)
	require.Equal(t, migration.BranchProtectionFingerprint(srcMain),
		getMappingRow(t, fx.svc, model.MigrationObjectProtectedBranch, "main").ContentFingerprint)

	fm.resetCounts()
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 0, fm.totalWrites(), "steady-state protections must not update")
}

func TestSeedRepoMetadata_MembersReadOnlyMappingAndSkip(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataMember}, map[string]string{
		"alice": "alice_tgt",
		"dave":  "",
	})
	fm := fx.meta
	fm.seedCollaborator("src-group", "app", "alice", "developer")
	fm.seedCollaborator("src-group", "app", "bob", "read")
	fm.seedCollaborator("src-group", "app", "carol", "write")
	fm.seedCollaborator("src-group", "app", "dave", "read")
	fm.seedCollaborator("dst-group", "app", "bob", "reporter")
	fm.seedCollaborator("dst-group", "app", "carol", "write")
	fm.seedCollaborator("dst-group", "app", "bot", "admin")

	e, err := fx.seed(t)
	require.NoError(t, err)
	degraded := strings.Join(e.degraded, "\n")
	require.Contains(t, degraded, "dave")
	require.Contains(t, degraded, "unmapped")

	require.NotNil(t, fm.collaborator("dst-group", "app", "alice_tgt"))
	require.Equal(t, "read", fm.collaborator("dst-group", "app", "alice_tgt").Permission)
	require.Nil(t, fm.collaborator("dst-group", "app", "alice"))
	require.Equal(t, "read", fm.collaborator("dst-group", "app", "carol").Permission)
	require.Equal(t, "reporter", fm.collaborator("dst-group", "app", "bob").Permission, "already-read member must be untouched")
	require.Equal(t, "admin", fm.collaborator("dst-group", "app", "bot").Permission, "target-only member must be untouched")
	require.Nil(t, fm.collaborator("dst-group", "app", "dave"))
	require.Equal(t, 2, fm.writeCount("AddCollaborator"))
	require.Equal(t, 1, fm.writeCount("RemoveCollaborator"))

	mAlice := getMappingRow(t, fx.svc, model.MigrationObjectMember, "alice")
	require.Equal(t, model.MigrationMappingConverged, mAlice.Status)
	require.Equal(t, "alice_tgt", mAlice.TargetNumber)
	require.Equal(t, memberMappingFingerprint("alice_tgt"), mAlice.ContentFingerprint)
	require.Len(t, mAlice.ContentFingerprint, 64)
	require.Equal(t, "bob", getMappingRow(t, fx.svc, model.MigrationObjectMember, "bob").TargetNumber)
	require.Equal(t, "carol", getMappingRow(t, fx.svc, model.MigrationObjectMember, "carol").TargetNumber)
	assertMappingAbsent(t, fx.svc, model.MigrationObjectMember, "dave")

	fm.resetCounts()
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 0, fm.totalWrites(), "steady-state members must not write")
}

func prepareMetadataTestCampaign(t *testing.T, svc *Service, srcPlatID, tgtPlatID uint, metadataTypes []string) *model.MigrationCampaign {
	t.Helper()
	ctx := context.Background()
	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m2", SourcePlatformID: srcPlatID, TargetPlatformID: tgtPlatID,
		MetadataTypes: metadataTypes, CallbackURL: "https://ferry.example/hook",
	})
	require.NoError(t, err)
	_, err = svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: "src/app", TargetOwner: "dst-group", TargetName: "app",
	})
	require.NoError(t, err)
	return c
}

func TestPrepareMigration_SeedsMetadataAndRecordsSeedMetaRun(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
	}
	fp.created = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
	}
	fp.branchesByPath["dst-group/app"] = nil
	c := prepareMetadataTestCampaign(t, svc, src.ID, tgt.ID, []string{
		model.MigrationMetadataLabel, model.MigrationMetadataMilestone,
		model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
	})

	fm := svc.migMeta.(*fakeMigrationMetadata)
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fm.seedLabel("src-group", "app", sdkmodel.Label{Name: "bug", Color: "ff0000"})
	fm.seedMilestone("src-group", "app", sdkmodel.Milestone{Number: "10", Title: "v1.0", State: sdkmodel.MilestoneStateOpen})
	fm.seedIssue("src-group", "app", sdkmodel.Issue{
		Number: "1", Title: "Issue one", Body: "body", State: sdkmodel.IssueStateOpen,
		Labels: []string{"bug"}, Milestone: &sdkmodel.MilestoneRef{Number: "10", Title: "v1.0"}, UpdatedAt: t1,
	})
	fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 101, Body: "hello"})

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

	// 目标对象齐备。
	require.Equal(t, 1, fm.labelCount("dst-group", "app"))
	require.NotNil(t, fm.storedLabel("dst-group", "app", "bug"))
	require.Equal(t, 1, fm.milestoneCount("dst-group", "app"))
	require.Equal(t, 1, fm.issueCount("dst-group", "app"))
	mIssue := getMappingRow(t, svc, model.MigrationObjectIssue, "1")
	tgtIssue := fm.storedIssue("dst-group", "app", mIssue.TargetNumber)
	require.NotNil(t, tgtIssue)
	require.Equal(t, "Issue one", tgtIssue.Title)
	require.Equal(t, []string{"bug"}, tgtIssue.Labels)
	require.NotNil(t, tgtIssue.Milestone)
	comments := fm.issueComments("dst-group", "app", mIssue.TargetNumber)
	require.Len(t, comments, 1)
	require.Equal(t, "hello", comments[0].Body)
	for _, obj := range []struct{ typ, key string }{
		{model.MigrationObjectLabel, "bug"},
		{model.MigrationObjectMilestone, "v1.0"},
		{model.MigrationObjectIssue, "1"},
		{model.MigrationObjectIssueComment, "101"},
	} {
		m := getMappingRow(t, svc, obj.typ, obj.key)
		require.Equal(t, model.MigrationMappingConverged, m.Status, "mapping %s/%s", obj.typ, obj.key)
	}

	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindSeedMeta)
	require.NotNil(t, run, "seed_meta run must be recorded")
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
	require.Equal(t, mr.ID, run.RepoID)
	require.Equal(t, "seeded", run.Summary)
}

func TestPrepareMigration_MetadataSeedFailureIsRetryable(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
	}
	fp.created = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
	}
	fp.branchesByPath["dst-group/app"] = nil
	c := prepareMetadataTestCampaign(t, svc, src.ID, tgt.ID, []string{model.MigrationMetadataIssue})

	fm := svc.migMeta.(*fakeMigrationMetadata)
	fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Issue one", Body: "body"})
	fm.setMethodError("CreateIssue", errors.New("boom issue seed"))

	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.False(t, rep.Passed)
	require.Contains(t, rep.Repos[0].Error, "seed metadata")
	require.Contains(t, rep.Repos[0].Error, "boom issue seed")

	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhasePrepare, got.Phase)
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	mr := mrs[0]
	require.Equal(t, model.MigrationPhaseFailed, mr.State)
	failedRun := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindSeedMeta)
	require.NotNil(t, failedRun)
	require.Equal(t, model.MigrationRunStatusFailed, failedRun.Status)
	require.Contains(t, failedRun.Error, "boom issue seed")

	// 清除平台错误后重试:prepare 可重试,元数据种子幂等不重复创建。
	fm.clearMethodError("CreateIssue")
	rep2, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep2.Passed, "report: %+v", rep2)
	require.Equal(t, 1, fm.issueCount("dst-group", "app"))
	require.Equal(t, 1, fm.writeCount("CreateIssue"))
	finalMR, err := svc.migrationRepos.Get(ctx, mr.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseDualWrite, finalMR.State)
	okRun := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindSeedMeta)
	require.NotNil(t, okRun)
	require.Equal(t, model.MigrationRunStatusSuccess, okRun.Status)
}

func TestPrepareMigration_WikiPageEnablesTaskSyncWiki(t *testing.T) {
	t.Run("creates task with sync_wiki", func(t *testing.T) {
		svc, fp, _ := newMigrationTestService(t)
		ctx := context.Background()
		src, tgt, _ := seedMigrationPlatforms(t, svc)
		fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
			Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
		}
		fp.created = &sdkmodel.PlatformRepo{
			Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
		}
		fp.branchesByPath["dst-group/app"] = nil
		c := prepareMetadataTestCampaign(t, svc, src.ID, tgt.ID, []string{model.MigrationMetadataWikiPage})
		fm := svc.migMeta.(*fakeMigrationMetadata)

		rep, err := svc.PrepareMigration(ctx, c.ID)
		require.NoError(t, err)
		require.True(t, rep.Passed, "report: %+v", rep)

		mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
		require.NoError(t, err)
		require.Len(t, mrs, 1)
		task, err := svc.GetTask(ctx, mrs[0].SyncTaskKey)
		require.NoError(t, err)
		require.True(t, task.SyncWiki, "wiki_page metadata must enable SyncWiki on hosted task")
		require.Empty(t, fm.callLog, "wiki_page must not call platform metadata APIs")
		run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindSeedMeta)
		require.NotNil(t, run)
		require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
	})

	t.Run("updates existing task sync_wiki", func(t *testing.T) {
		svc, fp, _ := newMigrationTestService(t)
		ctx := context.Background()
		src, tgt, _ := seedMigrationPlatforms(t, svc)
		fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
			Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
		}
		fp.created = &sdkmodel.PlatformRepo{
			Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
		}
		fp.branchesByPath["dst-group/app"] = nil
		c := prepareMetadataTestCampaign(t, svc, src.ID, tgt.ID, []string{model.MigrationMetadataWikiPage})
		mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
		require.NoError(t, err)
		require.Len(t, mrs, 1)
		existingKey := fmt.Sprintf("mig-%d-%d", c.ID, mrs[0].ID)
		_, err = svc.CreateTask(ctx, &model.CreateTaskRequest{
			ProjectID: c.ProjectID, Key: existingKey, Name: "preexisting",
			SourceRepoKey: "src/app", SourceBranch: "*",
			TargetRepoKey: "dst/app", TargetBranch: "*",
			SyncMode: "all", Cron: "*/10 * * * *", ForcePushPolicy: "allow",
		})
		require.NoError(t, err)

		rep, err := svc.PrepareMigration(ctx, c.ID)
		require.NoError(t, err)
		require.True(t, rep.Passed, "report: %+v", rep)

		_, total, err := svc.ListTasks(ctx, "", 0, 10)
		require.NoError(t, err)
		require.Equal(t, int64(1), total, "existing task must be reused, not duplicated")
		task, err := svc.GetTask(ctx, existingKey)
		require.NoError(t, err)
		require.True(t, task.SyncWiki, "existing task must be updated to SyncWiki=true")
		mrs2, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
		require.NoError(t, err)
		require.Len(t, mrs2, 1)
		require.Equal(t, existingKey, mrs2[0].SyncTaskKey)
	})
}

func TestPrepareMigration_MetadataSeedDegradedSummary(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
	}
	fp.created = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
	}
	fp.branchesByPath["dst-group/app"] = nil
	c := prepareMetadataTestCampaign(t, svc, src.ID, tgt.ID, []string{model.MigrationMetadataPullRequest})
	fm := svc.migMeta.(*fakeMigrationMetadata)
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "1", Title: "Draft MR", State: sdkmodel.CRStateOpened, Draft: true,
		SourceBranch: "feat/draft", TargetBranch: "main",
	})

	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "report: %+v", rep)
	require.Len(t, fm.bucket("dst-group", "app").crs, 1)
	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindSeedMeta)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
	require.Contains(t, run.Summary, "draft")
	require.Contains(t, run.Summary, "!1")
}

func TestSeedRepoMetadata_CRFailedEmptyTargetRetryAdoption(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataPullRequest}, nil)
	fm := fx.meta
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "1", Title: "MR one", Description: "body", State: sdkmodel.CRStateOpened,
		SourceBranch: "feat/one", TargetBranch: "main",
	})
	// 上次 CreateCR 报错但平台侧已创建目标 MR #5;映射 failed 且 target_number 为空。
	fm.seedCR("dst-group", "app", sdkmodel.ChangeRequest{
		Number: "5", Title: "MR one", Description: "body", State: sdkmodel.CRStateOpened,
		SourceBranch: "feat/one", TargetBranch: "main",
	})
	seedFailedMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectPR, "1")

	_, err := fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 0, fm.writeCount("CreateCR"), "failed-empty-target retry must adopt existing target CR")
	require.Len(t, fm.bucket("dst-group", "app").crs, 1)
	row := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1")
	require.Equal(t, model.MigrationMappingConverged, row.Status)
	require.Equal(t, "5", row.TargetNumber)
}

func TestSeedRepoMetadata_CRNoteFailedEmptyTargetRetryAdoption(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{
		model.MigrationMetadataPullRequest, model.MigrationMetadataCRComment,
	}, nil)
	fm := fx.meta
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "1", Title: "MR one", Description: "body", SourceBranch: "feat/one", TargetBranch: "main",
	})
	fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 101, Body: "note body"})
	fm.seedCR("dst-group", "app", sdkmodel.ChangeRequest{
		Number: "5", Title: "MR one", Description: "body", SourceBranch: "feat/one", TargetBranch: "main",
	})
	// 上次 CreateCRNote 报错但目标备注已创建(ID 50);映射 failed 且 target_number 为空。
	fm.seedCRNote("dst-group", "app", "5", sdkmodel.IssueComment{ID: 50, Body: "note body"})
	seedMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectPR, "1", "5", model.MigrationMappingConverged)
	seedFailedMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectCRComment, "101")

	_, err := fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 0, fm.writeCount("CreateCR"))
	require.Equal(t, 0, fm.writeCount("CreateCRNote"), "failed-empty-target retry must adopt existing target note")
	require.Len(t, fm.crNotes("dst-group", "app", "5"), 1)
	row := getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "101")
	require.Equal(t, model.MigrationMappingConverged, row.Status)
	require.Equal(t, "50", row.TargetNumber)
}

func TestSeedRepoMetadata_ChangeRequestPendingMappingResume(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{
		model.MigrationMetadataPullRequest, model.MigrationMetadataCRComment,
	}, nil)
	fm := fx.meta
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "1", Title: "MR one", Description: "body", SourceBranch: "feat/one", TargetBranch: "main",
	})
	fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 101, Body: "note body"})
	// 目标侧已有同分支+标题 MR #5 与同正文备注 ID 50,映射仍为 pending 空编号(上次崩溃)。
	fm.seedCR("dst-group", "app", sdkmodel.ChangeRequest{
		Number: "5", Title: "MR one", Description: "body", SourceBranch: "feat/one", TargetBranch: "main",
	})
	fm.seedCRNote("dst-group", "app", "5", sdkmodel.IssueComment{ID: 50, Body: "note body"})
	seedPendingMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectPR, "1", "")
	seedPendingMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectCRComment, "101", "")

	_, err := fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 0, fm.writeCount("CreateCR"))
	require.Equal(t, 0, fm.writeCount("CreateCRNote"))
	require.Len(t, fm.bucket("dst-group", "app").crs, 1)
	require.Len(t, fm.crNotes("dst-group", "app", "5"), 1)
	mCR := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1")
	require.Equal(t, model.MigrationMappingConverged, mCR.Status)
	require.Equal(t, "5", mCR.TargetNumber)
	mNote := getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "101")
	require.Equal(t, model.MigrationMappingConverged, mNote.Status)
	require.Equal(t, "50", mNote.TargetNumber)
}

func TestSeedRepoMetadata_AdoptedCRConvergeFailureRetryNoDuplicate(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataPullRequest}, nil)
	fm := fx.meta
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "1", Title: "MR one", Description: "source body", State: sdkmodel.CRStateOpened,
		SourceBranch: "feat/one", TargetBranch: "main",
	})
	// 目标侧同分支+标题 MR #5 但描述不同:收养后收敛需要 UpdateCR。
	fm.seedCR("dst-group", "app", sdkmodel.ChangeRequest{
		Number: "5", Title: "MR one", Description: "old body", State: sdkmodel.CRStateOpened,
		SourceBranch: "feat/one", TargetBranch: "main",
	})
	seedPendingMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectPR, "1", "")
	fm.setMethodError("UpdateCR", errors.New("boom converge update"))

	_, err := fx.seed(t)
	require.Error(t, err)
	require.Contains(t, err.Error(), "boom converge update")
	failed := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1")
	require.Equal(t, model.MigrationMappingFailed, failed.Status)
	require.Equal(t, "5", failed.TargetNumber, "adopted target number must be persisted before convergence")
	require.Len(t, fm.bucket("dst-group", "app").crs, 1)

	fm.clearMethodError("UpdateCR")
	_, err = fx.seed(t)
	require.NoError(t, err)
	require.Equal(t, 0, fm.writeCount("CreateCR"), "retry after adopted converge failure must not create a duplicate CR")
	require.Equal(t, 1, fm.writeCount("UpdateCR"))
	require.Len(t, fm.bucket("dst-group", "app").crs, 1)
	converged := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1")
	require.Equal(t, model.MigrationMappingConverged, converged.Status)
	require.Equal(t, "5", converged.TargetNumber)
	require.Equal(t, "source body", fm.storedCR("dst-group", "app", "5").Description)
}

func TestSeedRepoMetadata_CRNoteStaleTargetResetOnCreateFailure(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{
		model.MigrationMetadataPullRequest, model.MigrationMetadataCRComment,
	}, nil)
	fm := fx.meta
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "1", Title: "MR one", Description: "body", SourceBranch: "feat/one", TargetBranch: "main",
	})
	fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 101, Body: "note body"})
	fm.seedCR("dst-group", "app", sdkmodel.ChangeRequest{
		Number: "5", Title: "MR one", Description: "body", SourceBranch: "feat/one", TargetBranch: "main",
	})
	seedMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectPR, "1", "5", model.MigrationMappingConverged)
	// 映射指向目标不存在的备注 ID 50;重建失败时旧编号必须已被清空持久化。
	seedMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectCRComment, "101", "50", model.MigrationMappingConverged)
	fm.setMethodError("CreateCRNote", errors.New("boom note create"))

	_, err := fx.seed(t)
	require.Error(t, err)
	require.Contains(t, err.Error(), "boom note create")
	failed := getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "101")
	require.Equal(t, model.MigrationMappingFailed, failed.Status)
	require.Empty(t, failed.TargetNumber, "stale target number must be cleared before create failure")
	require.Contains(t, failed.LastError, "boom note create")
	require.Empty(t, fm.crNotes("dst-group", "app", "5"))

	fm.clearMethodError("CreateCRNote")
	_, err = fx.seed(t)
	require.NoError(t, err)
	notes := fm.crNotes("dst-group", "app", "5")
	require.Len(t, notes, 1)
	require.Equal(t, "note body", notes[0].Body)
	converged := getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "101")
	require.Equal(t, model.MigrationMappingConverged, converged.Status)
	require.Equal(t, "1", converged.TargetNumber)
}

func TestSeedRepoMetadata_MembersNotFoundDegraded(t *testing.T) {
	t.Run("not found skipped without failed mapping row", func(t *testing.T) {
		fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataMember}, nil)
		fm := fx.meta
		fm.seedCollaborator("src-group", "app", "ghost", "read")
		fm.seedCollaborator("src-group", "app", "bob", "read")
		fm.seedCollaborator("dst-group", "app", "bob", "reporter")
		seedFailedMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectMember, "ghost")
		fm.setMethodError("AddCollaborator", sdkprov.ErrNotFound)

		e, err := fx.seed(t)
		require.NoError(t, err)
		degraded := strings.Join(e.degraded, "\n")
		require.Contains(t, degraded, "ghost")
		require.Contains(t, degraded, "not found")
		require.Contains(t, degraded, "skipped")
		assertMappingAbsent(t, fx.svc, model.MigrationObjectMember, "ghost")
		require.Nil(t, fm.collaborator("dst-group", "app", "ghost"))
		mBob := getMappingRow(t, fx.svc, model.MigrationObjectMember, "bob")
		require.Equal(t, model.MigrationMappingConverged, mBob.Status)
		require.Equal(t, "bob", mBob.TargetNumber)
	})

	t.Run("other add errors still fail", func(t *testing.T) {
		fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataMember}, nil)
		fm := fx.meta
		fm.seedCollaborator("src-group", "app", "alice", "read")
		fm.setMethodError("AddCollaborator", errors.New("boom add collaborator"))

		_, err := fx.seed(t)
		require.Error(t, err)
		require.Contains(t, err.Error(), "boom add collaborator")
		assertMappingAbsent(t, fx.svc, model.MigrationObjectMember, "alice")
	})
}

func TestPrepareMigration_MemberNotFoundDegradesWithoutFailure(t *testing.T) {
	svc, fp, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, _ := seedMigrationPlatforms(t, svc)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
	}
	fp.created = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
	}
	fp.branchesByPath["dst-group/app"] = nil
	c := prepareMetadataTestCampaign(t, svc, src.ID, tgt.ID, []string{model.MigrationMetadataMember})
	fm := svc.migMeta.(*fakeMigrationMetadata)
	fm.seedCollaborator("src-group", "app", "ghost", "read")
	fm.setMethodError("AddCollaborator", sdkprov.ErrNotFound)

	rep, err := svc.PrepareMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "report: %+v", rep)
	got, err := svc.GetMigrationCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseDualWrite, got.Phase)
	run := latestMigrationRunByKind(t, svc, c.ID, model.MigrationRunKindSeedMeta)
	require.NotNil(t, run)
	require.Equal(t, model.MigrationRunStatusSuccess, run.Status)
	require.Contains(t, run.Summary, "ghost")
	require.Contains(t, run.Summary, "not found")
	assertMappingAbsent(t, svc, model.MigrationObjectMember, "ghost")
}

func TestSeedCR_MergedMissingSourceBranchDegradesWithoutFailingPrepare(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataPullRequest}, nil)
	fp := fx.svc.migPlatform.(*fakeMigrationPlatform)
	fp.branchesByPath["src-group/app"] = []*sdkmodel.PlatformBranch{{Name: "main"}}
	fx.meta.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "1", Title: "Merged feature", State: sdkmodel.CRStateMerged,
		SourceBranch: "feat/gone", TargetBranch: "main",
	})
	e, err := fx.seed(t)
	require.NoError(t, err, "missing source branch must not fail prepare permanently")
	require.NotEmpty(t, e.degraded)
	var m model.MigrationMapping
	require.NoError(t, fx.svc.db.Where("object_type = ? AND source_number = ?",
		model.MigrationObjectPR, "1").Take(&m).Error)
	require.Equal(t, model.MigrationMappingFailed, m.Status)
	require.Contains(t, m.LastError, "iid_mismatch")
}

func TestSeedIssueComment_AdoptionNeverReclaimsMappedTarget(t *testing.T) {
	fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataIssue, model.MigrationMetadataIssueComment}, nil)
	fx.meta.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "issue"})
	fx.meta.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 11, Body: "LGTM"})
	fx.meta.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 12, Body: "LGTM"})
	_, err := fx.seed(t)
	require.NoError(t, err)

	m11 := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "11")
	m12 := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "12")
	require.NotEqual(t, m11.TargetNumber, m12.TargetNumber)

	// 目标评论 12 丢失 + 映射 12 重置为 pending 空目标(模拟创建失败重试);
	// 收养必须排除已被映射 11 占用的目标评论,为新评论 12 新建目标而不是复用到 11。
	bucket := fx.meta.bucket("dst-group", "app")
	tgtIssueNum := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1").TargetNumber
	t2, _ := strconv.ParseInt(m12.TargetNumber, 10, 64)
	delete(bucket.issueComments[tgtIssueNum], t2)
	require.NoError(t, fx.svc.db.Model(&model.MigrationMapping{}).Where("id = ?", m12.ID).
		Updates(map[string]any{"target_number": "", "status": model.MigrationMappingPending}).Error)
	_, err = fx.seed(t)
	require.NoError(t, err)

	m11After := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "11")
	m12After := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "12")
	require.Equal(t, m11.TargetNumber, m11After.TargetNumber)
	require.NotEqual(t, m11After.TargetNumber, m12After.TargetNumber, "second identical comment must not adopt first's mapped target")
	require.Len(t, bucket.issueComments[tgtIssueNum], 2)
}

func TestCallbackURLForRepoAndMultiRepoPlaceholderRequired(t *testing.T) {
	require.Equal(t, "https://ferry.example/api/webhook/receive/src/app",
		callbackURLForRepo("https://ferry.example/api/webhook/receive/{repo_key}", "src/app"))
	require.Equal(t, "https://ferry.example/hook", callbackURLForRepo("https://ferry.example/hook", "src/app"))

	fx := setupMigrationSeedFixture(t, []string{model.MigrationMetadataLabel}, nil)
	fp := fx.svc.migPlatform.(*fakeMigrationPlatform)
	// 第二个仓库对 + 非模板 callback_url:prepare 必须拒绝。
	srcRepo2 := &model.Repo{
		Key: "src/app2", ProjectID: 1, Name: "app2", PlatformID: fx.srcPlat.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "src-group", PlatformRepo: "app2",
	}
	require.NoError(t, fx.svc.db.Create(srcRepo2).Error)
	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{Owner: "src-group", Name: "app", DefaultBranch: "main"}
	fp.repoByPath["src-group/app2"] = &sdkmodel.PlatformRepo{Owner: "src-group", Name: "app2", DefaultBranch: "main"}
	fp.created = &sdkmodel.PlatformRepo{Owner: "dst-group", Name: "app", DefaultBranch: "main"}
	fp.createdByPath["dst-group/app"] = fp.created
	fp.createdByPath["dst-group/app2"] = &sdkmodel.PlatformRepo{Owner: "dst-group", Name: "app2", DefaultBranch: "main"}
	_, err := fx.svc.AddMigrationRepo(context.Background(), fx.c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: srcRepo2.Key, TargetOwner: "dst-group", TargetName: "app2",
	})
	require.NoError(t, err)
	_, err = fx.svc.PrepareMigration(context.Background(), fx.c.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "{repo_key}")
}
