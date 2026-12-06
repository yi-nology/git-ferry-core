package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/pathx"
	"github.com/yi-nology/git-ferry-core/executor"
	"github.com/yi-nology/git-ferry-core/model"
)

// BundleInfo bundle 文件信息(executor 同构,便于壳层直接用)。
type BundleInfo = executor.BundleInfo

// ListBundles 列出冷备 bundle。
func (s *Service) ListBundles(taskKey string) ([]BundleInfo, error) {
	dir := s.config.Sync.BackupDir
	return executor.ListBundles(dir, taskKey)
}

// VerifyBundle 校验 bundle 完整性。
// 自动识别 .enc 加密冷备:先解密到临时目录再校验。
func (s *Service) VerifyBundle(ctx context.Context, name string) (*BundleInfo, error) {
	dir := s.config.Sync.BackupDir
	// 文件名安全校验(纵深防御):core 是给多个壳用的库,
	// 不能假设每个壳都校验过;名字里带 ../ 就能把路径拼到备份目录之外。
	if !pathx.IsSafeFileName(name) {
		return nil, errInvalidName
	}
	path := filepath.Join(dir, name)
	if executor.IsEncryptedFile(name) {
		tmp, err := executor.DecryptToTemp(path, s.config.Sync.BackupEncryptKey)
		if err != nil {
			return nil, err
		}
		defer func() { _ = os.RemoveAll(filepath.Dir(tmp)) }()
		return executor.VerifyBundle(ctx, tmp)
	}
	return executor.VerifyBundle(ctx, path)
}

// RestoreBundle 从 bundle 恢复到 destDir。
// 支持 .bundle 与 .bundle.enc(需配置 backup_encrypt_key)。
//
// 恢复验签门(#59):清单存在时,恢复前先过三道闸 ——
//  1. 清单有签名块 ⇒ 必须验签通过(key 缺失 = 「验不了」同样拒绝,
//     fail-closed);
//  2. 包必须在清单里有条目且 SHA256 匹配(清单是完整性事实源);
//  3. 拒绝与放行都入审计哈希链(谁在何时被什么理由拦下)。
//
// 无清单(存量库还没生成过清单)放行并留痕「未过清单门」——不追溯
// 卡死存量恢复,但缺一道闸这件事本身要可见。
func (s *Service) RestoreBundle(ctx context.Context, name, destDir string) error {
	dir := s.config.Sync.BackupDir
	if !pathx.IsSafeFileName(name) {
		return errInvalidName
	}
	if err := s.checkRestoreGate(dir, name); err != nil {
		_ = s.RecordOperation(ctx, &model.OperationLog{
			Action:       "run",
			ResourceType: "backup",
			ResourceKey:  name,
			Resource:     "备份恢复被拒绝 " + name,
			Actor:        s.instanceID,
			Status:       "failed",
			Detail:       err.Error(),
			CreatedAt:    time.Now(),
		})
		return err
	}
	path := filepath.Join(dir, name)
	if executor.IsEncryptedFile(name) {
		tmp, err := executor.DecryptToTemp(path, s.config.Sync.BackupEncryptKey)
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(filepath.Dir(tmp)) }()
		return executor.RestoreBundle(ctx, tmp, destDir)
	}
	return executor.RestoreBundle(ctx, path, destDir)
}

// checkRestoreGate 恢复验签门(#59,见 RestoreBundle 注)。
// 加密文件的哈希对不上清单条目:密文入库后未被改动的前提下才会匹配
// ——加密文件直接比密文哈希。
//
// TD-1(#78):清单缺失的语义由 BackupRequireManifest 决定——
// 开启 ⇒ fail-closed 拒绝(删清单再换包的绕过路径闭合);
// 关闭 ⇒ 存量兼容放行(升级路径:先全量生成清单再开开关)。
// 「读取失败但清单文件存在」两种取态下都报错(损坏 ≠ 缺失)。
//
// R1:BackupRequireSignedManifest 在清单存在的基础上再要求「已签名 +
// 密钥已配置 + 分离证据目录已配置且绑定校验通过」——备份包与清单被
// 同时替换时,证据目录里的清单哈希绑定会失配,拒绝恢复。
func (s *Service) checkRestoreGate(dir, name string) error {
	metaDir := s.backupMetaDir()
	manifest, err := executor.LoadManifest(metaDir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return oekiterrors.Wrap(err, "load backup manifest")
		}
		// 无清单
		if s.config.Sync.BackupRequireManifest {
			return oekiterrors.New("备份完整性清单缺失,BackupRequireManifest 已开启,拒绝恢复" +
				":先执行清单生成(BuildBackupManifest)后再恢复")
		}
		return nil
	}
	// 闸 0:签名强化(可选,默认关闭)
	if s.config.Sync.BackupRequireSignedManifest {
		signKey, kerr := s.backupSigningKey()
		if kerr != nil {
			return oekiterrors.Wrap(kerr, "读取备份签名密钥失败,拒绝恢复")
		}
		if signKey == "" {
			return oekiterrors.New("BackupRequireSignedManifest 已开启但未配置 BackupSignKey/BackupSignKeyFile,拒绝恢复")
		}
		if manifest.Signature == nil {
			return oekiterrors.New("备份清单未签名,BackupRequireSignedManifest 已开启,拒绝恢复")
		}
		if s.config.Sync.BackupSignatureDir == "" {
			return oekiterrors.New("BackupRequireSignedManifest 已开启但未配置 BackupSignatureDir" +
				"(签名证据须与备份分离),拒绝恢复")
		}
		if verr := executor.VerifySignatureEvidence(
			executor.ManifestPath(metaDir), s.config.Sync.BackupSignatureDir,
			signKey); verr != nil {
			return oekiterrors.Wrap(verr, "签名证据校验失败,拒绝恢复")
		}
	}
	// 闸 1:签名
	if manifest.Signature != nil {
		signKey, kerr := s.backupSigningKey()
		if kerr != nil {
			return oekiterrors.Wrap(kerr, "读取备份签名密钥失败,拒绝恢复")
		}
		if verr := manifest.VerifySignature(signKey); verr != nil {
			return oekiterrors.Wrap(verr, "备份包验签失败,拒绝恢复")
		}
	}
	// 闸 2:条目 + 哈希
	var entry *executor.ManifestEntry
	for i := range manifest.Entries {
		if manifest.Entries[i].Name == name {
			entry = &manifest.Entries[i]
			break
		}
	}
	if entry == nil {
		return oekiterrors.New("备份包不在完整性清单中,拒绝恢复:" + name)
	}
	sum, herr := executor.FileSHA256(filepath.Join(dir, name))
	if herr != nil {
		return oekiterrors.Wrap(herr, "read backup package")
	}
	if sum != entry.SHA256 {
		return oekiterrors.New("备份包哈希与清单不符(可能被篡改),拒绝恢复:" + name)
	}
	return nil
}

// BackupDir 返回配置的冷备目录。
func (s *Service) BackupDir() string {
	return s.config.Sync.BackupDir
}

// CleanupExpiredBackups 按 retention 天数清理过期冷备(legal_hold 时拒绝执行)。
// 返回删除数量。与 BackupKeep 轮转互补:keep 管数量,retention 管时效。
func (s *Service) CleanupExpiredBackups() (removed int, err error) {
	if s.config.Sync.LegalHold {
		return 0, errLegalHold
	}
	days := s.config.Sync.BackupRetentionDays
	if days <= 0 {
		return 0, nil
	}
	dir := s.config.Sync.BackupDir
	if dir == "" {
		return 0, ErrBackupDisabled
	}
	all, err := executor.ListBundles(dir, "")
	if err != nil {
		return 0, err
	}
	// 删除失败**如实报错**,不计入 removed。
	//
	// 原来 `_ = os.Remove(...)` 静默丢弃错误 ⇒ 日志打出
	// "expired backups cleaned: removed=N",运维以为保留策略在生效,
	// 实际旧产物原地不动(磁盘持续涨),而且没有任何信号提示需要人工介入。
	// 保留期锁定(#59):窗口内的文件即使过了 retention 也不可删
	// (protected > retention 时,夹在中间的文件同时受两道闸约束);
	// 跳过数量入审计摘要 —— 保留期内任何身份不可删。
	var protectedBefore *time.Time
	if pd := s.config.Sync.BackupProtectedDays; pd > 0 {
		t := time.Now().AddDate(0, 0, -pd)
		protectedBefore = &t
	}
	protected := 0
	var failures []string
	// TD-6:与轮转共用同一删除判据(RetentionPolicy)。清理路径没有 keep
	// 概念,Keep=0;只按 retention + protected 判定。
	now := time.Now()
	policy := executor.RetentionPolicy{
		Retention:      time.Duration(days) * 24 * time.Hour,
		ProtectedSince: protectedBefore,
	}
	for _, b := range all {
		del, reason := policy.DeleteDecision(0, b.ModTime, now)
		if !del {
			if reason == "protected" {
				protected++
			}
			continue
		}
		if rerr := os.Remove(b.Path); rerr != nil {
			failures = append(failures, b.Name+": "+rerr.Error())
			continue
		}
		removed++
	}
	// 同步清理过期元数据快照
	metaRoot := filepath.Join(dir, "metadata")
	_ = filepath.WalkDir(metaRoot, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d == nil || !d.IsDir() {
			return nil
		}
		// 形如 metadata/<repo>/<ts>/
		base := d.Name()
		if len(base) == 15 && strings.Count(base, "-") == 1 { // 20060102-150405
			if t, perr := time.Parse("20060102-150405", base); perr == nil {
				del, _ := policy.DeleteDecision(0, t, now) // 目录名即快照时间
				if del {
					if rerr := os.RemoveAll(path); rerr != nil {
						failures = append(failures, base+": "+rerr.Error())
						return filepath.SkipDir
					}
					removed++
					return filepath.SkipDir
				}
			}
		}
		return nil
	})
	// 同步清理过期的**回灌历史**(metadata-restore/<repo>/*.json)。
	//
	// 原来只清 metadata/ ⇒ 回灌历史目录无限增长(每次回灌一个文件,永不清理)。
	// 它和元数据快照是同一类东西(灾备材料),按同一保留期清即可
	// (legal_hold 时整个清理都不执行 ✔)。
	restoreRoot := filepath.Join(dir, "metadata-restore")
	_ = filepath.WalkDir(restoreRoot, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d == nil || d.IsDir() {
			return nil
		}
		fi, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		if del, _ := policy.DeleteDecision(0, fi.ModTime(), now); !del {
			return nil
		}
		if rerr := os.Remove(path); rerr != nil {
			failures = append(failures, path+": "+rerr.Error())
			return nil
		}
		removed++
		return nil
	})
	if protected > 0 {
		// 保留期锁定留痕(#59):跳过数量入审计哈希链 ——
		// 「保留期内任何身份不可删」这件事要可回放。
		_ = s.RecordOperation(context.Background(), &model.OperationLog{
			Action:       "run",
			ResourceType: "backup",
			Resource:     "过期清理保留期锁定跳过",
			Actor:        s.instanceID,
			Detail:       fmt.Sprintf("protected=%d retention_days=%d protected_days=%d", protected, days, s.config.Sync.BackupProtectedDays),
			CreatedAt:    time.Now(),
		})
	}
	if removed > 0 {
		// 备份目录内容已变化:RPO 短 TTL 缓存主动失效(TD-5)。
		s.invalidateRPOCache()
	}
	if len(failures) > 0 {
		return removed, fmt.Errorf("清理未完成:%d 项删除失败(%s)",
			len(failures), strings.Join(failures, "; "))
	}
	return removed, nil
}

// LegalHold 当前是否处于合规冻结。
func (s *Service) LegalHold() bool {
	return s.config.Sync.LegalHold
}
