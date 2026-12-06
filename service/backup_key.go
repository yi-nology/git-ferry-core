package service

import (
	"os"
	"strings"

	oekiterrors "github.com/oekit/pkg/errors"
)

// backupSigningKey 解析生效的清单签名密钥(TD-7)。
//
// 优先级:BackupSignKeyFile > BackupSignKey(文件便于用 secret 挂载,
// 与 config 权限分离)。文件读取失败或内容为空 ⇒ **fail-closed**:
// 调用方必须中止签名/恢复,不得静默退化成「未签名」—— 否则攻击者只要
// 让密钥文件不可读就能降低验签要求。
func (s *Service) backupSigningKey() (string, error) {
	if s.config == nil {
		return "", oekiterrors.New("backup signing key: config is nil")
	}
	path := strings.TrimSpace(s.config.Sync.BackupSignKeyFile)
	if path == "" {
		return s.config.Sync.BackupSignKey, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", oekiterrors.Wrap(err, "read backup_sign_key_file")
	}
	key := strings.TrimSpace(string(raw))
	if key == "" {
		return "", oekiterrors.New("backup_sign_key_file 内容为空")
	}
	return key, nil
}
