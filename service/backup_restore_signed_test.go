package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/executor"
)

// newSignedRestoreFixture 真 bundle + 签名清单 + 分离证据,并开启
// RequireSignedManifest(端到端恢复演练基线)。
func newSignedRestoreFixture(t *testing.T) (svc *Service, bundleName, dir string) {
	t.Helper()
	dir = t.TempDir()
	sigDir := t.TempDir()
	bundle := makeDrillBundle(t, dir, "task-e2e-main-20261206-000000.bundle")
	s := newBackupService(dir, 0, false)
	s.instanceID = "restore-test"
	s.config.Sync.BackupSignKey = "restore-sign-key"
	s.config.Sync.BackupSignatureDir = sigDir
	s.config.Sync.BackupRequireManifest = true
	s.config.Sync.BackupRequireSignedManifest = true
	_, err := s.BuildBackupManifest()
	require.NoError(t, err)
	return s, filepath.Base(bundle), dir
}

// TestRestoreBundle_SignedEvidenceEndToEnd 真实 bundle 经签名清单+分离证据
// 校验后恢复成功,恢复出的仓库有有效 HEAD。
func TestRestoreBundle_SignedEvidenceEndToEnd(t *testing.T) {
	s, name, _ := newSignedRestoreFixture(t)
	dest := filepath.Join(t.TempDir(), "restored")
	require.NoError(t, s.RestoreBundle(context.Background(), name, dest))

	repo, err := git.PlainOpen(dest)
	require.NoError(t, err)
	head, err := repo.Head()
	require.NoError(t, err)
	assert.NotEmpty(t, head.Hash().String())
}

// TestRestoreBundle_RejectsTamperedBundle 备份包被追加字节(内容被改) ⇒
// 清单哈希闸拒绝恢复。
func TestRestoreBundle_RejectsTamperedBundle(t *testing.T) {
	s, name, dir := newSignedRestoreFixture(t)
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.Write([]byte("tampered"))
	require.NoError(t, err)
	require.NoError(t, f.Close())

	err = s.RestoreBundle(context.Background(), name, filepath.Join(t.TempDir(), "restored"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "哈希")
}

// TestRestoreBundle_RejectsSwappedManifest 清单一同被替换(证据仍绑旧哈希)⇒
// 分离证据校验拒绝,即使内嵌签名看起来自洽。
func TestRestoreBundle_RejectsSwappedManifest(t *testing.T) {
	s, name, dir := newSignedRestoreFixture(t)
	m, err := executor.LoadManifest(dir)
	require.NoError(t, err)
	require.NotEmpty(t, m.Entries)
	m.Entries[0].SHA256 = "deadbeef"
	_, err = executor.SaveManifest(m)
	require.NoError(t, err)

	err = s.RestoreBundle(context.Background(), name, filepath.Join(t.TempDir(), "restored"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "签名证据与当前清单不符")
}

// TestRestoreBundle_RejectsUnsignedManifest RequireSignedManifest 开启但
// 清单未签名 ⇒ 拒绝恢复。
func TestRestoreBundle_RejectsUnsignedManifest(t *testing.T) {
	dir := t.TempDir()
	bundle := makeDrillBundle(t, dir, "task-unsigned-main-20261206-000000.bundle")
	s := newBackupService(dir, 0, false)
	s.instanceID = "restore-test"
	// 未配签名密钥 ⇒ 清单未签名
	_, err := s.BuildBackupManifest()
	require.NoError(t, err)

	s.config.Sync.BackupSignKey = "restore-sign-key"
	s.config.Sync.BackupSignatureDir = t.TempDir()
	s.config.Sync.BackupRequireSignedManifest = true
	err = s.RestoreBundle(context.Background(), filepath.Base(bundle), filepath.Join(t.TempDir(), "restored"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "未签名")
}
