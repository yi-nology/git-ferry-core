package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

var (
	ErrInvalidAPIKey   = errors.New("invalid api key")
	ErrAPIKeyNotFound  = errors.New("api key not found")
	ErrAPIKeyForbidden = errors.New("api key does not belong to actor")
)

func newAPIKeyPlain() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "gf_" + base64.RawURLEncoding.EncodeToString(b), nil
}

// CreateAPIKey 创建长期 Key；role 为空继承 owner，且不得高于 owner 当前角色。
func (s *AuthService) CreateAPIKey(ctx context.Context, ownerID uint, name, role string, expiresAt *time.Time, actor uint) (string, *model.APIKey, error) {
	owner, err := s.users.GetByID(ctx, ownerID)
	if err != nil {
		return "", nil, mapUserErr(err)
	}
	if owner.Status != model.UserStatusActive {
		return "", nil, ErrInvalidAPIKey
	}
	ownerRole, err := s.EffectiveRole(ctx, ownerID)
	if err != nil {
		return "", nil, err
	}
	if role == "" {
		role = ownerRole
	}
	if model.RoleRank(role) == 0 || model.RoleRank(role) > model.RoleRank(ownerRole) {
		return "", nil, errors.New("api key role cannot exceed owner role")
	}
	if name = strings.TrimSpace(name); name == "" {
		return "", nil, errors.New("api key name is required")
	}
	if expiresAt != nil && !expiresAt.After(time.Now()) {
		return "", nil, errors.New("api key expiry must be in the future")
	}
	plain, err := newAPIKeyPlain()
	if err != nil {
		return "", nil, err
	}
	key := &model.APIKey{
		Name: name, KeyHash: tokenHash(plain), Prefix: plain[:10],
		UserID: ownerID, Role: role, ExpiresAt: expiresAt, CreatedBy: actor,
	}
	if err := s.keys.Create(ctx, key); err != nil {
		return "", nil, err
	}
	return plain, key, nil
}

// VerifyAPIKey 校验 DB Key；角色每次按 owner 当前角色钳制（降权即时生效）。
func (s *AuthService) VerifyAPIKey(ctx context.Context, plain string) (*model.User, string, *model.APIKey, error) {
	if !strings.HasPrefix(plain, "gf_") {
		return nil, "", nil, ErrInvalidAPIKey
	}
	key, err := s.keys.GetByHash(ctx, tokenHash(plain))
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, "", nil, ErrInvalidAPIKey
		}
		return nil, "", nil, err
	}
	now := time.Now().UTC()
	if key.RevokedAt != nil || (key.ExpiresAt != nil && !key.ExpiresAt.After(now)) {
		return nil, "", nil, ErrInvalidAPIKey
	}
	u, err := s.users.GetByID(ctx, key.UserID)
	if err != nil || u.Status != model.UserStatusActive {
		return nil, "", nil, ErrInvalidAPIKey
	}
	ownerRole, err := s.EffectiveRole(ctx, u.ID)
	if err != nil {
		return nil, "", nil, err
	}
	role := ownerRole
	if key.Role != "" {
		role = model.ClampRole(key.Role, ownerRole)
	}
	if key.LastUsedAt == nil || now.Sub(*key.LastUsedAt) >= time.Minute {
		_ = s.keys.TouchLastUsed(ctx, key.ID, now)
		key.LastUsedAt = &now
	}
	return u, role, key, nil
}

func (s *AuthService) ListAPIKeys(ctx context.Context, ownerID uint, all bool) ([]*model.APIKey, error) {
	if all {
		return s.keys.ListAll(ctx, ownerID)
	}
	return s.keys.ListByUser(ctx, ownerID)
}

// RevokeAPIKey 吊销 Key；admin=false 时只能吊销自己的。
func (s *AuthService) RevokeAPIKey(ctx context.Context, keyID, actorID uint, admin bool) error {
	key, err := s.keys.GetByID(ctx, keyID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrAPIKeyNotFound
		}
		return err
	}
	if !admin && key.UserID != actorID {
		return ErrAPIKeyForbidden
	}
	_, err = s.keys.Revoke(ctx, keyID)
	return err
}
