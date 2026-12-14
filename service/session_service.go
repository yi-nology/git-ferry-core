package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/oekit/pkg/stringx"

	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	"gorm.io/gorm"
)

var (
	ErrInvalidSession   = errors.New("invalid session")
	ErrSessionNotFound  = errors.New("session not found")
	ErrSessionForbidden = errors.New("session does not belong to actor")
)

func tokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func newSessionToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func truncateUA(ua string) string {
	out, _ := stringx.TruncBytes(ua, 512)
	return out
}

// CreateSession 生成 32B 随机 token，DB 只存 SHA-256。
func (s *AuthService) CreateSession(ctx context.Context, userID uint, ip, ua string, idleTTL, absTTL time.Duration) (string, *model.AuthSession, error) {
	token, err := newSessionToken()
	if err != nil {
		return "", nil, err
	}
	now := time.Now().UTC()
	expires := now.Add(idleTTL)
	if abs := now.Add(absTTL); abs.Before(expires) {
		expires = abs
	}
	sess := &model.AuthSession{
		TokenHash: tokenHash(token), UserID: userID,
		CreatedAt: now, LastSeenAt: now, ExpiresAt: expires,
		// UA 按 512 字节预算截断(DB size:512);TruncBytes 回退到 rune 边界,
		// 不会把多字节字符腰斩成非法 UTF-8(旧实现 s[:512] 会)。
		IP: ip, UserAgent: truncateUA(ua),
	}
	if err := s.sessions.Create(ctx, sess); err != nil {
		return "", nil, err
	}
	return token, sess, nil
}

// ValidateSession 校验会话，并按绑定实时计算角色；顺带做 last_seen 节流与滑动过期。
func (s *AuthService) ValidateSession(ctx context.Context, token string, idleTTL, absTTL time.Duration) (*model.User, string, *model.AuthSession, error) {
	sess, err := s.sessions.GetByTokenHash(ctx, tokenHash(token))
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, "", nil, ErrInvalidSession
		}
		return nil, "", nil, err
	}
	now := time.Now().UTC()
	if sess.RevokedAt != nil || !sess.ExpiresAt.After(now) {
		return nil, "", nil, ErrInvalidSession
	}
	u, err := s.users.GetByID(ctx, sess.UserID)
	if err != nil || u.Status != model.UserStatusActive {
		return nil, "", nil, ErrInvalidSession
	}
	role, err := s.EffectiveRole(ctx, u.ID)
	if err != nil {
		return nil, "", nil, err
	}
	newExpires := now.Add(idleTTL)
	if abs := sess.CreatedAt.Add(absTTL); abs.Before(newExpires) {
		newExpires = abs
	}
	if now.Sub(sess.LastSeenAt) >= time.Minute || newExpires.Sub(sess.ExpiresAt) >= time.Minute {
		_ = s.sessions.Touch(ctx, sess.ID, now, newExpires)
		sess.LastSeenAt = now
		sess.ExpiresAt = newExpires
	}
	return u, role, sess, nil
}

// RevokeSession 吊销指定会话；admin=false 时只能吊销自己的。
func (s *AuthService) RevokeSession(ctx context.Context, sessionID, actorID uint, admin bool) error {
	sess, err := s.sessions.GetByID(ctx, sessionID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrSessionNotFound
		}
		return err
	}
	if !admin && sess.UserID != actorID {
		return ErrSessionForbidden
	}
	_, err = s.sessions.Revoke(ctx, sessionID)
	return err
}

func (s *AuthService) RevokeUserSessions(ctx context.Context, userID, exceptID uint) (int64, error) {
	return s.sessions.RevokeByUser(ctx, userID, exceptID)
}

func (s *AuthService) ListSessions(ctx context.Context, userID uint) ([]*model.AuthSession, error) {
	return s.sessions.ListByUser(ctx, userID)
}

// ChangePassword 验证当前密码后更新；不吊销会话（由壳层保留当前、吊销其他）。
func (s *AuthService) ChangePassword(ctx context.Context, userID uint, current, next string) error {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return mapUserErr(err)
	}
	if u.PasswordHash == "" || !VerifyPassword(u.PasswordHash, current) {
		return ErrInvalidCredentials
	}
	if err := s.validatePassword(u.Username, next); err != nil {
		return err
	}
	hash, err := HashPassword(next)
	if err != nil {
		return err
	}
	return s.users.UpdateFields(ctx, userID, map[string]any{
		"password_hash": hash, "must_change_password": false,
	})
}

// ResetPassword 管理员重置；空 next 生成并返回一次，同时吊销全部会话与 Key。
func (s *AuthService) ResetPassword(ctx context.Context, userID uint, next string, mustChange bool) (string, error) {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return "", mapUserErr(err)
	}
	plain := next
	if plain == "" {
		plain, err = GeneratePassword()
		if err != nil {
			return "", err
		}
	}
	if err := s.validatePassword(u.Username, plain); err != nil {
		return "", err
	}
	hash, err := HashPassword(plain)
	if err != nil {
		return "", err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.User{}).Where("id = ?", userID).Updates(map[string]any{
			"password_hash": hash, "must_change_password": mustChange,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.AuthSession{}).Where("user_id = ? AND revoked_at IS NULL", userID).
			Update("revoked_at", time.Now().UTC()).Error; err != nil {
			return err
		}
		return tx.Model(&model.APIKey{}).Where("user_id = ? AND revoked_at IS NULL", userID).
			Update("revoked_at", time.Now().UTC()).Error
	})
	if err != nil {
		return "", err
	}
	if next != "" {
		return "", nil
	}
	return plain, nil
}

// CleanupExpiredSessions 删除过期/已吊销超过宽限期的会话。
func (s *AuthService) CleanupExpiredSessions(ctx context.Context, grace time.Duration) (int64, error) {
	return s.sessions.DeleteExpired(ctx, time.Now().UTC().Add(-grace))
}
