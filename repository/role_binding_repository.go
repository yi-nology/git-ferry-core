package repository

import (
	"context"

	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RoleBindingRepository 角色绑定仓储。
type RoleBindingRepository struct {
	base[model.RoleBinding, uint]
}

func NewRoleBindingRepository(db *gorm.DB) *RoleBindingRepository {
	return &RoleBindingRepository{base: newBase[model.RoleBinding, uint](db)}
}

// Upsert 按 (subject_type, subject_id, project_id) 幂等写角色。
func (r *RoleBindingRepository) Upsert(ctx context.Context, b *model.RoleBinding) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "subject_type"}, {Name: "subject_id"}, {Name: "project_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"role"}),
	}).Create(b).Error
}

func (r *RoleBindingRepository) GetGlobal(ctx context.Context, userID uint) (*model.RoleBinding, error) {
	return r.getByCondition(ctx, "subject_type = ? AND subject_id = ? AND project_id = 0", "user", userID)
}

// CountActiveAdmins 统计 active 用户中全局 admin 的数量（最后管理员保护）。
func (r *RoleBindingRepository) CountActiveAdmins(ctx context.Context) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).
		Table(model.TableUsers+" AS u").
		Joins("JOIN "+model.TableRoleBindings+" AS rb ON rb.subject_id = u.id AND rb.subject_type = 'user' AND rb.project_id = 0").
		Where("u.status = ? AND rb.role = ?", model.UserStatusActive, model.RoleAdmin).
		Count(&n).Error
	return n, err
}
