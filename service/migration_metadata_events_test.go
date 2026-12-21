package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/model"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
)

// activateMigrationFixture 把 setupMigrationParityFixture 的 prepare 活动切到
// dual_write(活动与仓库对均允许元数据双写),并写入指定删除传播策略。
func activateMigrationFixture(t *testing.T, fx *migrationParityFixture, propagate bool) {
	t.Helper()
	svc := fx.svc
	ctx := context.Background()
	policy := fx.policy
	policy.PropagateDeletes = propagate
	raw, err := policy.Marshal()
	require.NoError(t, err)
	require.NoError(t, svc.migrationCampaigns.UpdateFields(ctx, fx.c.ID, map[string]any{
		"phase": model.MigrationPhaseDualWrite, "policy": raw,
	}))
	fx.c.Phase = model.MigrationPhaseDualWrite
	fx.c.Policy = raw
	fx.policy = policy
	require.NoError(t, svc.migrationRepos.UpdateFields(ctx, fx.mr.ID, map[string]any{
		"state": model.MigrationPhaseDualWrite,
	}))
	fx.mr.State = model.MigrationPhaseDualWrite
}

func setupMigrationEventFixture(t *testing.T, metadataTypes []string, propagate bool) *migrationParityFixture {
	t.Helper()
	fx := setupMigrationParityFixture(t, metadataTypes, nil)
	activateMigrationFixture(t, fx, propagate)
	return fx
}

func seedMigrationFixtureTargets(t *testing.T, fx *migrationParityFixture) {
	t.Helper()
	_, err := fx.svc.runSeedRepoMetadata(context.Background(), fx.c, fx.policy, fx.mr,
		fx.srcPlat, fx.tgtPlat, fx.srcRepo, fx.tgtRepo)
	require.NoError(t, err)
}

func countMigrationJobs(t *testing.T, svc *Service) int64 {
	t.Helper()
	var n int64
	require.NoError(t, svc.db.Model(&model.MigrationEventJob{}).Count(&n).Error)
	return n
}

func listMigrationJobsByRepo(t *testing.T, svc *Service, repoID uint, limit int) []*model.MigrationEventJob {
	t.Helper()
	jobs, err := svc.migrationJobs.ListByRepo(context.Background(), repoID, limit)
	require.NoError(t, err)
	return jobs
}

func createWebhookEventRow(t *testing.T, svc *Service, repoKey, eventUUID, eventType string, payload any) *model.WebhookEvent {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	ev := &model.WebhookEvent{
		EventID:   eventUUID,
		RepoKey:   repoKey,
		EventType: eventType,
		Source:    "gitlab",
		Payload:   raw,
		Status:    model.StatusReceived,
	}
	require.NoError(t, svc.webhooks.CreateWebhookEvent(ev))
	require.NotZero(t, ev.ID)
	return ev
}

func gitlabIssueWebhookBody(iid int64, action string) map[string]any {
	return map[string]any{
		"object_kind": "issue",
		"project":     map[string]any{"id": 1, "path_with_namespace": "src-group/app"},
		"object_attributes": map[string]any{
			"iid": iid, "action": action, "title": "issue",
		},
	}
}

func gitlabMRWebhookBody(iid int64, action, state string) map[string]any {
	return map[string]any{
		"object_kind": "merge_request",
		"project":     map[string]any{"id": 1, "path_with_namespace": "src-group/app"},
		"object_attributes": map[string]any{
			"iid": iid, "action": action, "state": state, "title": "mr",
		},
	}
}

func gitlabNoteWebhookBody(noteID int64, action string, system bool, issueIID, mrIID int64) map[string]any {
	body := map[string]any{
		"object_kind": "note",
		"project":     map[string]any{"id": 1, "path_with_namespace": "src-group/app"},
		"object_attributes": map[string]any{
			"id": noteID, "note": "hi", "action": action, "system": system,
			"noteable_type": "Issue",
		},
	}
	if issueIID > 0 {
		body["issue"] = map[string]any{"iid": issueIID}
	}
	if mrIID > 0 {
		body["merge_request"] = map[string]any{"iid": mrIID}
	}
	return body
}

func deliverGitLabWebhook(t *testing.T, svc *Service, repoKey, secret, uuid string, payload map[string]any) *model.WebhookEvent {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	err = svc.ReceiveWebhook(context.Background(), repoKey, &WebhookPayload{
		Method: http.MethodPost,
		Path:   "/",
		Header: map[string][]string{
			"X-Gitlab-Token":      {secret},
			"X-Gitlab-Event-UUID": {uuid},
			"Content-Type":        {"application/json"},
		},
		Body: body,
	})
	require.NoError(t, err)
	var ev model.WebhookEvent
	require.NoError(t, svc.db.Where("event_id = ?", "gl-"+uuid).First(&ev).Error)
	return &ev
}

// TestMigrationEvents_ReceiveWebhookEnqueuesJobs 覆盖 webhook 受理后的元数据
// 事件入队:正常事件、重复事件、非元数据事件、非活动阶段、空元数据策略、
// system note 与多活动绑定。
func TestMigrationEvents_ReceiveWebhookEnqueuesJobs(t *testing.T) {
	const secret = "wh-secret"

	t.Run("issue event enqueues exactly one job", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{
			model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
			model.MigrationMetadataPullRequest, model.MigrationMetadataCRComment,
		}, true)
		require.NoError(t, fx.svc.repos.SetWebhookSecret(fx.srcRepo.Key, secret))

		ev := deliverGitLabWebhook(t, fx.svc, fx.srcRepo.Key, secret, "evt-issue-1", gitlabIssueWebhookBody(7, "update"))
		require.Equal(t, "issue.updated", ev.EventType)

		jobs := listMigrationJobsByRepo(t, fx.svc, fx.mr.ID, 10)
		require.Len(t, jobs, 1)
		job := jobs[0]
		require.Equal(t, fx.c.ID, job.CampaignID)
		require.Equal(t, fx.mr.ID, job.RepoID)
		require.NotNil(t, job.EventID)
		require.Equal(t, ev.ID, *job.EventID)
		require.Equal(t, model.MigrationEventKindEvent, job.Kind)
		require.Equal(t, model.MigrationObjectIssue, job.ObjectType)
		require.Equal(t, "7", job.SourceKey)
		require.Equal(t, model.MigrationEventStatusPending, job.Status)
	})

	t.Run("duplicate delivery does not duplicate job", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
		require.NoError(t, fx.svc.repos.SetWebhookSecret(fx.srcRepo.Key, secret))
		body := gitlabIssueWebhookBody(7, "update")
		deliverGitLabWebhook(t, fx.svc, fx.srcRepo.Key, secret, "evt-dup", body)
		deliverGitLabWebhook(t, fx.svc, fx.srcRepo.Key, secret, "evt-dup", body)

		require.EqualValues(t, 1, countMigrationJobs(t, fx.svc))
		var events int64
		require.NoError(t, fx.svc.db.Model(&model.WebhookEvent{}).Where("repo_key = ?", fx.srcRepo.Key).Count(&events).Error)
		require.EqualValues(t, 1, events)
	})

	t.Run("non metadata event enqueues no job", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
		require.NoError(t, fx.svc.repos.SetWebhookSecret(fx.srcRepo.Key, secret))
		deliverGitLabWebhook(t, fx.svc, fx.srcRepo.Key, secret, "evt-push", map[string]any{
			"object_kind": "push", "ref": "refs/heads/main",
			"project": map[string]any{"id": 1, "path_with_namespace": "src-group/app"},
		})
		require.EqualValues(t, 0, countMigrationJobs(t, fx.svc))
	})

	t.Run("note events map issue and mr comment keys", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{
			model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
			model.MigrationMetadataPullRequest, model.MigrationMetadataCRComment,
		}, true)
		require.NoError(t, fx.svc.repos.SetWebhookSecret(fx.srcRepo.Key, secret))

		deliverGitLabWebhook(t, fx.svc, fx.srcRepo.Key, secret, "evt-note-issue",
			gitlabNoteWebhookBody(9, "create", false, 5, 0))
		jobs := listMigrationJobsByRepo(t, fx.svc, fx.mr.ID, 10)
		require.Len(t, jobs, 1)
		require.Equal(t, model.MigrationObjectIssueComment, jobs[0].ObjectType)
		require.Equal(t, "issue:5:9", jobs[0].SourceKey)

		deliverGitLabWebhook(t, fx.svc, fx.srcRepo.Key, secret, "evt-note-mr",
			gitlabNoteWebhookBody(11, "update", false, 0, 6))
		jobs = listMigrationJobsByRepo(t, fx.svc, fx.mr.ID, 10)
		require.Len(t, jobs, 2)
		require.Equal(t, model.MigrationObjectCRComment, jobs[0].ObjectType)
		require.Equal(t, "mr:6:11", jobs[0].SourceKey)
	})

	t.Run("terminal campaign enqueues no job", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
		require.NoError(t, fx.svc.repos.SetWebhookSecret(fx.srcRepo.Key, secret))
		require.NoError(t, fx.svc.migrationCampaigns.UpdateFields(context.Background(), fx.c.ID, map[string]any{
			"phase": model.MigrationPhaseCompleted,
		}))
		deliverGitLabWebhook(t, fx.svc, fx.srcRepo.Key, secret, "evt-terminal", gitlabIssueWebhookBody(7, "open"))
		require.EqualValues(t, 0, countMigrationJobs(t, fx.svc))
	})

	t.Run("inactive repo state enqueues no job", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
		require.NoError(t, fx.svc.repos.SetWebhookSecret(fx.srcRepo.Key, secret))
		require.NoError(t, fx.svc.migrationRepos.UpdateFields(context.Background(), fx.mr.ID, map[string]any{
			"state": model.MigrationPhasePrepare,
		}))
		deliverGitLabWebhook(t, fx.svc, fx.srcRepo.Key, secret, "evt-pending", gitlabIssueWebhookBody(7, "open"))
		require.EqualValues(t, 0, countMigrationJobs(t, fx.svc))
	})

	t.Run("empty metadata types enqueues no job", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, nil, true)
		require.NoError(t, fx.svc.repos.SetWebhookSecret(fx.srcRepo.Key, secret))
		deliverGitLabWebhook(t, fx.svc, fx.srcRepo.Key, secret, "evt-no-meta", gitlabIssueWebhookBody(7, "open"))
		require.EqualValues(t, 0, countMigrationJobs(t, fx.svc))
	})

	t.Run("system note payload enqueues no job", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{
			model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
		}, true)
		require.NoError(t, fx.svc.repos.SetWebhookSecret(fx.srcRepo.Key, secret))
		deliverGitLabWebhook(t, fx.svc, fx.srcRepo.Key, secret, "evt-system-note",
			gitlabNoteWebhookBody(9, "create", true, 5, 0))
		require.EqualValues(t, 0, countMigrationJobs(t, fx.svc))
	})

	t.Run("second campaign bound to same source repo gets own job", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
		require.NoError(t, fx.svc.repos.SetWebhookSecret(fx.srcRepo.Key, secret))
		ctx := context.Background()
		c2, err := fx.svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
			ProjectID: 1, Name: "m2-second", SourcePlatformID: fx.srcPlat.ID, TargetPlatformID: fx.tgtPlat.ID,
			MetadataTypes: []string{model.MigrationMetadataIssue}, CallbackURL: "https://ferry.example/hook2",
		})
		require.NoError(t, err)
		require.NoError(t, fx.svc.migrationCampaigns.UpdateFields(ctx, c2.ID, map[string]any{
			"phase": model.MigrationPhaseDualWrite,
		}))
		// 模拟遗留/旁路写入的重复绑定(AddMigrationRepo 现在会拒绝同源仓绑定到
		// 第二个非终态活动;此处绕过守卫直接落库验证入队仍按 repo_id 隔离)。
		mr2 := &model.MigrationRepo{
			CampaignID: c2.ID, SourceRepoKey: fx.srcRepo.Key,
			TargetOwner: "dst-group", TargetName: "app2",
			State: model.MigrationPhaseDualWrite,
		}
		require.NoError(t, fx.svc.migrationRepos.Create(ctx, mr2))

		deliverGitLabWebhook(t, fx.svc, fx.srcRepo.Key, secret, "evt-two-campaigns", gitlabIssueWebhookBody(8, "update"))
		require.Len(t, listMigrationJobsByRepo(t, fx.svc, fx.mr.ID, 10), 1)
		require.Len(t, listMigrationJobsByRepo(t, fx.svc, mr2.ID, 10), 1)
	})
}

// TestMigrationEvents_ScanMissedMigrationEvents 覆盖补偿扫描:直接落库未入队的
// webhook 事件由扫描补齐,水位推进到最大事件 ID,二次扫描幂等。
func TestMigrationEvents_ScanMissedMigrationEvents(t *testing.T) {
	ctx := context.Background()

	t.Run("scans missed events and advances watermark", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{
			model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
		}, true)
		e1 := createWebhookEventRow(t, fx.svc, fx.srcRepo.Key, "scan-1", "issue.update", gitlabIssueWebhookBody(3, "update"))
		_ = createWebhookEventRow(t, fx.svc, fx.srcRepo.Key, "scan-2", "push", map[string]any{
			"object_kind": "push", "ref": "refs/heads/main",
		})
		e3 := createWebhookEventRow(t, fx.svc, fx.srcRepo.Key, "scan-3", "comment.created",
			gitlabNoteWebhookBody(12, "create", false, 3, 0))

		n, err := fx.svc.scanMissedMigrationEvents(ctx)
		require.NoError(t, err)
		require.Equal(t, 2, n)
		require.EqualValues(t, 2, countMigrationJobs(t, fx.svc))
		jobs := listMigrationJobsByRepo(t, fx.svc, fx.mr.ID, 10)
		require.Len(t, jobs, 2)
		eventIDs := map[uint]bool{}
		for _, j := range jobs {
			require.NotNil(t, j.EventID)
			eventIDs[*j.EventID] = true
		}
		require.True(t, eventIDs[e1.ID])
		require.True(t, eventIDs[e3.ID])

		mr, err := fx.svc.migrationRepos.Get(ctx, fx.mr.ID)
		require.NoError(t, err)
		require.Equal(t, e3.ID, mr.EventWatermark)

		// 第二次扫描:幂等,不重复入队、水位不变。
		n, err = fx.svc.scanMissedMigrationEvents(ctx)
		require.NoError(t, err)
		require.Equal(t, 0, n)
		require.EqualValues(t, 2, countMigrationJobs(t, fx.svc))
		mr, err = fx.svc.migrationRepos.Get(ctx, fx.mr.ID)
		require.NoError(t, err)
		require.Equal(t, e3.ID, mr.EventWatermark)
	})

	t.Run("advances watermark over unrelated events", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
		ev := createWebhookEventRow(t, fx.svc, fx.srcRepo.Key, "scan-push-1", "push", map[string]any{
			"object_kind": "push", "ref": "refs/heads/main",
		})
		n, err := fx.svc.scanMissedMigrationEvents(ctx)
		require.NoError(t, err)
		require.Equal(t, 0, n)
		require.EqualValues(t, 0, countMigrationJobs(t, fx.svc))
		mr, err := fx.svc.migrationRepos.Get(ctx, fx.mr.ID)
		require.NoError(t, err)
		require.Equal(t, ev.ID, mr.EventWatermark)
	})
}

func processSingleEventJob(t *testing.T, fx *migrationParityFixture, eventUUID, eventType string, payload map[string]any) *model.MigrationEventJob {
	t.Helper()
	ctx := context.Background()
	ev := createWebhookEventRow(t, fx.svc, fx.srcRepo.Key, eventUUID, eventType, payload)
	require.NoError(t, fx.svc.enqueueMigrationEvent(ctx, fx.srcRepo.Key, ev))
	processed, err := fx.svc.processMigrationJobsOnce(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, processed)
	var job model.MigrationEventJob
	require.NoError(t, fx.svc.db.Where("repo_id = ? AND event_id = ?", fx.mr.ID, ev.ID).First(&job).Error)
	return &job
}

// TestMigrationProcessEvent_IssueAndPR 覆盖事件作业权威回查:源更新收敛目标、
// 源删除按策略关闭目标、MR 合并→关闭、未知/畸形作业 no-op。
func TestMigrationProcessEvent_IssueAndPR(t *testing.T) {
	t.Run("issue updated converges target", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
		fx.fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Old", Body: "old"})
		seedMigrationFixtureTargets(t, fx)
		fx.fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "New", Body: "new body", State: sdkmodel.IssueStateOpen})

		job := processSingleEventJob(t, fx, "proc-issue-upd", "issue.update", gitlabIssueWebhookBody(1, "update"))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
		require.Equal(t, 1, job.Attempt)
		require.Equal(t, fx.svc.instanceID, job.Owner)
		require.Nil(t, job.LeaseUntil)

		tgtNum := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1").TargetNumber
		tgt := fx.fm.storedIssue("dst-group", "app", tgtNum)
		require.NotNil(t, tgt)
		require.Equal(t, "New", tgt.Title)
		require.Equal(t, "new body", tgt.Body)
	})

	t.Run("issue deleted propagates close when enabled", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
		fx.fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Gone soon"})
		seedMigrationFixtureTargets(t, fx)
		delete(fx.fm.bucket("src-group", "app").issues, "1")

		job := processSingleEventJob(t, fx, "proc-issue-del", "issue.close", gitlabIssueWebhookBody(1, "close"))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
		tgtNum := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1").TargetNumber
		tgt := fx.fm.storedIssue("dst-group", "app", tgtNum)
		require.NotNil(t, tgt)
		require.Equal(t, sdkmodel.IssueStateClosed, tgt.State)
	})

	t.Run("issue deleted kept when propagation disabled", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, false)
		fx.fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Kept"})
		seedMigrationFixtureTargets(t, fx)
		delete(fx.fm.bucket("src-group", "app").issues, "1")

		job := processSingleEventJob(t, fx, "proc-issue-del-noprop", "issue.close", gitlabIssueWebhookBody(1, "close"))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
		tgtNum := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1").TargetNumber
		tgt := fx.fm.storedIssue("dst-group", "app", tgtNum)
		require.NotNil(t, tgt)
		require.Equal(t, sdkmodel.IssueStateOpen, tgt.State)
		require.Equal(t, 0, fx.fm.writeCount("CloseIssue"))
	})

	t.Run("issue deleted without mapping no-ops", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
		job := processSingleEventJob(t, fx, "proc-issue-orphan", "issue.close", gitlabIssueWebhookBody(99, "close"))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
	})

	t.Run("merged MR closes target", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataPullRequest}, true)
		fx.fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
			Number: "1", Title: "Feature", SourceBranch: "feat", TargetBranch: "main",
		})
		seedMigrationFixtureTargets(t, fx)
		fx.fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
			Number: "1", Title: "Feature", SourceBranch: "feat", TargetBranch: "main",
			State: sdkmodel.CRStateMerged, HeadSHA: "deadbeef",
		})

		job := processSingleEventJob(t, fx, "proc-mr-merge", "cr.merged", gitlabMRWebhookBody(1, "merge", "merged"))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
		tgtNum := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1").TargetNumber
		tgt := fx.fm.storedCR("dst-group", "app", tgtNum)
		require.NotNil(t, tgt)
		require.Equal(t, sdkmodel.CRStateClosed, tgt.State)
	})

	t.Run("deleted MR propagates close when enabled", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataPullRequest}, true)
		fx.fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
			Number: "1", Title: "Feature", SourceBranch: "feat", TargetBranch: "main",
		})
		seedMigrationFixtureTargets(t, fx)
		delete(fx.fm.bucket("src-group", "app").crs, "1")

		job := processSingleEventJob(t, fx, "proc-mr-del", "cr.closed", gitlabMRWebhookBody(1, "close", "closed"))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
		tgtNum := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1").TargetNumber
		tgt := fx.fm.storedCR("dst-group", "app", tgtNum)
		require.NotNil(t, tgt)
		require.Equal(t, sdkmodel.CRStateClosed, tgt.State)
	})

	t.Run("deleted MR kept when propagation disabled", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataPullRequest}, false)
		fx.fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
			Number: "1", Title: "Feature", SourceBranch: "feat", TargetBranch: "main",
		})
		seedMigrationFixtureTargets(t, fx)
		delete(fx.fm.bucket("src-group", "app").crs, "1")

		job := processSingleEventJob(t, fx, "proc-mr-del-noprop", "cr.closed", gitlabMRWebhookBody(1, "close", "closed"))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
		tgtNum := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1").TargetNumber
		tgt := fx.fm.storedCR("dst-group", "app", tgtNum)
		require.NotNil(t, tgt)
		require.Equal(t, sdkmodel.CRStateOpened, tgt.State)
		require.Equal(t, 0, fx.fm.writeCount("CloseCR"))
	})

	t.Run("unknown object type and malformed key no-op", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{
			model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
		}, true)
		ctx := context.Background()
		job := &model.MigrationEventJob{
			CampaignID: fx.c.ID, RepoID: fx.mr.ID, Kind: model.MigrationEventKindEvent,
			ObjectType: "mystery", SourceKey: "x", Status: model.MigrationEventStatusPending,
		}
		require.NoError(t, fx.svc.processMigrationEventJob(ctx, job))

		job2 := &model.MigrationEventJob{
			CampaignID: fx.c.ID, RepoID: fx.mr.ID, Kind: model.MigrationEventKindEvent,
			ObjectType: model.MigrationObjectIssueComment, SourceKey: "bad-key", Status: model.MigrationEventStatusPending,
		}
		require.NoError(t, fx.svc.processMigrationEventJob(ctx, job2))
	})
}

// TestMigrationProcessEvent_IssueComments 覆盖 issue 评论事件:创建/编辑/删除
// 传播/system 跳过/畸形及缺失映射语义。
func TestMigrationProcessEvent_IssueComments(t *testing.T) {
	t.Run("created edited deleted propagate", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{
			model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
		}, true)
		fx.fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Issue"})
		fx.fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 101, Body: "hello"})
		seedMigrationFixtureTargets(t, fx)
		tgtIssueNum := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1").TargetNumber

		// created
		fx.fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 102, Body: "second"})
		job := processSingleEventJob(t, fx, "proc-ic-create", "comment.created",
			gitlabNoteWebhookBody(102, "create", false, 1, 0))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
		comments := fx.fm.issueComments("dst-group", "app", tgtIssueNum)
		require.Len(t, comments, 2)

		// edited
		fx.fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 102, Body: "second edited"})
		job = processSingleEventJob(t, fx, "proc-ic-edit", "comment.edited",
			gitlabNoteWebhookBody(102, "update", false, 1, 0))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
		tgtCommentID := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "102").TargetNumber
		var target *sdkmodel.IssueComment
		for _, cm := range fx.fm.issueComments("dst-group", "app", tgtIssueNum) {
			if strconv.FormatInt(cm.ID, 10) == tgtCommentID {
				target = cm
			}
		}
		require.NotNil(t, target)
		require.Equal(t, "second edited", target.Body)

		// deleted
		delete(fx.fm.bucket("src-group", "app").issueComments["1"], 101)
		job = processSingleEventJob(t, fx, "proc-ic-del", "comment.deleted",
			gitlabNoteWebhookBody(101, "update", false, 1, 0))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
		tgt101 := getMappingRow(t, fx.svc, model.MigrationObjectIssueComment, "101").TargetNumber
		require.EqualValues(t, 1, fx.fm.writeCount("DeleteIssueComment"))
		require.Nil(t, findFakeCommentByID(fx.fm.issueComments("dst-group", "app", tgtIssueNum), tgt101))
	})

	t.Run("system note source skipped without target touch", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{
			model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
		}, true)
		fx.fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Issue"})
		fx.fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 103, Body: "system", System: true})
		fx.fm.resetCounts()

		job := processSingleEventJob(t, fx, "proc-ic-system", "comment.created",
			gitlabNoteWebhookBody(103, "create", false, 1, 0))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
		require.Equal(t, 0, fx.fm.totalWrites(), "system note must not touch target at all")
		assertMappingAbsent(t, fx.svc, model.MigrationObjectIssueComment, "103")
	})

	t.Run("deleted comment kept when propagation disabled", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{
			model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
		}, false)
		fx.fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Issue"})
		fx.fm.seedIssueComment("src-group", "app", "1", sdkmodel.IssueComment{ID: 101, Body: "keep me"})
		seedMigrationFixtureTargets(t, fx)
		delete(fx.fm.bucket("src-group", "app").issueComments["1"], 101)

		job := processSingleEventJob(t, fx, "proc-ic-del-noprop", "comment.deleted",
			gitlabNoteWebhookBody(101, "update", false, 1, 0))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
		tgtIssueNum := getMappingRow(t, fx.svc, model.MigrationObjectIssue, "1").TargetNumber
		require.Len(t, fx.fm.issueComments("dst-group", "app", tgtIssueNum), 1)
		require.Equal(t, 0, fx.fm.writeCount("DeleteIssueComment"))
	})

	t.Run("deleted unknown comment no-ops", func(t *testing.T) {
		fx := setupMigrationEventFixture(t, []string{
			model.MigrationMetadataIssue, model.MigrationMetadataIssueComment,
		}, true)
		fx.fm.seedIssue("src-group", "app", sdkmodel.Issue{Number: "1", Title: "Issue"})
		seedMigrationFixtureTargets(t, fx)
		job := processSingleEventJob(t, fx, "proc-ic-unknown", "comment.deleted",
			gitlabNoteWebhookBody(999, "update", false, 1, 0))
		require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
	})
}

func findFakeCommentByID(list []*sdkmodel.IssueComment, id string) *sdkmodel.IssueComment {
	for _, c := range list {
		if c != nil && strconv.FormatInt(c.ID, 10) == id {
			return c
		}
	}
	return nil
}

// TestMigrationProcessEvent_CRComments 覆盖 MR 备注事件:创建/编辑/system 跳过/删除传播。
func TestMigrationProcessEvent_CRComments(t *testing.T) {
	fx := setupMigrationEventFixture(t, []string{
		model.MigrationMetadataPullRequest, model.MigrationMetadataCRComment,
	}, true)
	fx.fm.seedCR("src-group", "app", sdkmodel.ChangeRequest{
		Number: "1", Title: "MR", SourceBranch: "feat", TargetBranch: "main",
	})
	fx.fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 301, Body: "note"})
	fx.fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 302, Body: "system", System: true})
	seedMigrationFixtureTargets(t, fx)
	tgtMRNum := getMappingRow(t, fx.svc, model.MigrationObjectPR, "1").TargetNumber
	require.Len(t, fx.fm.crNotes("dst-group", "app", tgtMRNum), 1)

	// created
	fx.fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 303, Body: "new note"})
	job := processSingleEventJob(t, fx, "proc-cr-note-create", "comment.created",
		gitlabNoteWebhookBody(303, "create", false, 0, 1))
	require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
	require.Len(t, fx.fm.crNotes("dst-group", "app", tgtMRNum), 2)

	// edited
	fx.fm.seedCRNote("src-group", "app", "1", sdkmodel.IssueComment{ID: 303, Body: "new note edited"})
	job = processSingleEventJob(t, fx, "proc-cr-note-edit", "comment.edited",
		gitlabNoteWebhookBody(303, "update", false, 0, 1))
	require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
	tgtNoteID := getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "303").TargetNumber
	require.NotNil(t, findFakeCommentByID(fx.fm.crNotes("dst-group", "app", tgtMRNum), tgtNoteID))

	// system note skipped
	fx.fm.resetCounts()
	job = processSingleEventJob(t, fx, "proc-cr-note-system", "comment.created",
		gitlabNoteWebhookBody(302, "create", false, 0, 1))
	require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
	require.Len(t, fx.fm.crNotes("dst-group", "app", tgtMRNum), 2)
	require.Equal(t, 0, fx.fm.writeCount("CreateCRNote"))
	require.Equal(t, 0, fx.fm.writeCount("UpdateCRNote"))
	require.Equal(t, 0, fx.fm.writeCount("DeleteCRNote"))
	delete(fx.fm.bucket("src-group", "app").crNotes["1"], "301")
	job = processSingleEventJob(t, fx, "proc-cr-note-del", "comment.deleted",
		gitlabNoteWebhookBody(301, "update", false, 0, 1))
	require.Equal(t, model.MigrationEventStatusSucceeded, job.Status)
	tgt301 := getMappingRow(t, fx.svc, model.MigrationObjectCRComment, "301").TargetNumber
	require.EqualValues(t, 1, fx.fm.writeCount("DeleteCRNote"))
	require.Nil(t, findFakeCommentByID(fx.fm.crNotes("dst-group", "app", tgtMRNum), tgt301))
}

// TestMigrationEvents_PrepareInitializesEventWatermark 验证 prepare 在种子开始前
// 用源仓历史 webhook 事件最大 ID 初始化 EventWatermark:历史事件不回放,
// prepare 之后到达的事件由扫描按水位补齐。
func TestMigrationEvents_PrepareInitializesEventWatermark(t *testing.T) {
	fx := setupMigrationParityFixture(t, []string{model.MigrationMetadataIssue}, nil)
	ctx := context.Background()

	_ = createWebhookEventRow(t, fx.svc, fx.srcRepo.Key, "prep-hist-1", "issue.updated",
		gitlabIssueWebhookBody(1, "update"))
	e2 := createWebhookEventRow(t, fx.svc, fx.srcRepo.Key, "prep-hist-2", "issue.updated",
		gitlabIssueWebhookBody(1, "update"))

	rep, err := fx.svc.PrepareMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "prepare report: %+v", rep)

	mr, err := fx.svc.migrationRepos.Get(ctx, fx.mr.ID)
	require.NoError(t, err)
	require.Equal(t, e2.ID, mr.EventWatermark, "prepare must initialize event watermark to history max id")
	require.Equal(t, model.MigrationPhaseDualWrite, mr.State)

	// prepare 之后的新事件可被扫描到,历史事件不重放入队。
	e3 := createWebhookEventRow(t, fx.svc, fx.srcRepo.Key, "prep-after-1", "issue.updated",
		gitlabIssueWebhookBody(2, "update"))
	n, err := fx.svc.scanMissedMigrationEvents(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n, "only the post-prepare event should be enqueued")
	jobs := listMigrationJobsByRepo(t, fx.svc, fx.mr.ID, 10)
	require.Len(t, jobs, 1)
	require.NotNil(t, jobs[0].EventID)
	require.Equal(t, e3.ID, *jobs[0].EventID)
	require.Equal(t, "2", jobs[0].SourceKey)

	mr, err = fx.svc.migrationRepos.Get(ctx, fx.mr.ID)
	require.NoError(t, err)
	require.Equal(t, e3.ID, mr.EventWatermark)
}

// TestAddMigrationRepo_RejectsSourceRepoBoundByOtherActiveCampaign 验证同一源仓
// 不能被两个非终态活动同时绑定(AddMigrationRepo 守卫 + Prepare preflight)。
func TestAddMigrationRepo_RejectsSourceRepoBoundByOtherActiveCampaign(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	srcPlat, tgtPlat, srcRepo := seedMigrationPlatforms(t, svc)

	c1, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "c1", SourcePlatformID: srcPlat.ID, TargetPlatformID: tgtPlat.ID,
		CallbackURL: "https://ferry.example/hook",
	})
	require.NoError(t, err)
	_, err = svc.AddMigrationRepo(ctx, c1.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: srcRepo.Key, TargetOwner: "dst-group", TargetName: "app",
	})
	require.NoError(t, err)

	c2, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "c2", SourcePlatformID: srcPlat.ID, TargetPlatformID: tgtPlat.ID,
		CallbackURL: "https://ferry.example/hook2",
	})
	require.NoError(t, err)
	_, err = svc.AddMigrationRepo(ctx, c2.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: srcRepo.Key, TargetOwner: "dst-group", TargetName: "app",
	})
	require.ErrorIs(t, err, ErrMigrationInvalid)
	require.Contains(t, err.Error(), "already bound")

	// 终态活动的历史绑定不阻塞新活动。
	require.NoError(t, svc.migrationCampaigns.UpdateFields(ctx, c1.ID, map[string]any{
		"phase": model.MigrationPhaseCompleted,
	}))
	mr2, err := svc.AddMigrationRepo(ctx, c2.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: srcRepo.Key, TargetOwner: "dst-group", TargetName: "app",
	})
	require.NoError(t, err)
	require.Equal(t, model.MigrationRepoStatePending, mr2.State)

	// Prepare preflight:绕过 AddMigrationRepo 直接落库的重复绑定必须被拒绝。
	c3, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "c3", SourcePlatformID: srcPlat.ID, TargetPlatformID: tgtPlat.ID,
		CallbackURL: "https://ferry.example/hook3",
	})
	require.NoError(t, err)
	require.NoError(t, svc.migrationRepos.Create(ctx, &model.MigrationRepo{
		CampaignID: c3.ID, SourceRepoKey: srcRepo.Key,
		TargetOwner: "dst-group", TargetName: "app3", State: model.MigrationRepoStatePending,
	}))
	_, err = svc.PrepareMigration(ctx, c3.ID)
	require.ErrorIs(t, err, ErrMigrationInvalid)
	require.Contains(t, err.Error(), "already bound")
}

// TestMigrationEvents_ScanAndScheduleAccumulateRepoErrors 验证扫描/调度按仓库
// 累计首个错误并继续处理其它仓库,不因单个仓库异常中断整轮。
func TestMigrationEvents_ScanAndScheduleAccumulateRepoErrors(t *testing.T) {
	fx := setupMigrationEventFixture(t, []string{model.MigrationMetadataIssue}, true)
	ctx := context.Background()

	require.NoError(t, fx.svc.db.Create(&model.Repo{
		Key: "src/app2", ProjectID: 1, Name: "app2", PlatformID: fx.srcPlat.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "src-group", PlatformRepo: "app2",
	}).Error)
	c2, err := fx.svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "second-ok", SourcePlatformID: fx.srcPlat.ID, TargetPlatformID: fx.tgtPlat.ID,
		MetadataTypes: []string{model.MigrationMetadataIssue}, CallbackURL: "https://ferry.example/hook2",
	})
	require.NoError(t, err)
	mr2, err := fx.svc.AddMigrationRepo(ctx, c2.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: "src/app2", TargetOwner: "dst-group", TargetName: "app2",
	})
	require.NoError(t, err)
	require.NoError(t, fx.svc.migrationCampaigns.UpdateFields(ctx, c2.ID, map[string]any{
		"phase": model.MigrationPhaseDualWrite,
	}))
	require.NoError(t, fx.svc.migrationRepos.UpdateFields(ctx, mr2.ID, map[string]any{
		"state": model.MigrationPhaseDualWrite,
	}))
	// 损坏首个活动的策略 JSON,第二个活动保持正常。
	require.NoError(t, fx.svc.migrationCampaigns.UpdateFields(ctx, fx.c.ID, map[string]any{
		"policy": "{broken",
	}))
	ev2 := createWebhookEventRow(t, fx.svc, "src/app2", "accum-1", "issue.updated",
		gitlabIssueWebhookBody(4, "update"))

	n, err := fx.svc.scanMissedMigrationEvents(ctx)
	require.Error(t, err, "broken first repo error must be returned")
	require.Equal(t, 1, n, "healthy second repo must still be scanned")
	jobs := listMigrationJobsByRepo(t, fx.svc, mr2.ID, 10)
	require.Len(t, jobs, 1)
	require.NotNil(t, jobs[0].EventID)
	require.Equal(t, ev2.ID, *jobs[0].EventID)

	n, err = fx.svc.scheduleDueMigrationSweeps(ctx, time.Now().UTC())
	require.Error(t, err, "broken first repo error must be returned")
	require.Equal(t, 1, n, "healthy second repo must still be scheduled")
	jobs = listMigrationJobsByRepo(t, fx.svc, mr2.ID, 10)
	sweepJobs := 0
	for _, j := range jobs {
		if j.Kind == model.MigrationEventKindSweep {
			sweepJobs++
		}
	}
	require.Equal(t, 1, sweepJobs)
}

func TestPrepareMigration_RetryKeepsZeroEventWatermark(t *testing.T) {
	fx := setupMigrationParityFixture(t, []string{model.MigrationMetadataIssue}, nil)
	ctx := context.Background()
	// 模拟「首轮 prepare 已创建源仓 webhook 后失败」:source_webhook_id 已持久化,
	// event_watermark 合法为 0(之前无历史事件)。重试 prepare 不得重算水位跳过
	// 失败尝试期间新到达的事件。
	require.NoError(t, fx.svc.migrationRepos.UpdateFields(ctx, fx.mr.ID, map[string]any{"source_webhook_id": 77}))
	_ = createWebhookEventRow(t, fx.svc, fx.srcRepo.Key, "prep-retry-ev-1", "issue.updated",
		gitlabIssueWebhookBody(1, "update"))

	rep, err := fx.svc.PrepareMigration(ctx, fx.c.ID)
	require.NoError(t, err)
	require.True(t, rep.Passed, "prepare report: %+v", rep)
	mr, err := fx.svc.migrationRepos.Get(ctx, fx.mr.ID)
	require.NoError(t, err)
	require.EqualValues(t, 0, mr.EventWatermark, "retry must preserve initialized zero watermark")
	require.EqualValues(t, 77, mr.SourceWebhookID)
}
