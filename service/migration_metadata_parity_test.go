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
	sdkmodel "github.com/yi-nology/go-git-platform/model"
	sdkprov "github.com/yi-nology/go-git-platform/provider"
)

type migrationParityFixture struct {
	svc     *Service
	fp      *fakeMigrationPlatform
	fg      *fakeMigrationGitSyncer
	fm      *fakeMigrationMetadata
	c       *model.MigrationCampaign
	policy  model.MigrationPolicy
	mr      *model.MigrationRepo
	srcPlat *model.Platform
	tgtPlat *model.Platform
	srcRepo *model.Repo
	tgtRepo *model.Repo
}

func setupMigrationParityFixture(t *testing.T, metadataTypes []string, memberMap map[string]string) *migrationParityFixture {
	t.Helper()
	svc, fp, fg := newMigrationTestService(t)
	ctx := context.Background()
	srcPlat, tgtPlat, srcRepo := seedMigrationPlatforms(t, svc)
	tgtRepo := &model.Repo{
		Key: "dst/app", ProjectID: 1, Name: "app", PlatformID: tgtPlat.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "dst-group", PlatformRepo: "app",
	}
	require.NoError(t, svc.db.Create(tgtRepo).Error)
	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m2-parity", SourcePlatformID: srcPlat.ID, TargetPlatformID: tgtPlat.ID,
		MetadataTypes: metadataTypes, CallbackURL: "https://ferry.example/hook",
	})
	require.NoError(t, err)
	policy, err := model.ParseMigrationPolicy(c.Policy)
	require.NoError(t, err)
	if memberMap != nil {
		policy.MemberMap = memberMap
		raw, merr := policy.Marshal()
		require.NoError(t, merr)
		require.NoError(t, svc.migrationCampaigns.UpdateFields(ctx, c.ID, map[string]any{"policy": raw}))
		c.Policy = raw
	}
	mr, err := svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: srcRepo.Key, TargetOwner: "dst-group", TargetName: "app",
	})
	require.NoError(t, err)
	require.NoError(t, svc.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{"target_repo_key": tgtRepo.Key}))
	mr.TargetRepoKey = tgtRepo.Key

	fp.repoByPath["src-group/app"] = &sdkmodel.PlatformRepo{
		Owner: "src-group", Name: "app", CloneURL: "https://old.gitlab.example/src-group/app.git", DefaultBranch: "main",
	}
	fp.created = &sdkmodel.PlatformRepo{
		Owner: "dst-group", Name: "app", CloneURL: "https://new.gitlab.example/dst-group/app.git", DefaultBranch: "main",
	}
	fp.createdByPath["dst-group/app"] = fp.created
	fp.branchesByPath["dst-group/app"] = nil
	refs := migration.RefSnapshot{
		DefaultBranch: "main",
		Branches:      map[string]string{"main": "aaa", "dev": "bbb"},
		Tags:          map[string]string{"v1.0.0": "ccc"},
	}
	fp.refsByPath["src-group/app"] = refs
	fp.refsByPath["dst-group/app"] = refs

	return &migrationParityFixture{
		svc: svc, fp: fp, fg: fg, fm: svc.migMeta.(*fakeMigrationMetadata),
		c: c, policy: policy, mr: mr,
		srcPlat: srcPlat, tgtPlat: tgtPlat, srcRepo: srcRepo, tgtRepo: tgtRepo,
	}
}

func allMigrationMetadataTypes() []string {
	return []string{
		model.MigrationMetadataLabel, model.MigrationMetadataMilestone,
		model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
		model.MigrationMetadataPullRequest, model.MigrationMetadataCRComment,
		model.MigrationMetadataRelease, model.MigrationMetadataWikiPage,
		model.MigrationMetadataProtectedBranch, model.MigrationMetadataMember,
		model.MigrationMetadataSetting,
	}
}

// seedFullParitySource 构造覆盖全部元数据类型的源侧样本(含 system 备注/草稿 MR/
// 合并 MR/release assets 等降级场景)。
func seedFullParitySource(t *testing.T, fm *fakeMigrationMetadata) {
	t.Helper()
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
	fm.seedIssue("src-group", "app", sdkmodel.Issue{
		Number: "1", Title: "First issue", Body: "hello", State: sdkmodel.IssueStateOpen,
		Labels: []string{"enhancement", "bug"}, Assignees: []string{"alice"},
		Milestone: &sdkmodel.MilestoneRef{Number: "10", Title: "v1.0"}, UpdatedAt: t1,
	})
	fm.seedIssue("src-group", "app", sdkmodel.Issue{
		Number: "2", Title: "Second issue", Body: "bye", State: sdkmodel.IssueStateClosed,
		Labels: []string{"bug"}, UpdatedAt: t2,
	})
	fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 101, Body: "first comment", UpdatedAt: t1})
	fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 102, Body: "system issue note", System: true})
	fm.seedIssueComment("src-group", "app", "2", sdkmodel.IssueComment{ID: 201, Body: "second comment", UpdatedAt: t2})

	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "1", Title: "Merged feature", Description: "merged desc", State: sdkmodel.CRStateMerged,
		SourceBranch: "feat/merged", TargetBranch: "main", Labels: []string{"enhancement"}, HeadSHA: "deadbeef",
	})
	fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "2", Title: "Draft feature", Description: "draft desc", State: sdkmodel.CRStateOpened,
		Draft: true, SourceBranch: "feat/draft", TargetBranch: "main", Labels: []string{"bug"},
	})
	fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 301, Body: "mr note"})
	fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 302, Body: "system mr note", System: true})
	fm.seedCRNote("src-group", "app", "2", sdkmodel.IssueComment{ID: 303, Body: "draft mr note"})

	fm.seedRelease("src-group", "app", sdkmodel.ReleaseInfo{TagName: "v1.0.0", Title: "Release 1.0.0", Body: "release notes"})
	fm.seedRelease("src-group", "app", sdkmodel.ReleaseInfo{
		TagName: "v2.0.0", Title: "Release 2.0.0", Body: "with assets",
		Assets: []*sdkmodel.ReleaseAsset{{Name: "app.tar.gz"}},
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
	fm.seedCollaborator("src-group", "app", "bob", "maintainer")
}

func prepareFullParityFixture(t *testing.T) *migrationParityFixture {
	t.Helper()
	fx := setupMigrationParityFixture(t, allMigrationMetadataTypes(), map[string]string{"alice": "alice-tgt"})
	seedFullParitySource(t, fx.fm)
	ctx := context.Background()
	rep, err := fx.svc.PrepareMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "prepare report: %+v", rep)
	mrs, err := fx.svc.migrationRepos.ListByCampaign(ctx, fx.c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	fx.mr = mrs[0]
	require.NotEmpty(t, fx.mr.SyncTaskKey)
	return fx
}

func TestMigrationMetadataParity_FullPass(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()

	rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "blocking: %v", rep.Blocking)
	require.Empty(t, rep.Blocking)

	unsupported := strings.Join(rep.Unsupported, "\n")
	require.Contains(t, unsupported, "draft/2")
	require.Contains(t, unsupported, "release_assets/v2.0.0")
	require.Contains(t, unsupported, "wiki/refs")
	require.Contains(t, unsupported, "system_notes")

	categories := map[string]bool{}
	for _, ck := range rep.Checks {
		categories[ck.Category] = true
	}
	for _, want := range []string{
		"iid", "label", "milestone", "issue", "issue_comment",
		"pull_request", "cr_comment", "release", "setting",
		"protected_branch", "member", "wiki", "refs",
	} {
		require.True(t, categories[want], "missing check category %q in %+v", want, rep.Checks)
	}

	stored, err := fx.svc.GetMigrationParity(ctx, fx.mr.ID)
	require.NoError(t, err)
	require.True(t, stored.Passed)
	hasIssueCheck := false
	for _, ck := range stored.Checks {
		if ck.Category == "issue" {
			hasIssueCheck = true
		}
	}
	require.True(t, hasIssueCheck, "stored parity must include metadata checks")

	got, err := fx.svc.GetMigrationCampaign(ctx, fx.c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseVerifying, got.Phase)

	var ev model.OutboxEvent
	require.NoError(t, fx.svc.db.Where("topic = ?", model.OutboxTopicMigrationParityPassed).First(&ev).Error)
	require.Equal(t, "migration:"+fx.c.Key, ev.TaskKey)
	require.Zero(t, ev.RunID)
	require.Contains(t, ev.Payload, "\"passed\":true")
}

func TestMigrationMetadataParity_FailureCases(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		mutate    func(t *testing.T, fx *migrationParityFixture)
		wantBlock string
	}{
		{
			name: "missing target issue",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				m := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1")
				delete(fx.fm.bucket("dst-group", "app").issues, m.TargetNumber)
			},
			wantBlock: "issue/src/app:1",
		},
		{
			name: "milestone fingerprint mismatch",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				m := getMappingRow(t, fx.svc, model.MigrationObjectMilestone, "v1.0")
				tm := fx.fm.storedMilestone("dst-group", "app", m.TargetNumber)
				require.NotNil(t, tm)
				tm.State = sdkmodel.MilestoneStateClosed
			},
			wantBlock: "milestone/src/app:v1.0",
		},
		{
			name: "pending mapping row",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				seedMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectLabel, "bug", "bug", model.MigrationMappingPending)
			},
			wantBlock: "mapping/src/app:label/bug",
		},
		{
			name: "iid mismatch for mapped issue",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				// 目标 issue #2 存在但映射把源 #1 指到目标 #2:不可豁免 iid 检查必须拦住。
				seedMappingRow(t, fx.svc, fx.c.ID, model.MigrationObjectIssue, "1", "2", model.MigrationMappingConverged)
			},
			wantBlock: "iid/src/app:issue/1",
		},
		{
			name: "extra target issue",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				fx.fm.seedIssue("dst-group", "app", sdkmodel.Issue{Number: "99", Title: "Stray", Body: "stray"})
			},
			wantBlock: "issue/src/app:extra:99",
		},
		{
			name: "extra target change request",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				fx.fm.seedCR("dst-group", "app", sdkmodel.ChangeRequest{
					Number: "99", Title: "Stray MR", SourceBranch: "x", TargetBranch: "main",
				})
			},
			wantBlock: "pull_request/src/app:extra:99",
		},
		{
			name: "member target permission not read",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				fx.fm.seedCollaborator("dst-group", "app", "bob", "write")
			},
			wantBlock: "member/src/app:bob",
		},
		{
			name: "release body drifted",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				tr := fx.fm.storedRelease("dst-group", "app", "v1.0.0")
				require.NotNil(t, tr)
				tr.Body = "tampered"
			},
			wantBlock: "release/src/app:v1.0.0",
		},
		{
			name: "protected branch drifted",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				tp := fx.fm.storedProtection("dst-group", "app", "main")
				require.NotNil(t, tp)
				tp.RequiredApprovingReviews = 0
			},
			wantBlock: "protected_branch/src/app:main",
		},
		{
			name: "setting description drifted",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				tr := fx.fm.storedRepo("dst-group", "app")
				require.NotNil(t, tr)
				tr.Description = "drifted"
			},
			wantBlock: "setting/src/app:description",
		},
		{
			name: "extra target issue comment",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				m := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1")
				fx.fm.seedIssueComment("dst-group", "app", m.TargetNumber, sdkmodel.IssueComment{ID: 999, Body: "stray"})
			},
			wantBlock: "issue_comment/src/app:extra:999",
		},
		{
			name: "cr comment body drifted",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				pm := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1")
				cm := getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "301")
				note := fx.fm.bucket("dst-group", "app").crNotes[pm.TargetNumber][cm.TargetNumber]
				require.NotNil(t, note)
				note.Body = "tampered"
			},
			wantBlock: "cr_comment/src/app:1/301",
		},
		{
			name: "wiki sync disabled",
			mutate: func(t *testing.T, fx *migrationParityFixture) {
				require.NoError(t, fx.svc.db.Model(&model.SyncTask{}).
					Where("`key` = ?", fx.mr.SyncTaskKey).Update("sync_wiki", false).Error)
			},
			wantBlock: "wiki/src/app:sync_enabled",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := prepareFullParityFixture(t)
			tc.mutate(t, fx)
			rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
			require.NoError(t, err)
			require.False(t, rep.Passed, "mutation %q must fail parity", tc.name)
			blocking := strings.Join(rep.Blocking, "\n")
			require.Contains(t, blocking, tc.wantBlock, "blocking: %v", rep.Blocking)
		})
	}
}

func TestMigrationMetadataParity_TargetOnlyLabelWarns(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()
	fx.fm.seedLabel("dst-group", "app", sdkmodel.Label{Name: "extra-label", Color: "abcdef"})

	rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "blocking: %v", rep.Blocking)
	require.Contains(t, strings.Join(rep.Warnings, "\n"), "label/src/app:extra-label")
}

func TestMigrationMetadataParity_UnmappedMemberWarns(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()
	// prepare 之后新增源成员:无 member 映射行,仅告警不阻塞。
	fx.fm.seedCollaborator("src-group", "app", "dave", "developer")

	rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "blocking: %v", rep.Blocking)
	require.Contains(t, strings.Join(rep.Warnings, "\n"), "member/src/app:dave: unmapped")
}

func TestVerifyMigration_EmptyMetadataTypesRefsOnly(t *testing.T) {
	svc, _, _, c := setupReadyForVerify(t)
	ctx := context.Background()
	fm := svc.migMeta.(*fakeMigrationMetadata)

	rep, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "blocking: %v", rep.Blocking)
	require.NotEmpty(t, rep.Checks)
	for _, ck := range rep.Checks {
		require.Equal(t, "refs", ck.Category, "empty metadata_types must only emit refs checks: %+v", ck)
	}
	require.Zero(t, len(fm.callLog), "empty metadata_types must not call metadata APIs")
}

func TestVerifyMigration_MetadataFailurePublishesFailed(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()
	m := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1")
	ti := fx.fm.storedIssue("dst-group", "app", m.TargetNumber)
	require.NotNil(t, ti)
	ti.Body = "tampered"

	rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.False(t, rep.Passed)
	got, err := fx.svc.GetMigrationCampaign(ctx, fx.c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseDualWrite, got.Phase)

	stored, err := fx.svc.GetMigrationParity(ctx, fx.mr.ID)
	require.NoError(t, err)
	require.False(t, stored.Passed)

	var ev model.OutboxEvent
	require.NoError(t, fx.svc.db.Where("topic = ?", model.OutboxTopicMigrationParityFailed).First(&ev).Error)
	require.Equal(t, "migration:"+fx.c.Key, ev.TaskKey)
	require.Contains(t, ev.Payload, "\"passed\":false")
}

func TestMigrationWaivers_AddListDeleteAndValidation(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()

	_, err := fx.svc.AddMigrationWaiver(ctx, 99999, "issue", "src/app:1", "r", "u")
	require.ErrorIs(t, err, ErrMigrationNotFound)

	for _, category := range []string{"mapping", "iid", "refs"} {
		_, err := fx.svc.AddMigrationWaiver(ctx, fx.mr.ID, category, "src/app:x", "reason", "tester")
		require.Error(t, err, "category %s must not be waivable", category)
		require.Equal(t, ErrorClassValidation, Classify(err))
		require.Contains(t, err.Error(), "not allowed")
	}
	for _, tc := range [][3]string{
		{"", "key", "reason"},
		{"issue", "", "reason"},
		{"issue", "key", ""},
	} {
		_, err := fx.svc.AddMigrationWaiver(ctx, fx.mr.ID, tc[0], tc[1], tc[2], "tester")
		require.Error(t, err)
		require.Equal(t, ErrorClassValidation, Classify(err))
	}

	w, err := fx.svc.AddMigrationWaiver(ctx, fx.mr.ID, " Label ", " src/app:bug ", " known issue ", " alice ")
	require.NoError(t, err)
	require.Equal(t, "label", w.Category)
	require.Equal(t, "src/app:bug", w.Key)
	require.Equal(t, "known issue", w.Reason)
	require.Equal(t, "alice", w.WaivedBy)
	require.Equal(t, fx.c.ID, w.CampaignID)
	require.Equal(t, fx.mr.ID, w.RepoID)
	require.NotZero(t, w.ID)

	list, err := fx.svc.ListMigrationWaivers(ctx, fx.mr.ID)
	require.NoError(t, err)
	require.Len(t, list, 1)

	w2, err := fx.svc.AddMigrationWaiver(ctx, fx.mr.ID, "label", "src/app:bug", "new reason", "bob")
	require.NoError(t, err)
	require.Equal(t, "new reason", w2.Reason)
	require.Equal(t, "bob", w2.WaivedBy)
	list, err = fx.svc.ListMigrationWaivers(ctx, fx.mr.ID)
	require.NoError(t, err)
	require.Len(t, list, 1, "upsert must not duplicate waiver rows")
	require.Equal(t, "new reason", list[0].Reason)

	require.NoError(t, fx.svc.DeleteMigrationWaiver(ctx, fx.mr.ID, "label", "src/app:bug"))
	list, err = fx.svc.ListMigrationWaivers(ctx, fx.mr.ID)
	require.NoError(t, err)
	require.Empty(t, list)

	require.ErrorIs(t, fx.svc.DeleteMigrationWaiver(ctx, 99999, "label", "x"), ErrMigrationNotFound)
	_, err = fx.svc.ListMigrationWaivers(ctx, 99999)
	require.ErrorIs(t, err, ErrMigrationNotFound)
}

func TestMigrationWaivers_TurnFailIntoWarnAndPass(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()
	m := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1")
	ti := fx.fm.storedIssue("dst-group", "app", m.TargetNumber)
	require.NotNil(t, ti)
	ti.Body = "tampered"

	rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.False(t, rep.Passed)
	require.Contains(t, strings.Join(rep.Blocking, "\n"), "issue/src/app:1")

	_, err = fx.svc.AddMigrationWaiver(ctx, fx.mr.ID, "issue", "src/app:1", "accepted drift", "reviewer")
	require.NoError(t, err)

	rep2, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep2.Passed, "blocking: %v", rep2.Blocking)
	require.Empty(t, rep2.Blocking)
	var waivedCheck *migration.Check
	for i := range rep2.Checks {
		if rep2.Checks[i].Category == "issue" && rep2.Checks[i].Key == "src/app:1" {
			waivedCheck = &rep2.Checks[i]
		}
	}
	require.NotNil(t, waivedCheck, "waived issue check must remain in report: %+v", rep2.Checks)
	require.Equal(t, migration.CheckWarn, waivedCheck.Status)
	require.True(t, strings.HasPrefix(waivedCheck.Detail, "waived: accepted drift; "), waivedCheck.Detail)
	got, err := fx.svc.GetMigrationCampaign(ctx, fx.c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseVerifying, got.Phase)

	require.NoError(t, fx.svc.DeleteMigrationWaiver(ctx, fx.mr.ID, "issue", "src/app:1"))
	rep3, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.False(t, rep3.Passed, "deleted waiver must no longer waive the failure")
}

func TestMigrationWaivers_RefsNeverWaivable(t *testing.T) {
	svc, fp, _, c := setupReadyForVerify(t)
	ctx := context.Background()
	fp.refsByPath["dst-group/app"] = migration.RefSnapshot{
		DefaultBranch: "main",
		Branches:      map[string]string{"main": "different", "dev": "bbb"},
		Tags:          map[string]string{"v1.0.0": "ccc"},
	}
	mrs, err := svc.migrationRepos.ListByCampaign(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	mr := mrs[0]

	_, err = svc.AddMigrationWaiver(ctx, mr.ID, "refs", "src/app:branch:main", "refs drift", "tester")
	require.Error(t, err)
	require.Equal(t, ErrorClassValidation, Classify(err))

	// 即使库内被手工塞入 refs 豁免行,applyRepoWaivers 也必须防御性跳过。
	require.NoError(t, svc.migrationWaivers.Upsert(ctx, &model.MigrationWaiver{
		CampaignID: c.ID, RepoID: mr.ID, Category: "refs", Key: "src/app:branch:main", Reason: "manual",
	}))
	_, err = svc.AddMigrationWaiver(ctx, mr.ID, "mapping", "label/bug", "manual", "tester")
	require.Error(t, err)

	rep, err := svc.VerifyMigration(ctx, c.ID)
	require.NoError(t, err)
	require.False(t, rep.Passed, "refs divergence must never be waived")
	require.Contains(t, strings.Join(rep.Blocking, "\n"), "refs/src/app:branch:main")
}

// memberAddRecorder 包装 fake metadata,记录目标成员 Add 调用时 target_writable 的库内状态
// (证明角色恢复发生在启用目标之前)。
type memberAddRecorder struct {
	*fakeMigrationMetadata
	svc                 *Service
	campaignID          uint
	added               []string
	targetWritableAtAdd []bool
}

func (r *memberAddRecorder) AddCollaborator(ctx context.Context, p *model.Platform, owner, repo, username string, opts sdkprov.AddCollaboratorOptions) error {
	mrs, err := r.svc.migrationRepos.ListByCampaign(ctx, r.campaignID)
	if err == nil {
		for _, mr := range mrs {
			r.targetWritableAtAdd = append(r.targetWritableAtAdd, mr.TargetWritable)
		}
	}
	r.added = append(r.added, username+":"+opts.Permission)
	return r.fakeMigrationMetadata.AddCollaborator(ctx, p, owner, repo, username, opts)
}

func TestCutoverMigration_RestoresMemberRolesBeforeWritable(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()
	rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "blocking: %v", rep.Blocking)

	require.Equal(t, "read", fx.fm.collaborator("dst-group", "app", "alice-tgt").Permission)
	require.Equal(t, "read", fx.fm.collaborator("dst-group", "app", "bob").Permission)

	rec := &memberAddRecorder{fakeMigrationMetadata: fx.fm, svc: fx.svc, campaignID: fx.c.ID}
	fx.svc.migMeta = rec

	cut, err := fx.svc.CutoverMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, cut.Completed, "cutover report: %+v", cut)

	require.Equal(t, "write", fx.fm.collaborator("dst-group", "app", "alice-tgt").Permission,
		"developer source permission must restore to write")
	require.Equal(t, "admin", fx.fm.collaborator("dst-group", "app", "bob").Permission,
		"maintainer source permission must restore to admin")
	require.Contains(t, rec.added, "alice-tgt:write")
	require.Contains(t, rec.added, "bob:admin")
	require.NotEmpty(t, rec.targetWritableAtAdd)
	for _, writable := range rec.targetWritableAtAdd {
		require.False(t, writable, "member roles must be restored before target_writable is enabled")
	}

	mrs, err := fx.svc.migrationRepos.ListByCampaign(ctx, fx.c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.Equal(t, model.MigrationPhaseCompleted, mrs[0].State)
	require.True(t, mrs[0].TargetWritable)
	got, err := fx.svc.GetMigrationCampaign(ctx, fx.c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseCompleted, got.Phase)

	var n int64
	require.NoError(t, fx.svc.db.Model(&model.OutboxEvent{}).
		Where("topic = ?", model.OutboxTopicMigrationParityPassed).Count(&n).Error)
	require.GreaterOrEqual(t, n, int64(2), "verify + cutover final gate must both publish parity_passed")
}

func TestCutoverMigration_RepairsTargetDriftBeforeFinalGate(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()
	rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "blocking: %v", rep.Blocking)

	// verifying 通过后目标 issue 漂移:cutover 冻结后先全量收敛(按源覆盖漂移),
	// 最终门禁看到的是收敛后的目标状态,因此可安全完成切换。
	m := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1")
	ti := fx.fm.storedIssue("dst-group", "app", m.TargetNumber)
	require.NotNil(t, ti)
	ti.Body = "tampered before cutover"

	cut, err := fx.svc.CutoverMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, cut.Completed, "cutover report: %+v", cut)
	mrs, err := fx.svc.migrationRepos.ListByCampaign(ctx, fx.c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.Equal(t, model.MigrationPhaseCompleted, mrs[0].State)
	require.True(t, mrs[0].TargetWritable)
	require.NotContains(t, fx.fm.storedIssue("dst-group", "app", m.TargetNumber).Body, "tampered",
		"final convergence must repair target drift before gate")
}

func TestCutoverMigration_ConvergenceFailureRollsBack(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()
	rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "blocking: %v", rep.Blocking)

	// 目标 issue 漂移且最终收敛写入失败:必须回滚并发布 parity_failed。
	m := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1")
	ti := fx.fm.storedIssue("dst-group", "app", m.TargetNumber)
	require.NotNil(t, ti)
	ti.Body = "tampered before cutover"
	fx.fm.setMethodError("UpdateIssue", errors.New("converge update denied"))

	cut, err := fx.svc.CutoverMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.False(t, cut.Completed)
	require.Equal(t, []string{"src-group/app"}, fx.fp.archived)
	require.Equal(t, []string{"src-group/app"}, fx.fp.unarchived, "source must be unarchived on rollback")
	require.Empty(t, fx.fp.deletedWebhooks, "webhook must remain for resumed dual-write")

	got, err := fx.svc.GetMigrationCampaign(ctx, fx.c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseDualWrite, got.Phase)
	mrs, err := fx.svc.migrationRepos.ListByCampaign(ctx, fx.c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.Equal(t, model.MigrationPhaseDualWrite, mrs[0].State)
	require.False(t, mrs[0].TargetWritable)
	require.Nil(t, mrs[0].SourceFrozenAt)

	var ev model.OutboxEvent
	require.NoError(t, fx.svc.db.Where("topic = ?", model.OutboxTopicMigrationParityFailed).First(&ev).Error)
	require.Equal(t, "migration:"+fx.c.Key, ev.TaskKey)
}

// failOnceAddCollaborator 仅对指定用户+权限的首次 AddCollaborator 注入失败,
// 其余调用(含补偿回 read)正常委派,用于验证成员角色恢复失败后的补偿路径。
type failOnceAddCollaborator struct {
	*fakeMigrationMetadata
	failUser string
	failPerm string
	failed   bool
}

func (f *failOnceAddCollaborator) AddCollaborator(ctx context.Context, p *model.Platform, owner, repo, username string, opts sdkprov.AddCollaboratorOptions) error {
	if !f.failed && username == f.failUser && opts.Permission == f.failPerm {
		f.failed = true
		return errors.New("role update denied")
	}
	return f.fakeMigrationMetadata.AddCollaborator(ctx, p, owner, repo, username, opts)
}

func TestCutoverMigration_MemberRestoreFailureRollsBack(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()
	rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "blocking: %v", rep.Blocking)

	// alice-tgt 已先提升为 write;bob 升 admin 失败 → 必须触发补偿:
	// alice-tgt 降回 read,bob 补回 read。
	fx.svc.migMeta = &failOnceAddCollaborator{
		fakeMigrationMetadata: fx.fm, failUser: "bob", failPerm: "admin",
	}
	cut, err := fx.svc.CutoverMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.False(t, cut.Completed)
	require.Len(t, cut.Repos, 1)
	require.Contains(t, cut.Repos[0].Error, "restore target member roles")
	require.Equal(t, []string{"src-group/app"}, fx.fp.archived)
	require.Equal(t, []string{"src-group/app"}, fx.fp.unarchived)

	// 目标成员必须完整回到双写期只读状态:无缺失、无 elevated 角色。
	collabs := fx.fm.bucket("dst-group", "app").collaborators
	require.Len(t, collabs, 2)
	require.NotNil(t, collabs["alice-tgt"])
	require.Equal(t, "read", collabs["alice-tgt"].Permission, "earlier elevated member must be compensated back to read")
	require.NotNil(t, collabs["bob"])
	require.Equal(t, "read", collabs["bob"].Permission, "member removed before failed Add must be restored as read")

	got, err := fx.svc.GetMigrationCampaign(ctx, fx.c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseDualWrite, got.Phase)
	mrs, err := fx.svc.migrationRepos.ListByCampaign(ctx, fx.c.ID)
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.Equal(t, model.MigrationPhaseDualWrite, mrs[0].State)
	require.False(t, mrs[0].TargetWritable)
	require.Nil(t, mrs[0].SourceFrozenAt)

	// 失败 cutover 不得发布 parity_passed(仅 Verify 的 1 条),失败路径发布 parity_failed。
	var passedCount, failedCount int64
	require.NoError(t, fx.svc.db.Model(&model.OutboxEvent{}).
		Where("topic = ?", model.OutboxTopicMigrationParityPassed).Count(&passedCount).Error)
	require.NoError(t, fx.svc.db.Model(&model.OutboxEvent{}).
		Where("topic = ?", model.OutboxTopicMigrationParityFailed).Count(&failedCount).Error)
	require.Equal(t, int64(1), passedCount, "rollback cutover must not publish parity_passed")
	require.GreaterOrEqual(t, failedCount, int64(1))
}

func TestMigrationMetadataParity_ExhaustedJobFails(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()

	evID := uint(987654)
	job := &model.MigrationEventJob{
		CampaignID: fx.c.ID, RepoID: fx.mr.ID, EventID: &evID,
		Kind: model.MigrationEventKindEvent, ObjectType: model.MigrationObjectIssue, SourceKey: "1",
		Status: model.MigrationEventStatusExhausted, Attempt: model.MigrationEventMaxAttempts,
		LastError: "permanent target rejection",
	}
	require.NoError(t, fx.svc.db.Create(job).Error)

	rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.False(t, rep.Passed, "exhausted job must block parity gate")
	require.Contains(t, strings.Join(rep.Blocking, "\n"), "exhausted_job:", "blocking=%v", rep.Blocking)
}

func TestCutoverMigration_PropagatesSourceDeletionBeforeFinalGate(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()
	rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "blocking: %v", rep.Blocking)

	// verifying 通过后源 issue #1 被删除(未处理事件/回扫窗口内):cutover 冻结后
	// 必须全量收敛 + 删除传播(关闭目标 issue),再跑最终门禁。
	delete(fx.fm.bucket("src-group", "app").issues, "1")

	cut, err := fx.svc.CutoverMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, cut.Completed, "cutover report: %+v", cut)
	m := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1")
	ti := fx.fm.storedIssue("dst-group", "app", m.TargetNumber)
	require.NotNil(t, ti)
	require.Equal(t, sdkmodel.IssueStateClosed, ti.State, "source deletion must close target issue before gate")
}

func TestRollbackMigration_ResetsTargetMemberRolesToRead(t *testing.T) {
	fx := prepareFullParityFixture(t)
	ctx := context.Background()
	rep, err := fx.svc.VerifyMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "blocking: %v", rep.Blocking)

	// 模拟部分启用/半切换后目标成员已被提升为写角色。
	fx.fm.seedCollaborator("dst-group", "app", "alice-tgt", "write")
	require.Equal(t, "write", fx.fm.collaborator("dst-group", "app", "alice-tgt").Permission)
	require.NoError(t, fx.svc.RollbackMigration(ctx, fx.c.ID, "cancel window"))
	require.Equal(t, "read", fx.fm.collaborator("dst-group", "app", "alice-tgt").Permission,
		"manual rollback must restore target members to read-only snapshot")
}
