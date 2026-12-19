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

// GetGlobalByUsers 批量取一批用户的全局角色绑定（一条 IN 查询）。
// 用户列表页逐人 GetGlobal 是 N+1（上限 200、默认 50,每行 1-2 条查询）。
func (r *RoleBindingRepository) GetGlobalByUsers(ctx context.Context, userIDs []uint) ([]*model.RoleBinding, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}
	var out []*model.RoleBinding
	err := r.db.WithContext(ctx).
		Where("subject_type = ? AND project_id = 0 AND subject_id IN ?", "user", userIDs).
		Find(&out).Error
	return out, err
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

// ListForUserAndGroups 返回用户直接绑定 + 所属组的绑定（项目授权聚合）。
func (r *RoleBindingRepository) ListForUserAndGroups(ctx context.Context, userID uint, groupIDs []uint) ([]*model.RoleBinding, error) {
	var list []*model.RoleBinding
	q := r.db.WithContext(ctx).Where("(subject_type = ? AND subject_id = ?)", "user", userID)
	if len(groupIDs) > 0 {
		q = q.Or("(subject_type = ? AND subject_id IN ?)", "group", groupIDs)
	}
	err := q.Find(&list).Error
	return list, err
}

// ListByProject 返回某项目的全部授权（管理员视图）。
func (r *RoleBindingRepository) ListByProject(ctx context.Context, projectID uint) ([]*model.RoleBinding, error) {
	var list []*model.RoleBinding
	err := r.db.WithContext(ctx).Where("project_id = ?", projectID).Order("id ASC").Find(&list).Error
	return list, err
}

// Delete 删除一条授权。
func (r *RoleBindingRepository) Delete(ctx context.Context, id uint) (bool, error) {
	res := r.db.WithContext(ctx).Delete(&model.RoleBinding{}, id)
	return res.RowsAffected == 1, res.Error
}
