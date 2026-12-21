package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/ptrx"
	"github.com/oekit/pkg/stringx"

	"github.com/yi-nology/git-ferry-core/migration"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

// prepareWebhookEvents 迁移源仓订阅的 webhook 事件(与 GitLab adapter 的事件名一致)。
var prepareWebhookEvents = []string{"push", "tag_push", "issues", "merge_requests", "note"}

// PrepareMigration 执行 prepare 阶段:预检 + 目标仓准备 + Git 种子 + webhook/规则接线。
// 可重入:已完成(dual_write)的仓库对跳过;失败项记录在报告,活动保持 prepare。
func (s *Service) PrepareMigration(ctx context.Context, campaignID uint) (*migration.PrepareReport, error) {
	release, err := s.lockMigrationCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	defer release()

	c, err := s.GetMigrationCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	if c.Phase != model.MigrationPhasePrepare {
		return nil, migrationInvalid("prepare requires campaign phase=prepare (got %s)", c.Phase)
	}
	policy, err := model.ParseMigrationPolicy(c.Policy)
	if err != nil {
		return nil, err
	}
	if err := model.ValidateMigrationMetadataTypes(policy.MetadataTypes); err != nil {
		return nil, migrationInvalid("%s", err.Error())
	}
	if strings.TrimSpace(policy.CallbackURL) == "" {
		return nil, migrationInvalid("policy.callback_url is required for source webhook")
	}
	srcPlat, err := s.GetPlatformByID(ctx, c.SourcePlatformID)
	if err != nil {
		return nil, errors.Wrap(err, "load source platform")
	}
	tgtPlat, err := s.GetPlatformByID(ctx, c.TargetPlatformID)
	if err != nil {
		return nil, errors.Wrap(err, "load target platform")
	}
	repos, err := s.migrationRepos.ListByCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	if len(repos) == 0 {
		return nil, migrationInvalid("campaign has no repos; add one first")
	}
	if len(repos) > 1 && !strings.Contains(policy.CallbackURL, "{repo_key}") {
		return nil, migrationInvalid("callback_url must contain {repo_key} placeholder for multi-repo campaigns")
	}
	// preflight:源仓不得同时绑定其它非终态活动(映射身份键全局唯一)。
	for _, mr := range repos {
		if mr == nil {
			continue
		}
		if err := s.ensureMigrationSourceRepoUnbound(ctx, campaignID, mr.SourceRepoKey); err != nil {
			return nil, err
		}
	}

	report := &migration.PrepareReport{CampaignID: c.ID, Passed: true}
	for _, mr := range repos {
		rr := migration.PrepareRepoReport{RepoID: mr.ID, SourceRepoKey: mr.SourceRepoKey, TargetRepoKey: mr.TargetRepoKey}
		if mr.State == model.MigrationPhaseDualWrite {
			rr.Seeded = true
			rr.SeedTaskKey = mr.SyncTaskKey
			report.Repos = append(report.Repos, rr)
			continue
		}
		if err := s.prepareRepo(ctx, c, policy, mr, srcPlat, tgtPlat); err != nil {
			// 失败前已持久化的绑定(目标仓/任务)回填到报告,便于定位重试起点。
			rr.TargetRepoKey = mr.TargetRepoKey
			rr.SeedTaskKey = mr.SyncTaskKey
			rr.Error = err.Error()
			report.Passed = false
			dctx, dcancel := s.migrationCompensationCtx(ctx)
			_ = s.migrationRepos.UpdateFields(dctx, mr.ID, map[string]any{
				"state": model.MigrationPhaseFailed, "last_error": err.Error(),
			})
			dcancel()
			report.Repos = append(report.Repos, rr)
			continue
		}
		rr.Seeded = true
		rr.TargetRepoKey = mr.TargetRepoKey
		rr.SeedTaskKey = mr.SyncTaskKey
		report.Repos = append(report.Repos, rr)
	}
	if report.Passed {
		if err := s.setCampaignPhase(ctx, c, model.MigrationPhaseDualWrite); err != nil {
			return report, err
		}
	}
	return report, nil
}

func (s *Service) prepareRepo(ctx context.Context, c *model.MigrationCampaign, policy model.MigrationPolicy, mr *model.MigrationRepo, srcPlat, tgtPlat *model.Platform) error {
	run, err := s.startMigrationRun(ctx, c.ID, mr.ID, model.MigrationRunKindPreflight, "prepare", "")
	if err != nil {
		return err
	}
	if err := s.prepareRepoSteps(ctx, c, policy, mr, srcPlat, tgtPlat); err != nil {
		s.finishMigrationRun(ctx, run, model.MigrationRunStatusFailed, "", err)
		return err
	}
	s.finishMigrationRun(ctx, run, model.MigrationRunStatusSuccess, "prepared", nil)
	return nil
}

// maxMigrationEventID 返回源仓当前 webhook 历史事件最大 ID(无事件为 0)。
func (s *Service) maxMigrationEventID(ctx context.Context, sourceRepoKey string) (uint, error) {
	if s.webhooks == nil || s.webhooks.eventRepository == nil {
		return 0, nil
	}
	maxID, err := s.webhooks.eventRepository.MaxEventIDByRepo(ctx, sourceRepoKey)
	if err != nil {
		return 0, errors.Wrap(err, "max source webhook event id")
	}
	return maxID, nil
}

// callbackURLForRepo 把活动级回调地址模板中的 {repo_key} 替换为源仓 key
// (webhook 接收路由按 repoKey 区分仓库;单仓/无占位符 URL 原样使用)。
func callbackURLForRepo(callbackURL, sourceRepoKey string) string {
	return strings.ReplaceAll(strings.TrimSpace(callbackURL), "{repo_key}", sourceRepoKey)
}

func (s *Service) prepareRepoSteps(ctx context.Context, c *model.MigrationCampaign, policy model.MigrationPolicy, mr *model.MigrationRepo, srcPlat, tgtPlat *model.Platform) error {
	// targetBound 标记目标仓是否已由本搬迁绑定(未绑定则创建平台仓 + 本地 Repo 记录)。
	targetBound := mr.TargetRepoKey != ""
	// skipEmptyTargetGate 仅在已创建同步任务时跳过空仓闸门:sync_task_key 只在
	// 首次空仓闸门通过后、种子执行前持久化,因此被非空闸门拒绝的重试(仍为空)
	// 必须再次校验,不能仅凭已持久化的 target_repo_key 绕过;而部分种子失败后
	// 的重试(SyncTaskKey 非空)跳过校验由全量种子同步收敛。
	skipEmptyTargetGate := mr.SyncTaskKey != ""

	// 1) 源仓预检:存在、未归档、属于源平台/活动项目。
	srcRepo, err := s.GetRepo(ctx, mr.SourceRepoKey)
	if err != nil {
		return errors.Wrap(err, "load source repo")
	}
	if srcRepo.PlatformID != srcPlat.ID {
		return migrationInvalid("source repo does not belong to campaign source platform")
	}
	if normalizeMigrationProjectID(srcRepo.ProjectID) != normalizeMigrationProjectID(c.ProjectID) {
		return migrationInvalid("source repo project %d does not match campaign project %d",
			normalizeMigrationProjectID(srcRepo.ProjectID), normalizeMigrationProjectID(c.ProjectID))
	}
	srcRemote, err := s.migPlatform.CheckRepo(ctx, srcPlat, srcRepo.PlatformOwner, srcRepo.PlatformRepo)
	if err != nil {
		return errors.Wrap(err, "source repo preflight failed")
	}
	if srcRemote.Archived {
		return migrationInvalid("source repo is archived")
	}

	// 2) 目标仓:已绑定则复用;未绑定则创建平台仓 + 本地 Repo 记录。
	if !targetBound {
		created, cerr := s.migPlatform.CreateRepo(ctx, tgtPlat, mr.TargetOwner, mr.TargetName)
		if cerr != nil {
			// 平台建仓失败:上次尝试可能已在平台侧建成功但本地绑定未落库;
			// 探测已存在仓并复用,避免重试永远卡在 already exists。
			existing, perr := s.migPlatform.CheckRepo(ctx, tgtPlat, mr.TargetOwner, mr.TargetName)
			if perr != nil {
				return errors.Wrap(cerr, "create target repo on platform")
			}
			created = existing
		}
		var local *model.Repo
		existing, ferr := s.repos.repoRepository.FindByCloneURLInScope(ctx, created.CloneURL,
			normalizeMigrationProjectID(c.ProjectID), tgtPlat.ID)
		switch {
		case ferr == nil && existing != nil:
			// 本地 Repo 记录已存在(上次仅绑定落库失败):同项目+同平台才复用,避免跨项目拾取。
			local = existing
		case ferr != nil && !errors.Is(ferr, repository.ErrNotFound):
			return errors.Wrap(ferr, "lookup existing target repo")
		default:
			var lerr error
			local, lerr = s.CreateRepo(ctx, &model.CreateRepoRequest{
				ProjectID: c.ProjectID, Name: mr.TargetName,
				RemoteURL: created.CloneURL, PlatformID: tgtPlat.ID,
			})
			if lerr != nil {
				return errors.Wrap(lerr, "create target repo record")
			}
		}
		mr.TargetRepoKey = local.Key
		if err := s.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{
			"target_repo_key": mr.TargetRepoKey, "target_owner": mr.TargetOwner, "target_name": mr.TargetName,
		}); err != nil {
			return err
		}
	}
	tgtRepo, err := s.GetRepo(ctx, mr.TargetRepoKey)
	if err != nil {
		return errors.Wrap(err, "load target repo")
	}
	if !skipEmptyTargetGate {
		branches, err := s.migPlatform.ListBranches(ctx, tgtPlat, tgtRepo.PlatformOwner, tgtRepo.PlatformRepo)
		if err != nil {
			return errors.Wrap(err, "list target branches")
		}
		if len(branches) > 0 {
			return migrationInvalid("target repository %s/%s is not empty (%d branches)", tgtRepo.PlatformOwner, tgtRepo.PlatformRepo, len(branches))
		}
	}

	// 3) 托管 Git 同步任务(幂等:按确定性 key 复用/创建)。
	// wiki_page 元数据通过托管任务的 SyncWiki 开关承载(不调用平台 Wiki API)。
	taskKey := fmt.Sprintf("mig-%d-%d", c.ID, mr.ID)
	syncWiki := model.HasMigrationMetadataType(policy.MetadataTypes, model.MigrationMetadataWikiPage)
	task, err := s.GetTask(ctx, taskKey)
	if err != nil {
		if !errors.Is(err, ErrTaskNotFound) {
			return err
		}
		task, err = s.CreateTask(ctx, &model.CreateTaskRequest{
			ProjectID: c.ProjectID, Key: taskKey,
			Name:          fmt.Sprintf("migration:%d:%d", c.ID, mr.ID), // 确定性短名,<=100 字符
			SourceRepoKey: mr.SourceRepoKey, SourceBranch: "*",
			TargetRepoKey: tgtRepo.Key, TargetBranch: "*",
			SyncMode: "all", Cron: "*/10 * * * *",
			GitTags: true, GitForce: true, Submodules: true, GitPushPrune: true,
			SyncWiki: syncWiki, ForcePushPolicy: policy.ForcePushPolicy,
		})
		if err != nil {
			return errors.Wrap(err, "create migration sync task")
		}
	} else if syncWiki && !task.SyncWiki {
		updated, uerr := s.UpdateTask(ctx, &model.UpdateTaskRequest{Key: taskKey, SyncWiki: ptrx.Of(true)})
		if uerr != nil {
			return errors.Wrap(uerr, "enable wiki sync on migration sync task")
		}
		if updated != nil {
			task = updated
		} else {
			task.SyncWiki = true
		}
	}
	mr.SyncTaskKey = task.Key
	// 立即持久化:后续 rule/seed 失败重试时复用同一任务,不重复建任务。
	if err := s.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{
		"sync_task_key": mr.SyncTaskKey,
	}); err != nil {
		return err
	}

	// 4) 源仓 webhook + 触发规则(先接线再跑种子,避免种子期间漏事件)。
	if mr.SourceWebhookID == 0 {
		secret := srcRepo.WebhookSecret
		generated := false
		if secret == "" {
			secret = stringx.UUIDv4()
			generated = true
		}
		wh, werr := s.migPlatform.CreateWebhook(ctx, srcPlat, srcRepo.PlatformOwner, srcRepo.PlatformRepo,
			callbackURLForRepo(policy.CallbackURL, mr.SourceRepoKey), secret, prepareWebhookEvents)
		if werr != nil {
			return errors.Wrap(werr, "create source webhook")
		}
		if generated {
			if serr := s.repos.SetWebhookSecret(mr.SourceRepoKey, secret); serr != nil {
				// 新建 webhook 但密钥未能落库:删除 webhook,避免留下无法验签的孤儿。
				dctx, dcancel := s.migrationCompensationCtx(ctx)
				derr := s.migPlatform.DeleteWebhook(dctx, srcPlat, srcRepo.PlatformOwner, srcRepo.PlatformRepo, wh.ID)
				dcancel()
				if derr != nil {
					return errors.Wrap(serr, "persist source webhook secret (orphan webhook delete failed: "+derr.Error()+")")
				}
				return errors.Wrap(serr, "persist source webhook secret")
			}
		}
		// 水位起点与 webhook_id 同一次写入持久化:已有 source_webhook_id 表示
		// 首次接线已完成,重试 prepare 不再重算水位(包括合法的 0 水位),避免跳过
		// 失败尝试期间到达的事件。
		maxEventID, merr := s.maxMigrationEventID(ctx, mr.SourceRepoKey)
		if merr != nil {
			dctx, dcancel := s.migrationCompensationCtx(ctx)
			derr := s.migPlatform.DeleteWebhook(dctx, srcPlat, srcRepo.PlatformOwner, srcRepo.PlatformRepo, wh.ID)
			dcancel()
			if derr != nil {
				return errors.Wrap(merr, "read source webhook watermark (orphan webhook delete failed: "+derr.Error()+")")
			}
			return merr
		}
		mr.SourceWebhookID = wh.ID
		mr.EventWatermark = maxEventID
		// 立即持久化:rule/seed 失败重试时不再建第二个 webhook(避免泄漏/签名失配)。
		if err := s.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{
			"source_webhook_id": wh.ID,
			"event_watermark":   maxEventID,
		}); err != nil {
			dctx, dcancel := s.migrationCompensationCtx(ctx)
			derr := s.migPlatform.DeleteWebhook(dctx, srcPlat, srcRepo.PlatformOwner, srcRepo.PlatformRepo, wh.ID)
			dcancel()
			if derr != nil {
				return errors.Wrap(err, "persist source webhook id (orphan webhook delete failed: "+derr.Error()+")")
			}
			return err
		}
	}
	ruleName := "migration:" + c.Key
	rules, rerr := s.ListRules(ctx, mr.SourceRepoKey)
	if rerr != nil {
		return errors.Wrap(rerr, "list existing webhook rules")
	}
	hasRule := false
	for _, r := range rules {
		if r.Name == ruleName {
			hasRule = true
			break
		}
	}
	if !hasRule {
		if _, cerr := s.CreateRule(ctx, &model.CreateRuleRequest{
			ProjectID: c.ProjectID, Name: ruleName, RepoKey: mr.SourceRepoKey,
			EventType: "push,branch.*,tag.*", Action: "sync",
			TaskKeys: []string{taskKey}, MinInterval: ptrx.Of(0), Enabled: ptrx.Of(true),
		}); cerr != nil {
			return errors.Wrap(cerr, "create migration webhook rule")
		}
	}

	// 5) Git 种子全量同步(在 phase 切换前完成;失败保持 prepare 可重试)。
	// 事件水位已在首次创建 webhook 时与 source_webhook_id 一起原子初始化;
	// 种子/迁移期间到达的新事件由补偿扫描按水位安全回放。
	seedRun, err := s.startMigrationRun(ctx, c.ID, mr.ID, model.MigrationRunKindSeedGit, "prepare", "task="+taskKey)
	if err != nil {
		return err
	}
	if err := s.migGit.RunAndWait(ctx, taskKey); err != nil {
		s.finishMigrationRun(ctx, seedRun, model.MigrationRunStatusFailed, "", err)
		return errors.Wrap(err, "seed git sync")
	}
	s.finishMigrationRun(ctx, seedRun, model.MigrationRunStatusSuccess, "seeded", nil)

	// 5.5) 对齐目标仓默认分支为源仓默认分支(种子后、dual_write 前)。
	srcBranch := srcRemote.DefaultBranch
	if srcBranch == "" {
		srcBranch = srcRepo.DefaultBranch
	}
	if srcBranch != "" {
		if uerr := s.migPlatform.UpdateDefaultBranch(ctx, tgtPlat, tgtRepo.PlatformOwner, tgtRepo.PlatformRepo, srcBranch); uerr != nil {
			return errors.Wrap(uerr, "align target default branch")
		}
	}

	// 5.6) 元数据种子:仅当策略请求元数据类型时执行;失败保持 prepare 可重试
	// (种子幂等,重试不重复创建目标对象)。
	if len(policy.MetadataTypes) > 0 {
		metaRun, rerr := s.startMigrationRun(ctx, c.ID, mr.ID, model.MigrationRunKindSeedMeta, "prepare", "")
		if rerr != nil {
			return rerr
		}
		e, serr := s.runSeedRepoMetadata(ctx, c, policy, mr, srcPlat, tgtPlat, srcRepo, tgtRepo)
		if serr != nil {
			s.finishMigrationRun(ctx, metaRun, model.MigrationRunStatusFailed, "", serr)
			return errors.Wrap(serr, "seed metadata")
		}
		summary := "seeded"
		if e != nil && len(e.degraded) > 0 {
			if raw, jerr := json.Marshal(e.degraded); jerr == nil {
				summary = string(raw)
			} else {
				summary = strings.Join(e.degraded, "; ")
			}
		}
		s.finishMigrationRun(ctx, metaRun, model.MigrationRunStatusSuccess, summary, nil)
	}

	// 6) 持久化仓库对状态并进入 dual_write。
	if err := s.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{
		"state": model.MigrationPhaseDualWrite, "sync_task_key": mr.SyncTaskKey,
		"source_webhook_id": mr.SourceWebhookID, "seed_strategy_used": policy.SeedStrategy,
		"last_error": "",
	}); err != nil {
		return err
	}
	mr.State = model.MigrationPhaseDualWrite
	return nil
}
