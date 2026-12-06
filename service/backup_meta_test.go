package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/model"
)

// TestBackupMetaDirSeparatesEvidence TD-2:清单与演练历史写元数据目录,
// 备份目录里没有证据;恢复门从元数据目录读清单并校验条目哈希。
func TestBackupMetaDirSeparatesEvidence(t *testing.T) {
	dataDir := t.TempDir()
	metaDir := t.TempDir()
	bundle := filepath.Join(dataDir, "task-a-main-20260101-000000.bundle")
	require.NoError(t, os.WriteFile(bundle, []byte("bundle-content"), 0o640))

	svc := &Service{
		config: &Config{Sync: model.SyncConfig{
			BackupDir:             dataDir,
			BackupMetaDir:         metaDir,
			BackupRequireManifest: true,
		}},
		instanceID: "test-instance",
	}

	// 清单不存在:B 开启 fail-closed ⇒ 拒绝恢复。
	require.Error(t, svc.checkRestoreGate(dataDir, filepath.Base(bundle)))

	m, err := svc.BuildBackupManifest()
	require.NoError(t, err)
	require.NotEmpty(t, m.Entries)

	// 清单落在元数据目录,备份目录里没有。
	_, err = os.Stat(filepath.Join(metaDir, "backup-manifest.json"))
	require.NoError(t, err, "清单必须写入 backup_meta_dir")
	_, err = os.Stat(filepath.Join(dataDir, "backup-manifest.json"))
	require.Error(t, err, "备份目录不得再有清单文件")

	// 演练历史同样落在元数据目录。
	require.Equal(t, filepath.Join(metaDir, "drill-history.jsonl"), svc.drillHistoryPath())

	// 清单齐备 ⇒ 恢复门放行;现场校验也通过。
	require.NoError(t, svc.checkRestoreGate(dataDir, filepath.Base(bundle)))
	verify, err := svc.VerifyBackupManifest()
	require.NoError(t, err)
	require.True(t, verify.OK)

	// 篡改备份包 ⇒ 元数据目录里的清单哈希失配,拒绝恢复。
	require.NoError(t, os.WriteFile(bundle, []byte("tampered"), 0o640))
	require.Error(t, svc.checkRestoreGate(dataDir, filepath.Base(bundle)))
}

// TestBackupMetaDirDefaultsToBackupDir 未配置 backup_meta_dir 时保持
// 存量行为(清单/演练历史仍在备份目录)。
func TestBackupMetaDirDefaultsToBackupDir(t *testing.T) {
	dataDir := t.TempDir()
	svc := &Service{config: &Config{Sync: model.SyncConfig{BackupDir: dataDir}}}
	require.Equal(t, dataDir, svc.backupMetaDir())
	require.Equal(t, filepath.Join(dataDir, "drill-history.jsonl"), svc.drillHistoryPath())
}
