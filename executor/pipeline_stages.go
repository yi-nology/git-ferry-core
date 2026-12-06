package executor

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/oekit/concurrency/retry"
	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/yi-nology/git-ferry-core/model"
)

// ===== 流水线阶段实现(每阶段单一职责) =====

// cloneFetchStage 首次 clone 或增量 fetch(含 LFS)。
type cloneFetchStage struct{}

func (cloneFetchStage) Name() string     { return stageCloneFetch }
func (cloneFetchStage) IsOptional() bool { return false }

func (cloneFetchStage) Run(ctx context.Context, rc *RunContext) error {
	repoDir := rc.RepoDir
	// Clone Cache 自愈:共享仓被手动删除后,存量 workdir 的 alternates 悬空——
	// git fetch 对此不报错(探针实测,exit 0 只告警),必须在决策点主动检出:
	// 清掉 workdir,下面的 Stat 自然走全量重克隆(缓存顺带重新种入)。
	healed, herr := healBrokenAlternates(repoDir)
	if herr != nil {
		return oekiterrors.Wrap(herr, "heal broken alternates failed")
	}
	if healed {
		rc.logf("shared clone cache missing, workdir rebuilt with full clone...\n")
	}
	if _, err := os.Stat(filepath.Join(repoDir, ".git")); os.IsNotExist(err) {
		rc.logf("initial clone of source repo...\n")
		if err := rc.Exec.cloneRepo(ctx, repoDir, rc.SourceRepo, rc.Task, rc.Platforms[rc.SourceRepo.PlatformID]); err != nil {
			return oekiterrors.Wrap(err, "clone failed")
		}
	} else {
		rc.logf("fetch updates from source repo...\n")
		if err := rc.Exec.fetchRepo(ctx, repoDir, rc.Task, rc.SourceRepo, rc.Platforms[rc.SourceRepo.PlatformID]); err != nil {
			return oekiterrors.Wrap(err, "fetch failed")
		}
	}
	if rc.Task.GitLFS {
		if err := rc.Exec.syncLFS(ctx, repoDir, RemoteOrigin, true); err != nil {
			return oekiterrors.Wrap(err, "lfs fetch failed")
		}
		rc.logf("  LFS objects fetched\n")
	}
	// 磁盘配额检查:clone/fetch/LFS 之后(体积增长点),超限中止+reclaim。
	return rc.Exec.enforceWorkdirQuota(rc)
}

// ensureRemoteStage 保证目标 remote 存在。
type ensureRemoteStage struct{}

func (ensureRemoteStage) Name() string     { return stageEnsureRemote }
func (ensureRemoteStage) IsOptional() bool { return false }

func (ensureRemoteStage) Run(ctx context.Context, rc *RunContext) error {
	rc.logf("ensure target remote exists...\n")
	return rc.Exec.ensureRemote(ctx, rc.RepoDir, rc.TargetRepo)
}

// pushStage 推送到目标(带重试退避)。
type pushStage struct{}

func (pushStage) Name() string     { return stagePush }
func (pushStage) IsOptional() bool { return false }

func (pushStage) Run(ctx context.Context, rc *RunContext) error {
	cfg := rc.Exec.service.GetConfig()
	maxRetries := 3
	if cfg != nil && cfg.Sync.RetryCount > 0 {
		maxRetries = cfg.Sync.RetryCount
	}
	var retries int
	// usedApproval 提到闭包外:重试循环里最后一次尝试用掉的放行,
	// 要在循环结束后(推送成功时)兑现"一次性"。
	var usedApproval bool
	// 放行所绑定的目标状态:消费时必须原样带回(消费若不绑定,可能消费掉别的放行)。
	var approvalTargetRef string
	// 放行对应的**分支**:多分支任务里 task.TargetBranch 是 glob 或空,
	// 用它去消费会匹配不到任何记录 ⇒ 放行永远不被消费("一次性"退化成常驻后门)。
	var approvalBranch string
	err := retry.Do(ctx, retry.Config{
		Attempts: maxRetries,
		Delay:    time.Duration(model.RetryBackoffMs) * time.Millisecond,
		Linear:   true, // 第 i 次失败后等待 i×RetryBackoffMs
	}, func(attempt int) error {
		if attempt > 1 {
			retries = attempt - 1
			rc.logf("retry attempt %d/%d...\n", attempt, maxRetries)
		}
		var pushErr error
		usedApproval, approvalTargetRef, approvalBranch, pushErr = rc.Exec.push(ctx, rc.RepoDir, rc.Task, rc.TargetRepo, rc.Platforms[rc.TargetRepo.PlatformID])
		if pushErr != nil && attempt < maxRetries {
			rc.logf("push failed, retrying fetch...\n")
			if ferr := rc.Exec.fetchRepo(ctx, rc.RepoDir, rc.Task, rc.SourceRepo, rc.Platforms[rc.SourceRepo.PlatformID]); ferr != nil {
				rc.logf("retry fetch failed: %v\n", ferr)
			}
		}
		return pushErr
	})
	rc.Run.RetryTotal = retries
	if err == nil {
		// 放行是**一次性**的:本次强推成功 ⇒ 把这条放行用掉,
		// 下次同一任务同一分支再出现分歧必须重新审批
		// (契约:"Admin 一次性放行后允许本次 force")。
		if usedApproval && rc.Exec.Approver != nil {
			branch := approvalBranch
			if branch == "" {
				branch = rc.Task.TargetBranch
			}
			rc.Exec.Approver.ConsumeForcePushApproval(rc.Task.Key, branch, approvalTargetRef)
		}
		// git_tags=true:tag 单独推(不覆盖已存在的 tag)。
		// 失败只记警告 —— 分支已经推成功,不该因为一个同名 tag 冲突把整次同步判失败。
		if rc.Task.GitTags {
			if tagErr := rc.Exec.pushTags(ctx, rc.RepoDir, rc.Task, rc.TargetRepo, rc.Platforms[rc.TargetRepo.PlatformID]); tagErr != nil {
				rc.logf("  push tags failed (分支已同步成功): %v\n", tagErr)
			} else {
				rc.logf("  tags pushed\n")
			}
		}
		return nil
	}
	if ctx.Err() != nil && oekiterrors.Is(err, ctx.Err()) {
		// ctx 掐断在途 push:对端可能已收到 ⇒ ambiguous → unknown + 对账(#56)。
		return &ambiguousError{oekiterrors.Wrap(err, "retry aborted")}
	}
	wrapped := oekiterrors.Wrap(err, fmt.Sprintf("push failed after %d attempts", maxRetries))
	if isAmbiguousPushError(err) {
		// 连接层中断(请求可能已发出) ⇒ 同上,不按真 failed 重试。
		return &ambiguousError{wrapped}
	}
	// rejected/auth/non-fast-forward 等明确失败:原样返回(failed);
	// 多分支部分推进已在 push() 内标记 partialPushError,errors.As 穿透本层 wrap。
	return wrapped
}

// wikiStage 同步 wiki(可选,失败不阻断)。
type wikiStage struct{}

func (wikiStage) Name() string     { return stageWiki }
func (wikiStage) IsOptional() bool { return true }

func (wikiStage) Run(ctx context.Context, rc *RunContext) error {
	if !rc.Task.SyncWiki {
		rc.logf("wiki: skipped (not enabled)\n")
		return nil
	}
	rc.logf("sync wiki...\n")
	return rc.Exec.syncWiki(ctx, rc.WorkDir, rc.Task, rc.SourceRepo, rc.TargetRepo,
		rc.Platforms[rc.SourceRepo.PlatformID], rc.Platforms[rc.TargetRepo.PlatformID], rc.Details)
}

// bundleStage 冷备 bundle + 多目的地扇出(可选)。
type bundleStage struct{}

func (bundleStage) Name() string     { return stageBundle }
func (bundleStage) IsOptional() bool { return true }

func (bundleStage) Run(ctx context.Context, rc *RunContext) error {
	if !rc.Task.GitBundle {
		rc.logf("bundle: skipped (not enabled)\n")
		return nil
	}
	cfg := rc.Exec.service.GetConfig()
	if cfg == nil || cfg.Sync.BackupDir == "" {
		rc.logf("bundle: skipped (sync.backup_dir not set)\n")
		return nil
	}
	rc.logf("create cold backup bundle...\n")
	path, err := rc.Exec.writeBundle(ctx, rc.WorkDir, cfg.Sync.BackupDir, rc.Task, rc.Details)
	if err != nil {
		// 备份目标未达成:同步结果不受影响(可选阶段),但 BackupStatus 必须红。
		rc.markBackup(false)
		return err
	}
	rc.BundlesPath = path
	var errs []error
	// 轮转:每任务只保留最近 N 份(backup_keep)。
	//
	// 原实现 rotateBundles **从来没有生产调用点**(全仓只有定义与测试)⇒
	// 配置里那个"每任务保留最近 N 份"看起来是生效的,实际冷备目录只增不减,
	// 备份频率 × 任务数 × 天数的产物把磁盘吃满。
	// 轮转失败只影响保留策略,不毁掉已生成的 bundle ⇒ 记 failed 但继续扇出。
	if keep := cfg.Sync.BackupKeep; keep > 0 {
		// 保留期锁定(#59):窗口内文件不轮转(protected 计数供审计)。
		var protectedBefore *time.Time
		if cfg.Sync.BackupProtectedDays > 0 {
			t := time.Now().AddDate(0, 0, -cfg.Sync.BackupProtectedDays)
			protectedBefore = &t
		}
		// TD-6:轮转与清理共用 RetentionPolicy —— Keep 与 Retention 同时
		// 配置时取更严者(配置文档口径),不再由轮转单方面按数量删。
		policy := RetentionPolicy{
			Keep:           keep,
			Retention:      time.Duration(cfg.Sync.BackupRetentionDays) * 24 * time.Hour,
			ProtectedSince: protectedBefore,
			LegalHold:      cfg.Sync.LegalHold,
		}
		removed, nprotected, rerr := rotateBundles(cfg.Sync.BackupDir, rc.Task.Key, policy)
		if removed > 0 {
			rc.logf("bundle: rotated out %d old bundle(s) (keep=%d)\n", removed, keep)
		}
		if nprotected > 0 {
			rc.logf("bundle: %d bundle(s) within protected window, rotation skipped (backup_protected_days=%d)\n",
				nprotected, cfg.Sync.BackupProtectedDays)
			fmt.Fprintf(rc.Details, "  bundle: %d 份在保留期锁定窗口内,轮转跳过(留痕)\n", nprotected)
		}
		if rerr != nil {
			// 轮转失败要留痕:否则"冷备只保留 N 份"看着是生效的,实际目录照样涨。
			rc.logf("bundle: rotate failed: %v\n", rerr)
			fmt.Fprintf(rc.Details, "  bundle rotate failed: %v\n", rerr)
			errs = append(errs, rerr)
		}
	} else {
		rc.logf("bundle: rotation skipped (sync.backup_keep not configured => keep all)\n")
	}
	if ferr := rc.Exec.fanoutBundle(ctx, path, cfg, rc.Details); ferr != nil {
		errs = append(errs, ferr)
	}
	// 冷备成功 ⇒ 记录恢复点(文件名+源 HEAD,可恢复性索引)。
	// 只在 bundle 本身成功的前提下记——文件没落盘的恢复点是假锚。
	if len(errs) == 0 {
		rc.Exec.recordRecoveryPoint(rc, path, cfg.Sync.BackupFormat)
	}
	rc.markBackup(len(errs) == 0)
	return stderrors.Join(errs...)
}

// backupRemoteStage 同步成功后向配置的备份远端 push 镜像副本（GitHub/GitLab 等）。
// 失败不阻断主同步结果（可选阶段），但写入 Run.BackupStatus —— 灾备目标未达成必须可见。
type backupRemoteStage struct{}

func (backupRemoteStage) Name() string     { return stageBackupRemote }
func (backupRemoteStage) IsOptional() bool { return true }

func (backupRemoteStage) Run(ctx context.Context, rc *RunContext) error {
	cfg := rc.Exec.service.GetConfig()
	if cfg == nil || len(cfg.Sync.BackupRemotes) == 0 {
		return nil
	}
	rc.logf("push backup remotes...\n")
	err := rc.Exec.pushBackupRemotes(ctx, rc.RepoDir, rc.Task, rc.SourceRepo, cfg.Sync.BackupRemotes, rc.Details)
	rc.markBackup(err == nil)
	return err
}

// defaultPipeline 标准同步流水线:clone/fetch → remote → push → wiki → bundle → backup remotes。
// 顺序固定、阶段可单测;新增能力只需追加 Stage,不动 Execute。
func defaultPipeline() *Pipeline {
	return NewPipeline(
		cloneFetchStage{},
		ensureRemoteStage{},
		pushStage{},
		backupRemoteStage{},
		wikiStage{},
		bundleStage{},
	)
}
