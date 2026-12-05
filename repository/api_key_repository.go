package repository

import (
	"context"
	"time"

	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
)

// APIKeyRepository 长期 API Key 仓储。
type APIKeyRepository struct {
	base[model.APIKey, uint]
}

func NewAPIKeyRepository(db *gorm.DB) *APIKeyRepository {
	return &APIKeyRepository{base: newBase[model.APIKey, uint](db)}
}

func (r *APIKeyRepository) Create(ctx context.Context, k *model.APIKey) error {
	return r.create(ctx, k)
}

func (r *APIKeyRepository) GetByID(ctx context.Context, id uint) (*model.APIKey, error) {
	return r.getByID(ctx, id)
}

func (r *APIKeyRepository) GetByHash(ctx context.Context, hash string) (*model.APIKey, error) {
	return r.getByCondition(ctx, "key_hash = ?", hash)
}

func (r *APIKeyRepository) ListByUser(ctx context.Context, userID uint) ([]*model.APIKey, error) {
	var list []*model.APIKey
	err := r.db.WithContext(ctx).Where("user_id = ?", userID).Order("id DESC").Find(&list).Error
	return list, err
}

// ListAll 管理员视图；userID=0 表示全部用户。
func (r *APIKeyRepository) ListAll(ctx context.Context, userID uint) ([]*model.APIKey, error) {
	var list []*model.APIKey
	q := r.db.WithContext(ctx).Order("id DESC")
	if userID != 0 {
		q = q.Where("user_id = ?", userID)
	}
	err := q.Find(&list).Error
	return list, err
}

// Revoke 条件吊销；已吊销返回 false（幂等）。
func (r *APIKeyRepository) Revoke(ctx context.Context, id uint) (bool, error) {
	res := r.db.WithContext(ctx).Model(&model.APIKey{}).
		Where("id = ? AND revoked_at IS NULL", id).
		Update("revoked_at", time.Now().UTC())
	return res.RowsAffected == 1, res.Error
}

func (r *APIKeyRepository) RevokeByUser(ctx context.Context, userID uint) (int64, error) {
	res := r.db.WithContext(ctx).Model(&model.APIKey{}).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Update("revoked_at", time.Now().UTC())
	return res.RowsAffected, res.Error
}

func (r *APIKeyRepository) TouchLastUsed(ctx context.Context, id uint, at time.Time) error {
	return r.db.WithContext(ctx).Model(&model.APIKey{}).Where("id = ?", id).
		Update("last_used_at", at).Error
}
