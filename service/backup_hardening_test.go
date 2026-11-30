package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/executor"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	"gorm.io/gorm"
)

// newHardeningServiceForGate 备份强化测试服务(带审计面)。
func newHardeningServiceForGate(t *testing.T, backupDir, signKey string) *Service {
	t.Helper()
	svc := newDrillTestService(t, backupDir)
	svc.config.Sync.BackupSignKey = signKey
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.OperationLog{}))
	svc.opLogs = newOperationLogServiceForTest(db)
	return svc
}

func newOperationLogServiceForTest(db *gorm.DB) *OperationLogService {
	return NewOperationLogService(repository.NewOperationLogRepository(db))
}

// withProtectedDays 设置保留期锁定窗口。
func withProtectedDays(svc *Service, days int) *Service {
	svc.config.Sync.BackupProtectedDays = days
	return svc
}

// writeAgedBundle 写一份指定修改时间的假 bundle。
func writeAgedBundle(t *testing.T, dir, name string, age time.Time) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o750))
	p := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(p, []byte("payload"), 0o640))
	require.NoError(t, os.Chtimes(p, age, age))
}

// TestManifest_SignAndVerify 签名往返:签名后验签通过;篡改任一字段
// 验签失败;未签名清单返回 ErrManifestUnsigned;有签名无 key 拒绝。
func TestManifest_SignAndVerify(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "t1-main-20260101-000000.bundle"),
		[]byte("payload"), 0o640))
	m, err := executor.BuildManifest(dir)
	require.NoError(t, err)

	// 未签名 ⇒ 哨兵
	require.ErrorIs(t, m.VerifySignature("k"), executor.ErrManifestUnsigned)

	// 签名 → 验签通过
	require.NoError(t, m.SignManifest("sign-key-1", "worker-a"))
	require.NoError(t, m.VerifySignature("sign-key-1"))
	assert.Equal(t, executor.ManifestSignatureAlgorithm, m.Signature.Algorithm)
	assert.Equal(t, "worker-a", m.Signature.Signer)

	// 篡改条目 ⇒ 验签失败(签名覆盖 Merkle 载荷)
	m.Entries[0].SHA256 = "deadbeef"
	require.ErrorIs(t, m.VerifySignature("sign-key-1"), executor.ErrManifestSignatureInvalid)

	// 换 key ⇒ 失败(密钥独立面)
	m2, err := executor.BuildManifest(dir)
	require.NoError(t, err)
	require.NoError(t, m2.SignManifest("sign-key-1", ""))
	require.ErrorIs(t, m2.VerifySignature("sign-key-other"), executor.ErrManifestSignatureInvalid)

	// 有签名但 key 为空 ⇒ fail-closed(验不了就拒绝)
	require.Error(t, m2.VerifySignature(""))
}

// TestRestoreGate_SignatureFailClosed 恢复验签门(#59 验收:manifest
// 验签失败的备份包拒绝恢复)。
func TestRestoreGate_SignatureFailClosed(t *testing.T) {
	dir := t.TempDir()
	name := "t1-main-20260101-000000.bundle"
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("payload"), 0o640))

	svc := newHardeningServiceForGate(t, dir, "sign-key")

	// 建清单并签名
	m, err := executor.BuildManifest(dir)
	require.NoError(t, err)
	require.NoError(t, m.SignManifest("sign-key", "worker-a"))
	_, err = executor.SaveManifest(m)
	require.NoError(t, err)

	// 正常包:恢复门通过
	require.NoError(t, svc.checkRestoreGate(dir, name))

	// 篡改包内容 ⇒ 哈希不符,拒绝
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("tampered"), 0o640))
	gateErr := svc.checkRestoreGate(dir, name)
	require.Error(t, gateErr)
	assert.Contains(t, gateErr.Error(), "哈希与清单不符")

	// 签名值被伪造 ⇒ 验签失败,拒绝(fail-closed)
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("payload"), 0o640))
	stored, err := executor.LoadManifest(dir)
	require.NoError(t, err)
	stored.Signature.Value = "forged"
	require.NoError(t, saveManifestBytes(t, dir, stored))
	gateErr = svc.checkRestoreGate(dir, name)
	require.Error(t, gateErr)
	assert.Contains(t, gateErr.Error(), "验签失败")

	// 有签名但服务端没配 key ⇒ 同样拒绝(验不了 = 不可信)
	svc.config.Sync.BackupSignKey = ""
	gateErr = svc.checkRestoreGate(dir, name)
	require.Error(t, gateErr)
	assert.Contains(t, gateErr.Error(), "no verify key")
}

// TestRestoreGate_UnsignedCompat 无签名清单(存量):哈希匹配放行;
// 不在清单中的包拒绝;篡改的包拒绝。
func TestRestoreGate_UnsignedCompat(t *testing.T) {
	dir := t.TempDir()
	name := "t1-main-20260101-000000.bundle"
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("payload"), 0o640))
	svc := newHardeningServiceForGate(t, dir, "")

	m, err := executor.BuildManifest(dir) // 不签名(存量形态)
	require.NoError(t, err)
	_, err = executor.SaveManifest(m)
	require.NoError(t, err)

	require.NoError(t, svc.checkRestoreGate(dir, name), "存量无签名清单:哈希匹配放行")
	require.Error(t, svc.checkRestoreGate(dir, "other-main-20260101-000000.bundle"), "不在清单中的包拒绝")
}

// TestCleanup_ProtectedWindow 过期清理的保留期锁定:窗口覆盖 retention
// ⇒ 不可删(protected > retention 时夹层文件同时受两道闸约束)。
func TestCleanup_ProtectedWindow(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	writeAgedBundle(t, dir, "t1-main-"+now.AddDate(0, 0, -40).Format("20060102-150405")+".bundle", now.AddDate(0, 0, -40))
	writeAgedBundle(t, dir, "t1-main-"+now.AddDate(0, 0, -10).Format("20060102-150405")+".bundle", now.AddDate(0, 0, -10))
	writeAgedBundle(t, dir, "t1-main-"+now.AddDate(0, 0, -1).Format("20060102-150405")+".bundle", now.AddDate(0, 0, -1))

	svc := withProtectedDays(newHardeningServiceForGate(t, dir, ""), 90)
	svc.config.Sync.BackupRetentionDays = 30

	// retention=30 天应删 40 天那份;protected=90 天把它罩住 ⇒ 全保
	removed, err := svc.CleanupExpiredBackups()
	require.NoError(t, err)
	assert.Equal(t, 0, removed, "保留期锁定窗口覆盖 retention ⇒ 不可删")
	left, _ := executor.ListBundles(dir, "")
	assert.Len(t, left, 3)
}

// TestCleanup_ProtectedAllowsBeyondWindow 锁定窗口之外的旧文件照常清理。
func TestCleanup_ProtectedAllowsBeyondWindow(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	writeAgedBundle(t, dir, "t1-main-"+now.AddDate(0, 0, -200).Format("20060102-150405")+".bundle", now.AddDate(0, 0, -200))
	writeAgedBundle(t, dir, "t1-main-"+now.AddDate(0, 0, -40).Format("20060102-150405")+".bundle", now.AddDate(0, 0, -40))

	svc := withProtectedDays(newHardeningServiceForGate(t, dir, ""), 90)
	svc.config.Sync.BackupRetentionDays = 30

	removed, err := svc.CleanupExpiredBackups()
	require.NoError(t, err)
	assert.Equal(t, 1, removed, "窗口外(200 天)过期文件照常清理")
	assert.Equal(t, 0, len(mustFind(t, dir, "200")), "200 天那份必须已删")
	left, _ := executor.ListBundles(dir, "")
	assert.Len(t, left, 1)
}

func mustFind(t *testing.T, dir, needle string) []string {
	t.Helper()
	all, err := executor.ListBundles(dir, "")
	require.NoError(t, err)
	var hit []string
	for _, b := range all {
		if contains(b.Name, needle) {
			hit = append(hit, b.Name)
		}
	}
	return hit
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

func saveManifestBytes(t *testing.T, dir string, m *executor.BackupManifest) error {
	t.Helper()
	_, err := executor.SaveManifest(m)
	_ = dir
	return err
}

var _ = context.Background()
