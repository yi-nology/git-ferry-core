package service

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// ErrPasswordPolicy 密码不满足策略（壳层映射 400）。
var ErrPasswordPolicy = errors.New("password policy violation")

const (
	argonTime    = 1
	argonMemory  = 64 * 1024 // KiB
	argonThreads = 4
	argonKeyLen  = 32
	argonSaltLen = 16
)

// HashPassword 生成 Argon2id PHC 字符串。
func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword 校验 Argon2id PHC 字符串；任何格式错误都返回 false。
func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != "v=19" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ValidatePasswordPolicy 默认边界（12–128）的便捷入口。
func ValidatePasswordPolicy(username, password string, minLen int) error {
	return ValidatePasswordPolicyBounds(username, password, minLen, 128)
}

// ValidatePasswordPolicyBounds 长度优先、不得与用户名相同；边界来自壳层配置。
func ValidatePasswordPolicyBounds(username, password string, minLen, maxLen int) error {
	if minLen <= 0 {
		minLen = 12
	}
	if maxLen <= 0 {
		maxLen = 128
	}
	if len(password) < minLen {
		return fmt.Errorf("%w: 至少 %d 个字符", ErrPasswordPolicy, minLen)
	}
	if len(password) > maxLen {
		return fmt.Errorf("%w: 最多 %d 个字符", ErrPasswordPolicy, maxLen)
	}
	if strings.EqualFold(password, username) {
		return fmt.Errorf("%w: 不能与用户名相同", ErrPasswordPolicy)
	}
	return nil
}

// GeneratePassword 生成一次性初始密码（24 字节随机，base64url）。
func GeneratePassword() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "gf-" + base64.RawURLEncoding.EncodeToString(b), nil
}
