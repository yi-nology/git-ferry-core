package executor

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/tarx"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/pkg/strutil"
)

// writeBundle 冷备:把同步后的分支打成 git bundle(单文件、可校验、可异地存储)。
// 借鉴 restic/borg 的「可搬运归档」思路,但按 git 原生 bundle 保留全部引用,
// 不引入新的存储格式,恢复时 `git clone bundle` 即可。
//
// 命名: <taskKey>-<branch>-<yyyyMMdd-HHmmss>.bundle
// BackupFormat=tar 时改为打包 workdir 为 .tar(便于人工取件;写出走 oekit/tarx)。
func (e *Executor) writeBundle(ctx context.Context, workDir, backupDir string, task *model.SyncTask, details *strings.Builder) (string, error) {
	if backupDir == "" {
		return "", oekiterrors.New("backup dir not configured")
	}
	if err := os.MkdirAll(backupDir, 0o750); err != nil {
		return "", oekiterrors.Wrap(err, "create backup dir")
	}
	name := fmt.Sprintf("%s-%s-%s.bundle",
		strutil.SanitizeFileToken(task.Key),
		strutil.SanitizeFileToken(task.TargetBranch),
		time.Now().Format("20060102-150405"))
	outPath := filepath.Join(backupDir, name)

	repoDir := filepath.Join(workDir, RepoDir)
	format := ""
	if cfg := e.service.GetConfig(); cfg != nil {
		format = cfg.Sync.BackupFormat
	}
	if strings.EqualFold(format, "tar") {
		tarName := strings.TrimSuffix(name, ".bundle") + ".tar"
		tarPath := filepath.Join(backupDir, tarName)
		if err := tarDir(repoDir, tarPath); err != nil {
			return "", oekiterrors.Wrap(err, "tar archive")
		}
		fmt.Fprintf(details, "  archive: %s\n", tarPath)
		return tarPath, nil
	}

	// 打当前同步分支 + HEAD(缺 HEAD 则 clone 后无法 checkout) + 标签
	//
	// **多分支(glob)不能把 glob 直接塞进 refspec**:"refs/heads/release/*"
	// 不是合法 rev ⇒ git bundle create 必然失败(退出码 128)⇒
	// 多分支任务**永远产不出冷备**,而 bundle 阶段是 optional(失败只进 details)
	// ⇒ 同步仍报成功、冷备静默停止,RPO 指标却以为冷备在正常跑。
	// 这里按 glob 展开成实际分支列表(逐个作为 rev)。
	refs := []string{"refs/heads/" + task.SourceBranch}
	if strings.ContainsAny(task.SourceBranch, "*?[") {
		expanded, err := e.expandBundleRefs(ctx, repoDir, task)
		if err != nil {
			return "", err
		}
		refs = expanded
	}
	args := []string{"bundle", "create", outPath}
	args = append(args, refs...)
	args = append(args, "HEAD")
	if task.GitTags {
		args = append(args, "--tags")
	}
	if _, err := e.gitOutput(ctx, repoDir, args...); err != nil {
		return "", oekiterrors.Wrap(err, "git bundle create")
	}
	fmt.Fprintf(details, "  bundle: %s\n", outPath)
	return outPath, nil
}

// tarDir 将目录打包为 tar(相对路径,便于解压还原)。
// 写出走 oekit/tarx:同口径预扫/流式写出,条目名相对 root。
func tarDir(srcDir, dest string) error {
	f, err := os.Create(dest) //nolint:gosec // dest 由 backupDir+任务 key 构造
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if _, err := tarx.Write(f, srcDir); err != nil {
		return err
	}
	return nil
}

// expandBundleRefs 把 glob 分支模式展开成实际的 refs/heads/<b> 列表。
func (e *Executor) expandBundleRefs(ctx context.Context, repoDir string, task *model.SyncTask) ([]string, error) {
	branches, err := e.listLocalBranches(ctx, repoDir)
	if err != nil {
		return nil, oekiterrors.Wrap(err, "list local branches for bundle")
	}
	var refs []string
	for _, b := range branches {
		if !matchBranchGlob(task.SourceBranch, b) {
			continue
		}
		refs = append(refs, "refs/heads/"+b)
	}
	if len(refs) == 0 {
		return nil, oekiterrors.New(fmt.Sprintf("no local branches match %q", task.SourceBranch))
	}
	return refs, nil
}

// rotateBundles 每任务保留最近 keep 份(TD-6:判据统一走 RetentionPolicy)。
// 候选按 **ModTime 降序**排名(与清理路径同一时间判据;文件名时间戳只作
// 排序 tie-break),超出 keep 且超出 retention(若配置)才删。
// protectedBefore 非 nil(#59 保留期锁定):晚于该时刻的文件不可删,
// 计入 protected 返回值供调用方留痕审计 —— 轮转也不得越过保留期。
func rotateBundles(backupDir, taskKey string, policy RetentionPolicy) (removed, protected int, err error) {
	if policy.Keep <= 0 {
		return 0, 0, nil
	}
	prefix := strutil.SanitizeFileToken(taskKey) + "-"
	entries, rerr := os.ReadDir(backupDir)
	if rerr != nil {
		return 0, 0, rerr
	}
	type candidate struct {
		name    string
		modTime time.Time
	}
	var candidates []candidate
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix) || !IsBackupProduct(e.Name()) {
			continue
		}
		fi, ierr := e.Info()
		if ierr != nil {
			continue
		}
		candidates = append(candidates, candidate{name: e.Name(), modTime: fi.ModTime()})
	}
	if len(candidates) <= policy.Keep {
		return 0, 0, nil
	}
	// 最新在前;ModTime 相同时按文件名降序(文件名含时间戳)保证确定性。
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].name > candidates[j].name
		}
		return candidates[i].modTime.After(candidates[j].modTime)
	})
	now := time.Now()
	var failures []string
	for rank, c := range candidates {
		if rank < policy.Keep {
			continue // 最新 keep 份不在候选集
		}
		del, reason := policy.DeleteDecision(rank, c.modTime, now)
		if !del {
			if reason == "protected" {
				protected++
			}
			continue
		}
		if rerr := os.Remove(filepath.Join(backupDir, c.name)); rerr != nil {
			// 删除失败**不计数也不沉默**:否则"轮转在生效"是假的,
			// 冷备目录照样无限涨(而运维以为有上限)。
			failures = append(failures, c.name+": "+rerr.Error())
			continue
		}
		removed++
	}
	if len(failures) > 0 {
		return removed, protected, oekiterrors.New(fmt.Sprintf("轮转删除失败 %d 项:%s", len(failures), strings.Join(failures, "; ")))
	}
	return removed, protected, nil
}

// recordRecoveryPoint 冷备成功后记恢复点:源 HEAD(状态锚)+ 文件名 + 大小。
// Recovery 未接线 / RevParse 失败只降级为「不记录」——恢复点是观测面,
// 不得让索引失败毁掉已成功的冷备(backup_status 已由上层判定)。
func (e *Executor) recordRecoveryPoint(rc *RunContext, path, format string) {
	if e.Recovery == nil {
		return
	}
	repoDir := filepath.Join(rc.WorkDir, RepoDir)
	sha, err := e.backend.RevParse(context.Background(), repoDir, "HEAD")
	if err != nil {
		rc.logf("recovery point: rev-parse HEAD failed: %v\n", err)
		return
	}
	var size int64
	if fi, serr := os.Stat(path); serr == nil {
		size = fi.Size()
	}
	fname := filepath.Base(path)
	if format == "" {
		format = "bundle"
	}
	if rerr := e.Recovery.RecordRecoveryPoint(rc.Task.Key, fname, format, sha, size); rerr != nil {
		rc.logf("recovery point: record failed: %v\n", rerr)
		return
	}
	rc.logf("recovery point recorded: %s @ %s\n", fname, sha)
}

// fanoutBundle 冷备完成后:可选 AES-GCM 加密 + 多目的地扇出上传。
// 逐目的地独立成败;任一失败聚合返回(调用方写 Run.BackupStatus)——
// 失败不再只沉在 details 文本里。
func (e *Executor) fanoutBundle(ctx context.Context, bundlePath string, cfg *model.Config, details *strings.Builder) error {
	var errs []error
	// 1) 可选加密
	//
	// **fail-closed**:密钥已配置但加密失败 ⇒ 中止扇出。
	// 旧实现只记错误后继续,uploadPath 仍指明文 bundle —— 明文冷备
	// (可能含仓库全部内容)被直接推上 S3/WebDAV/Azure,违背本仓
	// 「配置了保护却拿不出保护 ⇒ 中止」的一贯口径(签名同款)。
	uploadPath := bundlePath
	if cfg.Sync.BackupEncryptKey != "" {
		encPath, err := EncryptFile(bundlePath, cfg.Sync.BackupEncryptKey)
		if err != nil {
			fmt.Fprintf(details, "  bundle encrypt error(已中止上传,fail-closed): %v\n", err)
			return oekiterrors.Wrap(err, "bundle encrypt failed, fanout aborted")
		}
		uploadPath = encPath
		fmt.Fprintf(details, "  bundle encrypted: %s\n", filepath.Base(encPath))
	}

	// 2) 组装目的地列表(BackupDestinations)
	var dests []Destination
	for _, d := range cfg.Sync.BackupDestinations {
		dests = append(dests, Destination{
			Type:        DestinationType(d.Type),
			Name:        d.Name,
			Endpoint:    d.Endpoint,
			Region:      d.Region,
			Bucket:      d.Bucket,
			Prefix:      d.Prefix,
			AccessKey:   d.AccessKey,
			SecretKey:   d.SecretKey,
			PathStyle:   d.PathStyle,
			URL:         d.URL,
			Username:    d.Username,
			Password:    d.Password,
			AccountName: d.AccountName,
			AccountKey:  d.AccountKey,
			Container:   d.Container,
			Enabled:     d.Enabled,
		})
	}
	if len(dests) == 0 {
		return stderrors.Join(errs...)
	}

	results := FanoutUpload(ctx, uploadPath, dests)
	okN, failN := 0, 0
	for _, r := range results {
		if r.OK {
			okN++
			fmt.Fprintf(details, "  upload %s (%s): ok (%d bytes)\n", r.Destination, r.Type, r.Bytes)
		} else {
			failN++
			fmt.Fprintf(details, "  upload %s (%s): FAILED: %s\n", r.Destination, r.Type, r.Error)
		}
	}
	fmt.Fprintf(details, "  fanout: %d ok, %d failed\n", okN, failN)
	if failN > 0 {
		errs = append(errs, oekiterrors.New(fmt.Sprintf("fanout: %d/%d destinations failed", failN, okN+failN)))
	}
	return stderrors.Join(errs...)
}
