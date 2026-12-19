package executor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/model"
)

// TestFanoutBundle_EncryptFailClosed 密钥已配置但加密失败 ⇒ 中止扇出上传。
//
// 回归背景(P1,fail-open):旧实现加密失败只记错误、继续把**明文** bundle
// 推上异地目的地(fail-open)。本测试用坏密钥长度触发加密失败,断言
// 返回错误且不落任何目的地。
func TestFanoutBundle_EncryptFailClosed(t *testing.T) {
	svc := newMockService()
	exec, err := NewExecutor(svc)
	require.NoError(t, err)

	bundle := filepath.Join(t.TempDir(), "repo.bundle")
	require.NoError(t, os.WriteFile(bundle, []byte("payload"), 0o600))
	// 密钥是口令 SHA-256 派生(任意串都能派生成功)⇒ 用不可读的源文件
	// 触发加密失败(密钥错/读文件错同路)。
	require.NoError(t, os.Chmod(bundle, 0o000))
	t.Cleanup(func() { _ = os.Chmod(bundle, 0o600) })
	details := &strings.Builder{}

	cfg := &model.Config{Sync: model.SyncConfig{
		BackupEncryptKey:   "some-passphrase",
		BackupDestinations: []model.BackupDestinationConfig{{Type: "s3", Name: "dst", Bucket: "b"}},
	}}
	err = exec.fanoutBundle(context.TODO(), bundle, cfg, details)
	require.Error(t, err, "加密失败必须中止(fail-closed)")
	require.Contains(t, err.Error(), "encrypt failed")
	require.NotContains(t, details.String(), "upload", "中止后不得进入上传环节")
}
