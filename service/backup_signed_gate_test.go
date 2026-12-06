package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/executor"
)

const signedGateBundle = "t1-main-20261206-000000.bundle"

// newSignedGateService 备份目录 + 分离证据目录 + 一个 bundle。
func newSignedGateService(t *testing.T) (svc *Service, dir, sigDir string) {
	t.Helper()
	dir = t.TempDir()
	sigDir = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, signedGateBundle), []byte("payload"), 0o600))
	s := newBackupService(dir, 0, false)
	s.config.Sync.BackupSignKey = "sign-key"
	s.config.Sync.BackupSignatureDir = sigDir
	return s, dir, sigDir
}

// TestRestoreGate_RequireSignedManifestPasses 签名 + 分离证据齐备 ⇒ 放行。
func TestRestoreGate_RequireSignedManifestPasses(t *testing.T) {
	s, dir, _ := newSignedGateService(t)
	s.config.Sync.BackupRequireSignedManifest = true
	s.config.Sync.BackupRequireManifest = true

	_, err := s.BuildBackupManifest()
	require.NoError(t, err)
	require.NoError(t, s.checkRestoreGate(dir, signedGateBundle))
}

// TestRestoreGate_RequireSigned_NoKeyRejected 开启签名门但没配密钥 ⇒ 拒绝。
func TestRestoreGate_RequireSigned_NoKeyRejected(t *testing.T) {
	s, dir, _ := newSignedGateService(t)
	s.config.Sync.BackupRequireSignedManifest = true
	_, err := s.BuildBackupManifest()
	require.NoError(t, err)

	s.config.Sync.BackupSignKey = ""
	err = s.checkRestoreGate(dir, signedGateBundle)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BackupSignKey")
}

// TestRestoreGate_RequireSigned_UnsignedRejected 清单未签名 ⇒ 拒绝。
func TestRestoreGate_RequireSigned_UnsignedRejected(t *testing.T) {
	s, dir, sigDir := newSignedGateService(t)
	s.config.Sync.BackupSignKey = ""
	s.config.Sync.BackupSignatureDir = "" // 先做一份未签名清单
	_, err := s.BuildBackupManifest()
	require.NoError(t, err)

	s.config.Sync.BackupSignKey = "sign-key"
	s.config.Sync.BackupSignatureDir = sigDir
	s.config.Sync.BackupRequireSignedManifest = true
	err = s.checkRestoreGate(dir, signedGateBundle)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "未签名")
}

// TestRestoreGate_RequireSigned_NoEvidenceDirRejected 未配置分离证据目录 ⇒ 拒绝。
func TestRestoreGate_RequireSigned_NoEvidenceDirRejected(t *testing.T) {
	s, dir, _ := newSignedGateService(t)
	s.config.Sync.BackupRequireSignedManifest = true
	_, err := s.BuildBackupManifest()
	require.NoError(t, err)

	s.config.Sync.BackupSignatureDir = ""
	err = s.checkRestoreGate(dir, signedGateBundle)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BackupSignatureDir")
}

// TestRestoreGate_RequireSigned_MissingEvidenceRejected 证据文件被删 ⇒ 拒绝
// (删证据不能降级成「只验内嵌签名」)。
func TestRestoreGate_RequireSigned_MissingEvidenceRejected(t *testing.T) {
	s, dir, sigDir := newSignedGateService(t)
	s.config.Sync.BackupRequireSignedManifest = true
	_, err := s.BuildBackupManifest()
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(sigDir, "backup-manifest.sig.json")))

	err = s.checkRestoreGate(dir, signedGateBundle)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "signature evidence")
}

// TestRestoreGate_RequireSigned_ManifestSwapRejected 清单被替换(证据仍绑
// 旧哈希)⇒ 拒绝:备份包+清单一同换掉也过不了哈希绑定。
func TestRestoreGate_RequireSigned_ManifestSwapRejected(t *testing.T) {
	s, dir, _ := newSignedGateService(t)
	s.config.Sync.BackupRequireSignedManifest = true
	_, err := s.BuildBackupManifest()
	require.NoError(t, err)

	// 篡改清单内容(模拟连同备份包一起替换):哈希绑定先失配
	m, err := executor.LoadManifest(dir)
	require.NoError(t, err)
	require.NotEmpty(t, m.Entries)
	m.Entries[0].SHA256 = "deadbeef"
	_, err = executor.SaveManifest(m)
	require.NoError(t, err)

	err = s.checkRestoreGate(dir, signedGateBundle)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "签名证据与当前清单不符")
}

// TestBuildBackupManifest_EvidenceDirWithoutKeyFails 配了证据目录却没配
// 签名密钥 ⇒ 生成失败(fail-closed,不能静默缺证据)。
func TestBuildBackupManifest_EvidenceDirWithoutKeyFails(t *testing.T) {
	s, _, _ := newSignedGateService(t)
	s.config.Sync.BackupSignKey = ""
	_, err := s.BuildBackupManifest()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "未签名")
}
