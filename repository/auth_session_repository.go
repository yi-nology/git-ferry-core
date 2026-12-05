package repository

import (
	"context"
	"time"

	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
)

// AuthSessionRepository 服务端会话仓储。
type AuthSessionRepository struct {
	base[model.AuthSession, uint]
}

func NewAuthSessionRepository(db *gorm.DB) *AuthSessionRepository {
	return &AuthSessionRepository{base: newBase[model.AuthSession, uint](db)}
}

func (r *AuthSessionRepository) Create(ctx context.Context, s *model.AuthSession) error {
	return r.create(ctx, s)
}

func (r *AuthSessionRepository) GetByID(ctx context.Context, id uint) (*model.AuthSession, error) {
	return r.getByID(ctx, id)
}

func (r *AuthSessionRepository) GetByTokenHash(ctx context.Context, hash string) (*model.AuthSession, error) {
	return r.getByCondition(ctx, "token_hash = ?", hash)
}

func (r *AuthSessionRepository) Touch(ctx context.Context, id uint, lastSeen, expiresAt time.Time) error {
	return r.db.WithContext(ctx).Model(&model.AuthSession{}).Where("id = ?", id).
		Updates(map[string]any{"last_seen_at": lastSeen, "expires_at": expiresAt}).Error
}

// Revoke 条件吊销；已吊销返回 false（幂等）。
func (r *AuthSessionRepository) Revoke(ctx context.Context, id uint) (bool, error) {
	res := r.db.WithContext(ctx).Model(&model.AuthSession{}).
		Where("id = ? AND revoked_at IS NULL", id).
		Update("revoked_at", time.Now().UTC())
	return res.RowsAffected == 1, res.Error
}

func (r *AuthSessionRepository) RevokeByUser(ctx context.Context, userID, exceptID uint) (int64, error) {
	q := r.db.WithContext(ctx).Model(&model.AuthSession{}).
		Where("user_id = ? AND revoked_at IS NULL", userID)
	if exceptID != 0 {
		q = q.Where("id <> ?", exceptID)
	}
	res := q.Update("revoked_at", time.Now().UTC())
	return res.RowsAffected, res.Error
}

func (r *AuthSessionRepository) ListByUser(ctx context.Context, userID uint) ([]*model.AuthSession, error) {
	var list []*model.AuthSession
	err := r.db.WithContext(ctx).Where("user_id = ?", userID).
		Order("last_seen_at DESC").Find(&list).Error
	return list, err
}

// DeleteExpired 清理过期或已吊销超过宽限期的会话。
func (r *AuthSessionRepository) DeleteExpired(ctx context.Context, before time.Time) (int64, error) {
	res := r.db.WithContext(ctx).
		Where("expires_at < ? OR (revoked_at IS NOT NULL AND revoked_at < ?)", before, before).
		Delete(&model.AuthSession{})
	return res.RowsAffected, res.Error
}
