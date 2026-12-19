package repository

import (
	"context"
	"time"

	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
)

// UserFilter 用户列表过滤。
type UserFilter struct {
	Search string
	Status string
	Offset int
	Limit  int
}

// UserRepository 用户目录仓储。
type UserRepository struct {
	base[model.User, uint]
}

func NewUserRepository(db *gorm.DB) *UserRepository {
	return &UserRepository{base: newBase[model.User, uint](db)}
}

func (r *UserRepository) Create(ctx context.Context, u *model.User) error {
	return r.create(ctx, u)
}

func (r *UserRepository) GetByID(ctx context.Context, id uint) (*model.User, error) {
	return r.getByID(ctx, id)
}

func (r *UserRepository) GetByUsername(ctx context.Context, username string) (*model.User, error) {
	return r.getByCondition(ctx, "username = ?", username)
}

func (r *UserRepository) GetByExternalID(ctx context.Context, externalID string) (*model.User, error) {
	return r.getByCondition(ctx, "external_id = ?", externalID)
}

func (r *UserRepository) Count(ctx context.Context) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&model.User{}).Count(&n).Error
	return n, err
}

func (r *UserRepository) List(ctx context.Context, f UserFilter) ([]*model.User, int64, error) {
	q := r.db.WithContext(ctx).Model(&model.User{})
	if f.Search != "" {
		// 通配符转义 + ESCAPE 子句:旧实现完全未转义(搜 % 全表命中),
		// sqlite 的 LIKE 无缺省转义符,只写 \% 不带 ESCAPE 也是错语义。
		like := "%" + EscapeLikePattern(f.Search) + "%"
		q = q.Where("username LIKE ? ESCAPE '\\' OR display_name LIKE ? ESCAPE '\\' OR email LIKE ? ESCAPE '\\'", like, like, like)
	}
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var list []*model.User
	err := q.Order("id ASC").Offset(f.Offset).Limit(f.Limit).Find(&list).Error
	return list, total, err
}

func (r *UserRepository) Update(ctx context.Context, u *model.User) error {
	return r.update(ctx, u)
}

func (r *UserRepository) UpdateFields(ctx context.Context, id uint, fields map[string]any) error {
	_, err := r.updateFields(ctx, id, fields)
	return err
}

// FindBootstrapAdmin 返回首个 active 的 bootstrap 管理员（环境变量主 Key 映射用）。
func (r *UserRepository) FindBootstrapAdmin(ctx context.Context) (*model.User, error) {
	return r.getByCondition(ctx, "source = ? AND status = ? ORDER BY id ASC",
		model.UserSourceBootstrap, model.UserStatusActive)
}

func (r *UserRepository) TouchLastLogin(ctx context.Context, id uint, at time.Time) error {
	return r.db.WithContext(ctx).Model(&model.User{}).Where("id = ?", id).Update("last_login_at", at).Error
}

// FindBootstrapUser 返回首个 bootstrap 用户（含 disabled；调用方判状态）。
func (r *UserRepository) FindBootstrapUser(ctx context.Context) (*model.User, error) {
	return r.getByCondition(ctx, "source = ? ORDER BY id ASC", model.UserSourceBootstrap)
}
