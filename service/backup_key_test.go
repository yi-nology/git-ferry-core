package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/model"
)

// TestBackupSignKeyFileSignsManifest TD-7:密钥文件优先于内联配置,
// 签名/验签使用文件内容。
func TestBackupSignKeyFileSignsManifest(t *testing.T) {
	backupDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(backupDir, "task-a.bundle"), []byte("bundle"), 0o600))
	keyFile := filepath.Join(t.TempDir(), "sign.key")
	require.NoError(t, os.WriteFile(keyFile, []byte("file-secret\n"), 0o600))

	svc := &Service{
		config: &Config{Sync: model.SyncConfig{
			BackupDir:         backupDir,
			BackupSignKey:     "inline-secret", // 文件优先,内联不生效
			BackupSignKeyFile: keyFile,
		}},
		instanceID: "test-instance",
	}
	m, err := svc.BuildBackupManifest()
	require.NoError(t, err)
	require.NotNil(t, m.Signature)
	require.NoError(t, m.VerifySignature("file-secret"), "必须用文件里的密钥签名")
	require.Error(t, m.VerifySignature("inline-secret"), "内联密钥不得覆盖文件")
}

// TestBackupSignKeyFileMissingFailsClosed 文件不可读 ⇒ 生成清单失败,
// 不得静默降级为「未签名」。
func TestBackupSignKeyFileMissingFailsClosed(t *testing.T) {
	backupDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(backupDir, "task-a.bundle"), []byte("bundle"), 0o600))
	svc := &Service{
		config: &Config{Sync: model.SyncConfig{
			BackupDir:         backupDir,
			BackupSignKeyFile: filepath.Join(t.TempDir(), "does-not-exist.key"),
		}},
		instanceID: "test-instance",
	}
	_, err := svc.BuildBackupManifest()
	require.Error(t, err)
	require.Contains(t, err.Error(), "backup_sign_key_file")
}

// TestBackupSignKeyFileEmptyFailsClosed 空文件同样 fail-closed。
func TestBackupSignKeyFileEmptyFailsClosed(t *testing.T) {
	backupDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(backupDir, "task-a.bundle"), []byte("bundle"), 0o600))
	keyFile := filepath.Join(t.TempDir(), "empty.key")
	require.NoError(t, os.WriteFile(keyFile, []byte("  \n"), 0o600))
	svc := &Service{
		config: &Config{Sync: model.SyncConfig{
			BackupDir:         backupDir,
			BackupSignKeyFile: keyFile,
		}},
		instanceID: "test-instance",
	}
	_, err := svc.BuildBackupManifest()
	require.Error(t, err)
	require.Contains(t, err.Error(), "内容为空")
}
