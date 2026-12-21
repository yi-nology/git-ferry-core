package service

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/git-ferry-core/migration"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

// VerifyMigration 执行 Git refs Parity;全部通过则活动进入 verifying,否则回到/保持 dual_write。
func (s *Service) VerifyMigration(ctx context.Context, campaignID uint) (*migration.ParityReport, error) {
	release, err := s.lockMigrationCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	defer release()

	c, err := s.GetMigrationCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	if c.Phase != model.MigrationPhaseDualWrite && c.Phase != model.MigrationPhaseVerifying {
		return nil, migrationInvalid("verify requires phase=dual_write or verifying (got %s)", c.Phase)
	}
	policy, err := model.ParseMigrationPolicy(c.Policy)
	if err != nil {
		return nil, err
	}
	repos, err := s.migrationRepos.ListByCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	if len(repos) == 0 {
		return nil, migrationInvalid("campaign has no repos; add one first")
	}
	run, err := s.startMigrationRun(ctx, c.ID, 0, model.MigrationRunKindVerify, "api", "")
	if err != nil {
		return nil, err
	}

	perRepo := make([]*migration.ParityReport, 0, len(repos))
	for _, mr := range repos {
		rep, verr := s.verifyRepoParity(ctx, c, policy, mr)
		if verr != nil {
			rep = migration.BuildParityReport([]migration.Check{{
				Category: "refs", Key: mr.SourceRepoKey, Status: migration.CheckFail, Detail: verr.Error(),
			}})
		}
		perRepo = append(perRepo, rep)
		if raw, merr := json.Marshal(rep); merr == nil {
			now := time.Now()
			_ = s.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{
				"parity": string(raw), "parity_checked_at": &now,
			})
		}
		nextState := model.MigrationPhaseVerifying
		if !rep.Passed {
			nextState = model.MigrationPhaseDualWrite
		}
		if mr.State != nextState {
			_ = s.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{"state": nextState})
		}
	}
	combined := migration.MergeParityReports(perRepo...)
	if raw, merr := json.Marshal(combined); merr == nil {
		if combined.Passed {
			if err := s.setCampaignPhase(ctx, c, model.MigrationPhaseVerifying); err != nil {
				s.finishMigrationRun(ctx, run, model.MigrationRunStatusFailed, string(raw), err)
				return nil, err
			}
		} else if c.Phase == model.MigrationPhaseVerifying {
			if err := s.setCampaignPhase(ctx, c, model.MigrationPhaseDualWrite); err != nil {
				s.finishMigrationRun(ctx, run, model.MigrationRunStatusFailed, string(raw), err)
				return nil, err
			}
		}
		summary := string(raw)
		if combined.Passed {
			s.finishMigrationRun(ctx, run, model.MigrationRunStatusSuccess, summary, nil)
		} else {
			s.finishMigrationRun(ctx, run, model.MigrationRunStatusFailed, summary, errors.New("parity gate failed"))
		}
	}
	topic := model.OutboxTopicMigrationParityPassed
	if !combined.Passed {
		topic = model.OutboxTopicMigrationParityFailed
	}
	s.publishMigrationOutbox(ctx, topic, c.Key, combined)
	return combined, nil
}

func (s *Service) verifyRepoRefs(ctx context.Context, c *model.MigrationCampaign, mr *model.MigrationRepo) (*migration.ParityReport, error) {
	if mr.TargetRepoKey == "" {
		return nil, migrationInvalid("target repo is not bound")
	}
	srcRepo, err := s.GetRepo(ctx, mr.SourceRepoKey)
	if err != nil {
		return nil, errors.Wrap(err, "load source repo")
	}
	tgtRepo, err := s.GetRepo(ctx, mr.TargetRepoKey)
	if err != nil {
		return nil, errors.Wrap(err, "load target repo")
	}
	srcPlat, err := s.GetPlatformByID(ctx, c.SourcePlatformID)
	if err != nil {
		return nil, errors.Wrap(err, "load source platform")
	}
	tgtPlat, err := s.GetPlatformByID(ctx, c.TargetPlatformID)
	if err != nil {
		return nil, errors.Wrap(err, "load target platform")
	}
	srcRefs, err := s.migPlatform.CollectRefs(ctx, srcPlat, srcRepo.PlatformOwner, srcRepo.PlatformRepo)
	if err != nil {
		return nil, errors.Wrap(err, "collect source refs")
	}
	tgtRefs, err := s.migPlatform.CollectRefs(ctx, tgtPlat, tgtRepo.PlatformOwner, tgtRepo.PlatformRepo)
	if err != nil {
		return nil, errors.Wrap(err, "collect target refs")
	}
	checks := migration.CompareRefs(srcRefs, tgtRefs)
	for i := range checks {
		checks[i].Key = mr.SourceRepoKey + ":" + checks[i].Key
	}
	return migration.BuildParityReport(checks), nil
}

// GetMigrationParity 读取仓库对最近一次 Parity 报告。
func (s *Service) GetMigrationParity(ctx context.Context, repoID uint) (*migration.ParityReport, error) {
	mr, err := s.migrationRepos.Get(ctx, repoID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrMigrationNotFound
		}
		return nil, err
	}
	if mr.Parity == "" {
		return nil, migrationInvalid("no parity report recorded yet")
	}
	var rep migration.ParityReport
	if err := json.Unmarshal([]byte(mr.Parity), &rep); err != nil {
		return nil, errors.Wrap(err, "decode parity report")
	}
	return &rep, nil
}

// deleteMigrationRule 按规则名(迁移活动确定性命名)删除源仓的迁移触发规则,
// 不存在视为已清理;重试/重复清理不产生重复规则。
func (s *Service) deleteMigrationRule(ctx context.Context, campaignKey, sourceRepoKey string) error {
	rules, err := s.ListRules(ctx, sourceRepoKey)
	if err != nil {
		return errors.Wrap(err, "list existing webhook rules")
	}
	ruleName := "migration:" + campaignKey
	for _, r := range rules {
		if r.Name != ruleName {
			continue
		}
		if derr := s.DeleteRule(ctx, r.ID); derr != nil {
			return errors.Wrap(derr, "delete migration webhook rule")
		}
	}
	return nil
}

// CutoverMigration 冻结源仓 → 最终追平 → 最终门禁 → 启用目标 → 收尾禁用任务/删 webhook/规则。
// 冻结后的任一失败自动回滚(解冻源仓、目标保持只读、恢复双写)。
func (s *Service) CutoverMigration(ctx context.Context, campaignID uint) (*migration.CutoverReport, error) {
	release, err := s.lockMigrationCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	defer release()

	c, err := s.GetMigrationCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	if c.Phase != model.MigrationPhaseVerifying {
		return nil, migrationInvalid("cutover requires phase=verifying (got %s)", c.Phase)
	}
	policy, err := model.ParseMigrationPolicy(c.Policy)
	if err != nil {
		return nil, err
	}
	repos, err := s.migrationRepos.ListByCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	if len(repos) == 0 {
		return nil, migrationInvalid("campaign has no repos; add one first")
	}
	run, err := s.startMigrationRun(ctx, c.ID, 0, model.MigrationRunKindCutover, "api", "")
	if err != nil {
		return nil, err
	}
	srcPlat, err := s.GetPlatformByID(ctx, c.SourcePlatformID)
	if err != nil {
		err = errors.Wrap(err, "load source platform")
		s.finishMigrationRun(ctx, run, model.MigrationRunStatusFailed, "", err)
		return nil, err
	}
	report := &migration.CutoverReport{CampaignID: c.ID}
	var frozen []cutoverFrozenRepo
	var prepared []cutoverPreparedRepo

	// rollback 补偿路径一律使用脱钩 ctx:客户端断连/超时不得留下已归档源仓或半途状态。
	rollback := func(cause error) (*migration.CutoverReport, error) {
		compCtx, cancel := s.migrationCompensationCtx(ctx)
		defer cancel()
		rbErr := s.rollbackFrozen(compCtx, frozen)
		s.finishMigrationRun(compCtx, run, model.MigrationRunStatusFailed, "", cause)
		if rbErr != nil {
			phaseErr := s.setCampaignPhase(compCtx, c, model.MigrationPhaseFailed)
			msg := "cutover failed (" + cause.Error() + ") and rollback failed"
			if phaseErr != nil {
				msg += "; mark campaign failed: " + phaseErr.Error()
			}
			return report, errors.Wrap(rbErr, msg)
		}
		if c.Phase == model.MigrationPhaseCutover {
			if terr := s.setCampaignPhase(compCtx, c, model.MigrationPhaseDualWrite); terr != nil {
				return report, errors.Wrap(terr, "cutover failed ("+cause.Error()+"): restore dual_write")
			}
		}
		var stateErr error
		for _, mr := range repos {
			if mr.State == model.MigrationPhaseCompleted {
				continue
			}
			if uerr := s.migrationRepos.UpdateFields(compCtx, mr.ID, map[string]any{
				"state": model.MigrationPhaseDualWrite, "target_writable": false,
			}); uerr != nil {
				if stateErr == nil {
					stateErr = errors.Wrapf(uerr, "restore repo %d state after rollback", mr.ID)
				}
				continue
			}
			mr.State = model.MigrationPhaseDualWrite
			mr.TargetWritable = false
		}
		if stateErr != nil {
			if phaseErr := s.setCampaignPhase(compCtx, c, model.MigrationPhaseFailed); phaseErr != nil {
				stateErr = errors.Wrap(stateErr, "mark campaign failed: "+phaseErr.Error())
			}
			return report, stateErr
		}
		return report, nil
	}

	// 先进入 cutover 阶段(允许 cutover -> dual_write/verifying 回滚转换)。
	if err := s.setCampaignPhase(ctx, c, model.MigrationPhaseCutover); err != nil {
		s.finishMigrationRun(ctx, run, model.MigrationRunStatusFailed, "", err)
		return nil, err
	}

	for _, mr := range repos {
		rr := migration.CutoverRepoReport{RepoID: mr.ID, SourceRepoKey: mr.SourceRepoKey, TargetRepoKey: mr.TargetRepoKey}
		if mr.State != model.MigrationPhaseVerifying {
			rr.Error = fmt.Sprintf("repo state is %s, require verifying", mr.State)
			report.Repos = append(report.Repos, rr)
			return rollback(errors.New(rr.Error))
		}
		srcRepo, rerr := s.GetRepo(ctx, mr.SourceRepoKey)
		if rerr != nil {
			rr.Error = rerr.Error()
			report.Repos = append(report.Repos, rr)
			return rollback(rerr)
		}
		// 1) 冻结源仓
		if aerr := s.migPlatform.ArchiveRepo(ctx, srcPlat, srcRepo.PlatformOwner, srcRepo.PlatformRepo); aerr != nil {
			// 归档失败:当前源仓未被改动;但此前仓库可能已冻结,必须先解冻回滚。
			rr.Error = "archive source: " + aerr.Error()
			report.Repos = append(report.Repos, rr)
			compCtx, cancel := s.migrationCompensationCtx(ctx)
			if len(frozen) > 0 {
				if rbErr := s.rollbackFrozen(compCtx, frozen); rbErr != nil {
					s.finishMigrationRun(compCtx, run, model.MigrationRunStatusFailed, "", aerr)
					phaseErr := s.setCampaignPhase(compCtx, c, model.MigrationPhaseFailed)
					msg := "archive source failed (" + aerr.Error() + ") and rollback failed"
					if phaseErr != nil {
						msg += "; mark campaign failed: " + phaseErr.Error()
					}
					cancel()
					return report, errors.Wrap(rbErr, msg)
				}
			}
			s.finishMigrationRun(compCtx, run, model.MigrationRunStatusFailed, "", aerr)
			if perr := s.setCampaignPhase(compCtx, c, model.MigrationPhaseVerifying); perr != nil {
				cancel()
				return report, errors.Wrap(perr, "archive source failed ("+aerr.Error()+"): restore verifying")
			}
			cancel()
			return report, nil
		}
		now := time.Now()
		if uerr := s.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{"source_frozen_at": &now}); uerr != nil {
			// 源仓已归档但冻结标记未落库:必须解冻回滚并 fail-closed。
			rr.Error = "persist source_frozen_at: " + uerr.Error()
			report.Repos = append(report.Repos, rr)
			frozen = append(frozen, cutoverFrozenRepo{mr: mr, src: srcRepo, plat: srcPlat})
			compCtx, cancel := s.migrationCompensationCtx(ctx)
			rbErr := s.rollbackFrozen(compCtx, frozen)
			s.finishMigrationRun(compCtx, run, model.MigrationRunStatusFailed, "", uerr)
			if rbErr != nil {
				phaseErr := s.setCampaignPhase(compCtx, c, model.MigrationPhaseFailed)
				msg := "persist source_frozen_at failed (" + uerr.Error() + ") and rollback failed"
				if phaseErr != nil {
					msg += "; mark campaign failed: " + phaseErr.Error()
				}
				cancel()
				return report, errors.Wrap(rbErr, msg)
			}
			phaseErr := s.setCampaignPhase(compCtx, c, model.MigrationPhaseFailed)
			cancel()
			if phaseErr != nil {
				return report, errors.Wrapf(uerr, "persist source_frozen_at; mark campaign failed: %v", phaseErr)
			}
			return report, errors.Wrap(uerr, "persist source_frozen_at after source archive")
		}
		mr.SourceFrozenAt = &now
		rr.Frozen = true
		frozen = append(frozen, cutoverFrozenRepo{mr: mr, src: srcRepo, plat: srcPlat})

		// 2) 排空 + 最终追平
		if serr := s.migGit.RunAndWait(ctx, mr.SyncTaskKey); serr != nil {
			rr.Error = "final sync: " + serr.Error()
			report.Repos = append(report.Repos, rr)
			return rollback(serr)
		}

		// 2.5) 冻结后全量元数据收敛 + 删除传播:排空在途事件/回扫窗口,
		// 确保最终门禁看到的是冻结时刻的源快照(源侧已稳定,不会再有新写入)。
		if len(policy.MetadataTypes) > 0 {
			if cerr := s.convergeMigrationMetadataForCutover(ctx, c, policy, mr); cerr != nil {
				rr.Error = "final metadata convergence: " + cerr.Error()
				report.Repos = append(report.Repos, rr)
				s.publishMigrationOutbox(ctx, model.OutboxTopicMigrationParityFailed, c.Key, map[string]any{
					"repo_id": mr.ID, "source_repo_key": mr.SourceRepoKey, "error": cerr.Error(),
				})
				return rollback(cerr)
			}
		}

		// 3) 最终门禁(冻结后重跑,不复用 verifying 的旧报告;含元数据 parity 与豁免)
		parity, verr := s.verifyRepoParity(ctx, c, policy, mr)
		if verr != nil {
			rr.Error = "final parity: " + verr.Error()
			report.Repos = append(report.Repos, rr)
			s.publishMigrationOutbox(ctx, model.OutboxTopicMigrationParityFailed, c.Key, map[string]any{
				"repo_id": mr.ID, "source_repo_key": mr.SourceRepoKey, "error": verr.Error(),
			})
			return rollback(verr)
		}
		rr.Parity = parity
		if raw, merr := json.Marshal(parity); merr == nil {
			checked := time.Now()
			_ = s.migrationRepos.UpdateFields(ctx, mr.ID, map[string]any{
				"parity": string(raw), "parity_checked_at": &checked,
			})
		}
		if !parity.Passed {
			rr.Error = "final parity gate failed"
			report.Repos = append(report.Repos, rr)
			s.publishMigrationOutbox(ctx, model.OutboxTopicMigrationParityFailed, c.Key, parity)
			return rollback(errors.New("final parity gate failed"))
		}

		// 全部仓库通过最终门禁后才进入启用阶段(避免多仓活动部分启用后
		// 其余仓库失败导致源/目标同时可写的 split-brain)。
		report.Repos = append(report.Repos, rr)
		prepared = append(prepared, cutoverPreparedRepo{mr: mr, parity: parity, reportIdx: len(report.Repos) - 1})
	}

	// 4) 启用目标(活动级两阶段:先恢复所有目标成员角色,再统一持久化 target_writable)。
	// 任一失败必须先把已提升成员确定性降回 read 并撤销 target_writable,再解冻源仓;
	// 补偿自身失败时标 failed 且保持源仓冻结(绝不放回双写 split-brain)。
	enableFailure := func(cause error) (*migration.CutoverReport, error) {
		compCtx, cancel := s.migrationCompensationCtx(ctx)
		defer cancel()
		var compErr error
		for i := range prepared {
			st := &prepared[i]
			if rerr := s.resetTargetMembersReadOnly(compCtx, c, policy, st.mr); rerr != nil && compErr == nil {
				compErr = errors.Wrapf(rerr, "compensate target member roles for repo %d", st.mr.ID)
			}
			if st.mr.TargetWritable {
				if uerr := s.migrationRepos.UpdateFields(compCtx, st.mr.ID, map[string]any{"target_writable": false}); uerr != nil {
					if compErr == nil {
						compErr = errors.Wrapf(uerr, "reset target_writable for repo %d", st.mr.ID)
					}
				} else {
					st.mr.TargetWritable = false
					if st.reportIdx >= 0 && st.reportIdx < len(report.Repos) {
						report.Repos[st.reportIdx].TargetWritable = false
					}
				}
			}
		}
		if compErr != nil {
			phaseErr := s.setCampaignPhase(compCtx, c, model.MigrationPhaseFailed)
			s.finishMigrationRun(compCtx, run, model.MigrationRunStatusFailed, "", cause)
			msg := "cutover enable failed (" + cause.Error() + ") and compensation failed"
			if phaseErr != nil {
				msg += "; mark campaign failed: " + phaseErr.Error()
			}
			return report, errors.Wrap(compErr, msg)
		}
		return rollback(cause)
	}
	if model.HasMigrationMetadataType(policy.MetadataTypes, model.MigrationMetadataMember) {
		for i := range prepared {
			st := &prepared[i]
			if rerr := s.restoreTargetMemberRoles(ctx, c, policy, st.mr); rerr != nil {
				report.Repos[st.reportIdx].Error = "restore target member roles: " + rerr.Error()
				s.publishMigrationOutbox(ctx, model.OutboxTopicMigrationParityFailed, c.Key, map[string]any{
					"repo_id": st.mr.ID, "source_repo_key": st.mr.SourceRepoKey, "error": rerr.Error(),
				})
				return enableFailure(errors.Wrap(rerr, "restore target member roles"))
			}
		}
	}
	for i := range prepared {
		st := &prepared[i]
		if uerr := s.migrationRepos.UpdateFields(ctx, st.mr.ID, map[string]any{"target_writable": true}); uerr != nil {
			report.Repos[st.reportIdx].Error = "persist target_writable: " + uerr.Error()
			s.publishMigrationOutbox(ctx, model.OutboxTopicMigrationParityFailed, c.Key, map[string]any{
				"repo_id": st.mr.ID, "source_repo_key": st.mr.SourceRepoKey, "error": uerr.Error(),
			})
			return enableFailure(errors.Wrap(uerr, "persist target_writable"))
		}
		st.mr.TargetWritable = true
		report.Repos[st.reportIdx].TargetWritable = true
	}
	// 仅在所有仓库成员角色恢复 + target_writable 持久化均成功后发布 parity_passed。
	for i := range prepared {
		s.publishMigrationOutbox(ctx, model.OutboxTopicMigrationParityPassed, c.Key, prepared[i].parity)
	}

	// 5) 收尾:删源仓迁移 webhook/规则、禁用托管任务、仓库对/活动 completed。
	// 用脱钩 ctx,避免客户端在收尾瞬间断连导致状态停留在 cutover。
	cleanupCtx, cleanupCancel := s.migrationCompensationCtx(ctx)
	defer cleanupCancel()
	cleanupFailures := []string{}
	for _, mr := range repos {
		if mr.SourceWebhookID != 0 {
			srcRepo, rerr := s.GetRepo(cleanupCtx, mr.SourceRepoKey)
			if rerr != nil {
				cleanupFailures = append(cleanupFailures, "load source repo: "+rerr.Error())
			} else if derr := s.migPlatform.DeleteWebhook(cleanupCtx, srcPlat, srcRepo.PlatformOwner, srcRepo.PlatformRepo, mr.SourceWebhookID); derr != nil {
				cleanupFailures = append(cleanupFailures, "delete webhook: "+derr.Error())
			}
		}
		if derr := s.deleteMigrationRule(cleanupCtx, c.Key, mr.SourceRepoKey); derr != nil {
			cleanupFailures = append(cleanupFailures, "delete webhook rule: "+derr.Error())
		}
		if mr.SyncTaskKey != "" {
			if derr := s.migGit.Disable(cleanupCtx, mr.SyncTaskKey); derr != nil {
				cleanupFailures = append(cleanupFailures, "disable task: "+derr.Error())
			}
		}
		if uerr := s.migrationRepos.UpdateFields(cleanupCtx, mr.ID, map[string]any{"state": model.MigrationPhaseCompleted}); uerr != nil {
			cleanupFailures = append(cleanupFailures, "update repo state completed: "+uerr.Error())
		} else {
			mr.State = model.MigrationPhaseCompleted
		}
	}
	report.Completed = true
	summary := ""
	if raw, merr := json.Marshal(report); merr == nil {
		summary = string(raw)
	}
	if len(cleanupFailures) > 0 {
		summary += "\ncleanup_warnings=" + fmt.Sprintf("%v", cleanupFailures)
	}
	s.finishMigrationRun(cleanupCtx, run, model.MigrationRunStatusSuccess, summary, nil)
	if err := s.setCampaignPhase(cleanupCtx, c, model.MigrationPhaseCompleted); err != nil {
		return report, err
	}
	return report, nil
}

// cutoverPreparedRepo 已通过最终门禁、等待活动级统一启用的仓库对。
type cutoverPreparedRepo struct {
	mr        *model.MigrationRepo
	parity    *migration.ParityReport
	reportIdx int
}

// convergeMigrationMetadataForCutover 在源仓冻结后、最终 Parity 前，以源快照
// 全量收敛元数据并执行删除传播(等价于一次内联 sweep，已在活动锁内)。
func (s *Service) convergeMigrationMetadataForCutover(ctx context.Context, c *model.MigrationCampaign, policy model.MigrationPolicy, mr *model.MigrationRepo) error {
	e, err := s.loadMetaSync(ctx, c, policy, mr)
	if err != nil {
		return err
	}
	if err := e.requireMeta(); err != nil {
		return err
	}
	if err := e.seedAll(ctx); err != nil {
		return errors.Wrap(err, "converge metadata")
	}
	if _, err := s.propagateMetadataDeletes(ctx, e, policy); err != nil {
		return errors.Wrap(err, "propagate metadata deletes")
	}
	return nil
}

// cutoverFrozenRepo 记录本次 cutover 已冻结的源仓,供失败回滚解冻。
type cutoverFrozenRepo struct {
	mr   *model.MigrationRepo
	src  *model.Repo
	plat *model.Platform
}

// rollbackFrozen 解冻本次 cutover 已冻结的源仓,清冻结标记并恢复仓库对为只读双写状态。
func (s *Service) rollbackFrozen(ctx context.Context, frozen []cutoverFrozenRepo) error {
	if len(frozen) == 0 {
		return nil
	}
	var firstErr error
	for _, f := range frozen {
		if err := s.migPlatform.UnarchiveRepo(ctx, f.plat, f.src.PlatformOwner, f.src.PlatformRepo); err != nil {
			if firstErr == nil {
				firstErr = errors.Wrapf(err, "unarchive %s/%s", f.src.PlatformOwner, f.src.PlatformRepo)
			}
			continue
		}
		if err := s.migrationRepos.UpdateFields(ctx, f.mr.ID, map[string]any{
			"source_frozen_at": nil, "target_writable": false,
			"state": model.MigrationPhaseDualWrite, "last_error": "",
		}); err != nil {
			if firstErr == nil {
				firstErr = errors.Wrapf(err, "persist rolled-back state for repo %d", f.mr.ID)
			}
			continue
		}
		f.mr.SourceFrozenAt = nil
		f.mr.TargetWritable = false
		f.mr.State = model.MigrationPhaseDualWrite
	}
	return firstErr
}

// RollbackMigration 人工中止活动:校验转换 → 解冻冻结源仓(失败即 fail-closed) → 清理
// webhook/规则/托管任务 → 活动标 rolled_back。补偿与状态持久化使用脱钩 ctx。
func (s *Service) RollbackMigration(ctx context.Context, campaignID uint, reason string) error {
	release, err := s.lockMigrationCampaign(ctx, campaignID)
	if err != nil {
		return err
	}
	defer release()

	c, err := s.GetMigrationCampaign(ctx, campaignID)
	if err != nil {
		return err
	}
	run, err := s.startMigrationRun(ctx, c.ID, 0, model.MigrationRunKindRollback, "api", "reason="+reason)
	if err != nil {
		return err
	}
	compCtx, compCancel := s.migrationCompensationCtx(ctx)
	defer compCancel()
	summary := "reason=" + reason
	failRun := func(cause error) error {
		s.finishMigrationRun(compCtx, run, model.MigrationRunStatusFailed, summary, cause)
		return cause
	}
	failPhase := func(cause error) error {
		if perr := s.setCampaignPhase(compCtx, c, model.MigrationPhaseFailed); perr != nil {
			cause = errors.Wrap(cause, "mark campaign failed: "+perr.Error())
		}
		return failRun(cause)
	}
	if !migration.CanTransition(c.Phase, model.MigrationPhaseRolledBack) {
		return failRun(migrationInvalid("cannot rollback campaign in phase %s", c.Phase))
	}
	srcPlat, err := s.GetPlatformByID(compCtx, c.SourcePlatformID)
	if err != nil {
		return failRun(errors.Wrap(err, "load source platform"))
	}
	repos, err := s.migrationRepos.ListByCampaign(compCtx, campaignID)
	if err != nil {
		return failRun(errors.Wrap(err, "list campaign repos"))
	}
	policy, err := model.ParseMigrationPolicy(c.Policy)
	if err != nil {
		return failRun(errors.Wrap(err, "parse migration policy"))
	}
	for _, mr := range repos {
		// 目标侧若曾因部分启用/半切换恢复过成员写角色,人工回滚必须先降回只读,
		// 再解冻源仓;降级失败即 fail-closed(保持源仓冻结,避免双侧可写)。
		if rerr := s.resetTargetMembersReadOnly(compCtx, c, policy, mr); rerr != nil {
			return failPhase(errors.Wrap(rerr, "reset target member roles to read during rollback"))
		}
		if mr.SourceFrozenAt != nil {
			srcRepo, rerr := s.GetRepo(compCtx, mr.SourceRepoKey)
			if rerr != nil {
				return failPhase(errors.Wrap(rerr, "load source repo during rollback"))
			}
			if uerr := s.migPlatform.UnarchiveRepo(compCtx, srcPlat, srcRepo.PlatformOwner, srcRepo.PlatformRepo); uerr != nil {
				return failPhase(errors.Wrap(uerr, "unarchive source during rollback"))
			}
		}
		if mr.SourceWebhookID != 0 {
			srcRepo, rerr := s.GetRepo(compCtx, mr.SourceRepoKey)
			if rerr != nil {
				return failPhase(errors.Wrap(rerr, "load source repo during rollback"))
			}
			if derr := s.migPlatform.DeleteWebhook(compCtx, srcPlat, srcRepo.PlatformOwner, srcRepo.PlatformRepo, mr.SourceWebhookID); derr != nil {
				return failPhase(errors.Wrap(derr, "delete source webhook during rollback"))
			}
		}
		if derr := s.deleteMigrationRule(compCtx, c.Key, mr.SourceRepoKey); derr != nil {
			return failPhase(errors.Wrap(derr, "delete migration webhook rule during rollback"))
		}
		if mr.SyncTaskKey != "" {
			if derr := s.migGit.Disable(compCtx, mr.SyncTaskKey); derr != nil {
				return failPhase(errors.Wrap(derr, "disable sync task during rollback"))
			}
		}
		if uerr := s.migrationRepos.UpdateFields(compCtx, mr.ID, map[string]any{
			"source_frozen_at": nil, "target_writable": false,
			"state": model.MigrationPhaseRolledBack, "last_error": reason,
		}); uerr != nil {
			return failPhase(errors.Wrap(uerr, "persist repo rolled_back state during rollback"))
		}
	}
	if err := s.setCampaignPhase(compCtx, c, model.MigrationPhaseRolledBack); err != nil {
		return failRun(errors.Wrap(err, "mark campaign rolled_back"))
	}
	s.finishMigrationRun(compCtx, run, model.MigrationRunStatusSuccess, summary, nil)
	return nil
}
