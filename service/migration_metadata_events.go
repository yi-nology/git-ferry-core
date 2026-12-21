package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/logx"
	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
	sdkprov "github.com/yi-nology/go-git-platform/provider"
)

const (
	// migrationEventScanBatch 补偿扫描单批拉取 webhook 事件上限。
	migrationEventScanBatch = 200
	// migrationJobLease 元数据事件作业认领租约(崩溃后由其它实例接管)。
	migrationJobLease = 2 * time.Minute
	// migrationJobTimeout 单条作业处理超时上界。
	migrationJobTimeout = 2 * time.Minute
	// migrationJobBatch 单轮认领作业上限。
	migrationJobBatch = 10
)

// migrationPhaseAllowsMetadataSync 判断搬迁阶段/仓库对状态是否允许元数据双写。
func migrationPhaseAllowsMetadataSync(phase string) bool {
	switch phase {
	case model.MigrationPhaseDualWrite, model.MigrationPhaseVerifying, model.MigrationPhaseCutover:
		return true
	default:
		return false
	}
}

// migrationWebhookPayload GitLab webhook 中元数据事件所需的最小字段集。
type migrationWebhookPayload struct {
	ObjectKind       string `json:"object_kind"`
	ObjectAttributes struct {
		IID    int64  `json:"iid"`
		ID     int64  `json:"id"`
		Action string `json:"action"`
		System bool   `json:"system"`
	} `json:"object_attributes"`
	Issue struct {
		IID int64 `json:"iid"`
	} `json:"issue"`
	MergeRequest struct {
		IID int64 `json:"iid"`
	} `json:"merge_request"`
}

// parseMigrationWebhookTarget 从 GitLab 原始 payload 推导元数据对象类型、
// 源身份键与依赖的元数据类型;非元数据事件/不可解析 payload 返回 ok=false。
func parseMigrationWebhookTarget(ev *model.WebhookEvent) (objectType, sourceKey, requiredType string, ok bool) {
	if ev == nil || len(ev.Payload) == 0 {
		return "", "", "", false
	}
	var pl migrationWebhookPayload
	if err := json.Unmarshal(ev.Payload, &pl); err != nil {
		return "", "", "", false
	}
	switch pl.ObjectKind {
	case "issue":
		if pl.ObjectAttributes.IID <= 0 {
			return "", "", "", false
		}
		return model.MigrationObjectIssue, strconv.FormatInt(pl.ObjectAttributes.IID, 10),
			model.MigrationMetadataIssue, true
	case "merge_request":
		if pl.ObjectAttributes.IID <= 0 {
			return "", "", "", false
		}
		return model.MigrationObjectPR, strconv.FormatInt(pl.ObjectAttributes.IID, 10),
			model.MigrationMetadataPullRequest, true
	case "note":
		if pl.ObjectAttributes.System {
			return "", "", "", false
		}
		noteID := pl.ObjectAttributes.ID
		if noteID <= 0 {
			return "", "", "", false
		}
		if pl.Issue.IID > 0 {
			return model.MigrationObjectIssueComment,
				fmt.Sprintf("issue:%d:%d", pl.Issue.IID, noteID),
				model.MigrationMetadataIssueComment, true
		}
		if pl.MergeRequest.IID > 0 {
			return model.MigrationObjectCRComment,
				fmt.Sprintf("mr:%d:%d", pl.MergeRequest.IID, noteID),
				model.MigrationMetadataCRComment, true
		}
		return "", "", "", false
	default:
		return "", "", "", false
	}
}

// enqueueMigrationEvent 将一条已入库 webhook 事件投递为元数据增量作业:
// 对每个绑定该源仓的活动内仓库对(阶段允许、策略包含对应元数据类型)
// 入队一条 job;唯一约束 (repo_id, event_id) 保证幂等。
func (s *Service) enqueueMigrationEvent(ctx context.Context, repoKey string, ev *model.WebhookEvent) error {
	_, err := s.enqueueMigrationEventCount(ctx, repoKey, ev)
	return err
}

// enqueueMigrationEventCount 同 enqueueMigrationEvent,返回新入队作业数。
func (s *Service) enqueueMigrationEventCount(ctx context.Context, repoKey string, ev *model.WebhookEvent) (int, error) {
	if s == nil || s.migrationRepos == nil || s.migrationCampaigns == nil || s.migrationJobs == nil {
		return 0, nil
	}
	objectType, sourceKey, requiredType, ok := parseMigrationWebhookTarget(ev)
	if !ok {
		return 0, nil
	}
	repos, err := s.migrationRepos.ListBySourceRepo(ctx, repoKey)
	if err != nil {
		return 0, errors.Wrap(err, "list migration repos by source repo")
	}
	enqueued := 0
	var firstErr error
	for _, mr := range repos {
		if mr == nil || !migrationPhaseAllowsMetadataSync(mr.State) {
			continue
		}
		c, cerr := s.migrationCampaigns.Get(ctx, mr.CampaignID)
		if cerr != nil {
			if errors.Is(cerr, repository.ErrNotFound) {
				continue
			}
			if firstErr == nil {
				firstErr = errors.Wrap(cerr, "load migration campaign")
			}
			continue
		}
		if !migrationPhaseAllowsMetadataSync(c.Phase) {
			continue
		}
		policy, perr := model.ParseMigrationPolicy(c.Policy)
		if perr != nil {
			if firstErr == nil {
				firstErr = perr
			}
			continue
		}
		if len(policy.MetadataTypes) == 0 || !model.HasMigrationMetadataType(policy.MetadataTypes, requiredType) {
			continue
		}
		eventID := ev.ID
		job := &model.MigrationEventJob{
			CampaignID: c.ID,
			RepoID:     mr.ID,
			EventID:    &eventID,
			Kind:       model.MigrationEventKindEvent,
			ObjectType: objectType,
			SourceKey:  sourceKey,
			Status:     model.MigrationEventStatusPending,
		}
		created, eerr := s.migrationJobs.EnqueueEvent(ctx, job)
		if eerr != nil {
			if firstErr == nil {
				firstErr = errors.Wrap(eerr, "enqueue migration event job")
			}
			continue
		}
		if created {
			enqueued++
		}
	}
	return enqueued, firstErr
}

// scanMissedMigrationEvents 补偿扫描:按 repo.EventWatermark 游标补齐
// webhook_events 中未入队的元数据事件(入队失败/进程崩溃/旧数据),并推进水位。
// 返回本轮新入队作业数。
func (s *Service) scanMissedMigrationEvents(ctx context.Context) (int, error) {
	if s == nil || s.migrationRepos == nil || s.migrationCampaigns == nil ||
		s.migrationJobs == nil || s.webhooks == nil || s.webhooks.eventRepository == nil {
		return 0, nil
	}
	repos, err := s.migrationRepos.ListActive(ctx)
	if err != nil {
		return 0, errors.Wrap(err, "list active migration repos")
	}
	enqueued := 0
	var firstErr error
	for _, mr := range repos {
		if mr == nil {
			continue
		}
		if ctx.Err() != nil {
			setMigrationFirstErr(&firstErr, ctx.Err())
			break
		}
		n, rerr := s.scanMigrationRepoEvents(ctx, mr)
		enqueued += n
		if rerr != nil {
			// 单仓库失败不阻断其它仓库扫描:记录首个错误后继续。
			setMigrationFirstErr(&firstErr, rerr)
		}
	}
	return enqueued, firstErr
}

// scanMigrationRepoEvents 补偿扫描单个仓库对:按 EventWatermark 游标补齐漏投事件
// 并推进水位;返回本仓库新入队作业数。
func (s *Service) scanMigrationRepoEvents(ctx context.Context, mr *model.MigrationRepo) (int, error) {
	c, cerr := s.migrationCampaigns.Get(ctx, mr.CampaignID)
	if cerr != nil {
		if errors.Is(cerr, repository.ErrNotFound) {
			return 0, nil
		}
		return 0, errors.Wrap(cerr, "load migration campaign")
	}
	if !migrationPhaseAllowsMetadataSync(c.Phase) {
		return 0, nil
	}
	policy, perr := model.ParseMigrationPolicy(c.Policy)
	if perr != nil {
		return 0, perr
	}
	if len(policy.MetadataTypes) == 0 {
		return 0, nil
	}
	maxID, merr := s.webhooks.eventRepository.MaxEventIDByRepo(ctx, mr.SourceRepoKey)
	if merr != nil {
		return 0, errors.Wrapf(merr, "max webhook event id for %s", mr.SourceRepoKey)
	}
	after := mr.EventWatermark
	if after > maxID {
		after = maxID
		if uerr := s.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{"event_watermark": maxID}); uerr != nil {
			return 0, errors.Wrap(uerr, "clamp migration event watermark")
		}
	}
	if maxID <= after {
		return 0, nil
	}
	events, lerr := s.webhooks.eventRepository.ListEventsAfter(ctx, mr.SourceRepoKey, after, migrationEventScanBatch)
	if lerr != nil {
		return 0, errors.Wrapf(lerr, "list webhook events after %d for %s", after, mr.SourceRepoKey)
	}
	enqueued := 0
	watermark := after
	persistWatermark := func() error {
		if watermark <= mr.EventWatermark {
			return nil
		}
		if uerr := s.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{"event_watermark": watermark}); uerr != nil {
			return errors.Wrap(uerr, "advance migration event watermark")
		}
		return nil
	}
	for _, ev := range events {
		if ev == nil {
			continue
		}
		if ev.ID > maxID {
			break
		}
		if ctx.Err() != nil {
			_ = persistWatermark()
			return enqueued, ctx.Err()
		}
		n, eerr := s.enqueueMigrationEventCount(ctx, mr.SourceRepoKey, ev)
		if eerr != nil {
			_ = persistWatermark()
			return enqueued, eerr
		}
		enqueued += n
		if ev.ID > watermark {
			watermark = ev.ID
		}
	}
	if len(events) < migrationEventScanBatch && maxID > watermark {
		watermark = maxID
	}
	if err := persistWatermark(); err != nil {
		return enqueued, err
	}
	return enqueued, nil
}

// migrationObjectTypeRequested 判断策略元数据类型是否覆盖给定事件对象类型。
func migrationObjectTypeRequested(policy model.MigrationPolicy, objectType string) bool {
	types := policy.MetadataTypes
	switch objectType {
	case model.MigrationObjectIssue:
		return model.HasMigrationMetadataType(types, model.MigrationMetadataIssue)
	case model.MigrationObjectIssueComment:
		return model.HasMigrationMetadataType(types, model.MigrationMetadataIssueComment)
	case model.MigrationObjectPR:
		return model.HasMigrationMetadataType(types, model.MigrationMetadataPullRequest)
	case model.MigrationObjectCRComment:
		return model.HasMigrationMetadataType(types, model.MigrationMetadataCRComment)
	default:
		return true
	}
}

// loadMigrationJobContext 加载作业上下文并构造 metaSync;skip=true 表示活动/
// 仓库对已不处于允许阶段或作业对象类型不在策略范围内(调用方按 no-op 完成)。
func (s *Service) loadMigrationJobContext(ctx context.Context, job *model.MigrationEventJob) (
	ms *metaSync, policy model.MigrationPolicy, c *model.MigrationCampaign, mr *model.MigrationRepo, skip bool, err error,
) {
	if job == nil {
		return nil, model.MigrationPolicy{}, nil, nil, true, nil
	}
	if s.migrationCampaigns == nil || s.migrationRepos == nil {
		return nil, model.MigrationPolicy{}, nil, nil, true, nil
	}
	c, err = s.migrationCampaigns.Get(ctx, job.CampaignID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, model.MigrationPolicy{}, nil, nil, true, nil
		}
		return nil, model.MigrationPolicy{}, nil, nil, false, errors.Wrap(err, "load migration campaign")
	}
	if !migrationPhaseAllowsMetadataSync(c.Phase) {
		return nil, model.MigrationPolicy{}, c, nil, true, nil
	}
	mr, err = s.migrationRepos.Get(ctx, job.RepoID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, model.MigrationPolicy{}, c, nil, true, nil
		}
		return nil, model.MigrationPolicy{}, c, nil, false, errors.Wrap(err, "load migration repo")
	}
	if mr.CampaignID != c.ID || !migrationPhaseAllowsMetadataSync(mr.State) {
		return nil, model.MigrationPolicy{}, c, mr, true, nil
	}
	policy, err = model.ParseMigrationPolicy(c.Policy)
	if err != nil {
		return nil, model.MigrationPolicy{}, c, mr, false, err
	}
	if len(policy.MetadataTypes) == 0 || !migrationObjectTypeRequested(policy, job.ObjectType) {
		return nil, policy, c, mr, true, nil
	}
	ms, err = s.loadMetaSync(ctx, c, policy, mr)
	if err != nil {
		return nil, policy, c, mr, false, err
	}
	if err := ms.requireMeta(); err != nil {
		return nil, policy, c, mr, false, err
	}
	return ms, policy, c, mr, false, nil
}

// processMigrationEventJob 应用单条元数据事件作业:回查源平台权威状态,
// 存在则收敛到目标,缺失则按 policy.PropagateDeletes 执行删除传播。
func (s *Service) processMigrationEventJob(ctx context.Context, job *model.MigrationEventJob) error {
	ms, policy, _, _, skip, err := s.loadMigrationJobContext(ctx, job)
	if err != nil {
		return err
	}
	if skip || ms == nil {
		return nil
	}
	srcOwner, srcRepo := ms.srcOwnerRepo()
	srcPlat := ms.srcPlat
	meta := ms.meta

	switch job.ObjectType {
	case model.MigrationObjectIssue:
		src, gerr := meta.GetIssue(ctx, srcPlat, srcOwner, srcRepo, job.SourceKey)
		if gerr != nil {
			if isMigrationNotFound(gerr) {
				return s.handleDeletedSourceIssue(ctx, ms, policy.PropagateDeletes, job.SourceKey)
			}
			return errors.Wrapf(gerr, "get source issue %s", job.SourceKey)
		}
		if src == nil {
			return s.handleDeletedSourceIssue(ctx, ms, policy.PropagateDeletes, job.SourceKey)
		}
		_, err := ms.ensureIssue(ctx, src)
		return err

	case model.MigrationObjectPR:
		src, gerr := meta.GetCR(ctx, srcPlat, srcOwner, srcRepo, job.SourceKey)
		if gerr != nil {
			if isMigrationNotFound(gerr) {
				return s.handleDeletedSourceCR(ctx, ms, policy.PropagateDeletes, job.SourceKey)
			}
			return errors.Wrapf(gerr, "get source change request %s", job.SourceKey)
		}
		if src == nil {
			return s.handleDeletedSourceCR(ctx, ms, policy.PropagateDeletes, job.SourceKey)
		}
		_, err := ms.ensureCR(ctx, src)
		return err

	case model.MigrationObjectIssueComment:
		iid, noteID, ok := parseMigrationCommentKey(job.SourceKey, "issue")
		if !ok {
			logx.Warn("migration event: invalid issue comment source key", "key", job.SourceKey)
			return nil
		}
		srcIssue, gerr := meta.GetIssue(ctx, srcPlat, srcOwner, srcRepo, iid)
		if gerr != nil {
			if isMigrationNotFound(gerr) {
				if !policy.PropagateDeletes {
					logx.Warn("migration event: source issue missing and delete propagation disabled",
						"issue", iid, "note", noteID)
					return nil
				}
				return s.closeTargetIssueForDeletedSource(ctx, ms, iid)
			}
			return errors.Wrapf(gerr, "get source issue %s", iid)
		}
		if srcIssue == nil {
			if !policy.PropagateDeletes {
				return nil
			}
			return s.closeTargetIssueForDeletedSource(ctx, ms, iid)
		}
		comments, lerr := meta.ListIssueComments(ctx, srcPlat, srcOwner, srcRepo, iid)
		if lerr != nil {
			return errors.Wrapf(lerr, "list source comments for issue #%s", iid)
		}
		wantID, _ := strconv.ParseInt(noteID, 10, 64)
		var found *sdkmodel.IssueComment
		for _, cm := range comments {
			if cm != nil && cm.ID == wantID {
				found = cm
				break
			}
		}
		if found != nil && found.System {
			// 源系统备注绝不镜像/触碰目标。
			return nil
		}
		targetIssueNumber, ierr := ms.ensureIssue(ctx, srcIssue)
		if ierr != nil {
			return ierr
		}
		if found != nil {
			return ms.ensureIssueComment(ctx, targetIssueNumber, found)
		}
		if !policy.PropagateDeletes {
			logx.Warn("migration event: source issue comment missing and delete propagation disabled",
				"issue", iid, "note", noteID)
			return nil
		}
		return s.deleteTargetIssueCommentMapping(ctx, ms, noteID, targetIssueNumber)

	case model.MigrationObjectCRComment:
		iid, noteID, ok := parseMigrationCommentKey(job.SourceKey, "mr")
		if !ok {
			logx.Warn("migration event: invalid cr comment source key", "key", job.SourceKey)
			return nil
		}
		srcCR, gerr := meta.GetCR(ctx, srcPlat, srcOwner, srcRepo, iid)
		if gerr != nil {
			if isMigrationNotFound(gerr) {
				if !policy.PropagateDeletes {
					logx.Warn("migration event: source change request missing and delete propagation disabled",
						"mr", iid, "note", noteID)
					return nil
				}
				return s.closeTargetCRForDeletedSource(ctx, ms, iid)
			}
			return errors.Wrapf(gerr, "get source change request %s", iid)
		}
		if srcCR == nil {
			if !policy.PropagateDeletes {
				return nil
			}
			return s.closeTargetCRForDeletedSource(ctx, ms, iid)
		}
		notes, lerr := meta.ListCRNotes(ctx, srcPlat, srcOwner, srcRepo, iid)
		if lerr != nil {
			return errors.Wrapf(lerr, "list source notes for change request !%s", iid)
		}
		wantID, _ := strconv.ParseInt(noteID, 10, 64)
		var found *sdkmodel.IssueComment
		for _, n := range notes {
			if n != nil && n.ID == wantID {
				found = n
				break
			}
		}
		if found != nil && found.System {
			// 源系统备注绝不镜像/触碰目标。
			return nil
		}
		targetCRNumber, ierr := ms.ensureCR(ctx, srcCR)
		if ierr != nil {
			return ierr
		}
		if found != nil {
			return ms.ensureCRComment(ctx, targetCRNumber, found)
		}
		if !policy.PropagateDeletes {
			logx.Warn("migration event: source cr note missing and delete propagation disabled",
				"mr", iid, "note", noteID)
			return nil
		}
		return s.deleteTargetCRNoteMapping(ctx, ms, noteID, targetCRNumber)
	default:
		return nil
	}
}

// parseMigrationCommentKey 解析 issue:<iid>:<noteID> / mr:<iid>:<noteID>。
func parseMigrationCommentKey(key, prefix string) (string, string, bool) {
	parts := strings.Split(strings.TrimSpace(key), ":")
	if len(parts) != 3 || parts[0] != prefix || parts[1] == "" || parts[2] == "" {
		return "", "", false
	}
	if _, err := strconv.ParseInt(parts[1], 10, 64); err != nil {
		return "", "", false
	}
	if _, err := strconv.ParseInt(parts[2], 10, 64); err != nil {
		return "", "", false
	}
	return parts[1], parts[2], true
}

// isMigrationNotFound 统一判断 SDK/平台 not-found(哨兵 + HTTP 404 分类)。
func isMigrationNotFound(err error) bool {
	return err != nil && (sdkprov.IsNotFound(err) || errors.Is(err, sdkprov.ErrNotFound))
}

// handleDeletedSourceIssue 源 issue 已不存在:按策略关闭映射的目标 issue 或告警。
func (s *Service) handleDeletedSourceIssue(ctx context.Context, ms *metaSync, propagate bool, sourceKey string) error {
	if !propagate {
		logx.Warn("migration event: source issue missing and delete propagation disabled", "issue", sourceKey)
		return nil
	}
	return s.closeTargetIssueForDeletedSource(ctx, ms, sourceKey)
}

// handleDeletedSourceCR 源 MR 已不存在:按策略关闭映射的目标 MR 或告警。
func (s *Service) handleDeletedSourceCR(ctx context.Context, ms *metaSync, propagate bool, sourceKey string) error {
	if !propagate {
		logx.Warn("migration event: source change request missing and delete propagation disabled", "mr", sourceKey)
		return nil
	}
	return s.closeTargetCRForDeletedSource(ctx, ms, sourceKey)
}

func (s *Service) closeTargetIssueForDeletedSource(ctx context.Context, ms *metaSync, sourceKey string) error {
	m, err := ms.findMapping(ctx, model.MigrationObjectIssue, sourceKey)
	if err != nil {
		return err
	}
	if m == nil || strings.TrimSpace(m.TargetNumber) == "" {
		logx.Warn("migration event: deleted source issue has no target mapping", "issue", sourceKey)
		return nil
	}
	return s.closeTargetIssue(ctx, ms, m.TargetNumber)
}

func (s *Service) closeTargetCRForDeletedSource(ctx context.Context, ms *metaSync, sourceKey string) error {
	m, err := ms.findMapping(ctx, model.MigrationObjectPR, sourceKey)
	if err != nil {
		return err
	}
	if m == nil || strings.TrimSpace(m.TargetNumber) == "" {
		logx.Warn("migration event: deleted source change request has no target mapping", "mr", sourceKey)
		return nil
	}
	return s.closeTargetCR(ctx, ms, m.TargetNumber)
}

func (s *Service) closeTargetIssue(ctx context.Context, ms *metaSync, targetNumber string) error {
	owner, repo := ms.tgtOwnerRepo()
	cur, err := ms.meta.GetIssue(ctx, ms.tgtPlat, owner, repo, targetNumber)
	if err != nil {
		if isMigrationNotFound(err) {
			return nil
		}
		return errors.Wrapf(err, "get target issue %s", targetNumber)
	}
	if cur != nil && cur.State == sdkmodel.IssueStateClosed {
		return nil
	}
	if _, err := ms.meta.CloseIssue(ctx, ms.tgtPlat, owner, repo, targetNumber); err != nil {
		if isMigrationNotFound(err) {
			return nil
		}
		return errors.Wrapf(err, "close target issue %s", targetNumber)
	}
	return nil
}

func (s *Service) closeTargetCR(ctx context.Context, ms *metaSync, targetNumber string) error {
	owner, repo := ms.tgtOwnerRepo()
	cur, err := ms.meta.GetCR(ctx, ms.tgtPlat, owner, repo, targetNumber)
	if err != nil {
		if isMigrationNotFound(err) {
			return nil
		}
		return errors.Wrapf(err, "get target change request %s", targetNumber)
	}
	if cur != nil && (cur.State == sdkmodel.CRStateClosed || cur.State == sdkmodel.CRStateMerged) {
		return nil
	}
	if _, err := ms.meta.CloseCR(ctx, ms.tgtPlat, owner, repo, targetNumber); err != nil {
		if isMigrationNotFound(err) {
			return nil
		}
		return errors.Wrapf(err, "close target change request %s", targetNumber)
	}
	return nil
}

func (s *Service) deleteTargetIssueCommentMapping(ctx context.Context, ms *metaSync, noteKey, parentTargetIssue string) error {
	m, err := ms.findMapping(ctx, model.MigrationObjectIssueComment, noteKey)
	if err != nil {
		return err
	}
	if m == nil || strings.TrimSpace(m.TargetNumber) == "" {
		logx.Warn("migration event: deleted source issue comment has no target mapping", "note", noteKey)
		return nil
	}
	targetID, perr := strconv.ParseInt(strings.TrimSpace(m.TargetNumber), 10, 64)
	if perr != nil {
		return errors.Newf("invalid target issue comment id %q", m.TargetNumber)
	}
	parentTargetIssue = strings.TrimSpace(parentTargetIssue)
	if parentTargetIssue == "" {
		return errors.Newf("target issue number missing for deleted issue comment %s", noteKey)
	}
	owner, repo := ms.tgtOwnerRepo()
	if derr := ms.meta.DeleteIssueComment(ctx, ms.tgtPlat, owner, repo, parentTargetIssue, targetID); derr != nil {
		if isMigrationNotFound(derr) {
			return nil
		}
		return errors.Wrapf(derr, "delete target issue comment %d", targetID)
	}
	return nil
}

func (s *Service) deleteTargetCRNoteMapping(ctx context.Context, ms *metaSync, noteKey, parentTargetCR string) error {
	m, err := ms.findMapping(ctx, model.MigrationObjectCRComment, noteKey)
	if err != nil {
		return err
	}
	if m == nil || strings.TrimSpace(m.TargetNumber) == "" {
		logx.Warn("migration event: deleted source cr note has no target mapping", "note", noteKey)
		return nil
	}
	parentTargetCR = strings.TrimSpace(parentTargetCR)
	if parentTargetCR == "" {
		return errors.Newf("target change request number missing for deleted cr note %s", noteKey)
	}
	owner, repo := ms.tgtOwnerRepo()
	if derr := ms.meta.DeleteCRNote(ctx, ms.tgtPlat, owner, repo, parentTargetCR, strings.TrimSpace(m.TargetNumber)); derr != nil {
		if isMigrationNotFound(derr) {
			return nil
		}
		return errors.Wrapf(derr, "delete target change request note %s", m.TargetNumber)
	}
	return nil
}
