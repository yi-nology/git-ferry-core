package repository

import (
	"context"

	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GroupRepository 用户组与成员仓储。
type GroupRepository struct {
	base[model.Group, uint]
}

func NewGroupRepository(db *gorm.DB) *GroupRepository {
	return &GroupRepository{base: newBase[model.Group, uint](db)}
}

func (r *GroupRepository) Create(ctx context.Context, g *model.Group) error {
	return r.create(ctx, g)
}

func (r *GroupRepository) GetByID(ctx context.Context, id uint) (*model.Group, error) {
	return r.getByID(ctx, id)
}

func (r *GroupRepository) GetByKey(ctx context.Context, key string) (*model.Group, error) {
	return r.getByCondition(ctx, "`key` = ?", key)
}

func (r *GroupRepository) List(ctx context.Context) ([]*model.Group, error) {
	var list []*model.Group
	err := r.db.WithContext(ctx).Order("id ASC").Find(&list).Error
	return list, err
}

func (r *GroupRepository) Update(ctx context.Context, g *model.Group) error {
	return r.update(ctx, g)
}

func (r *GroupRepository) Delete(ctx context.Context, id uint) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("group_id = ?", id).Delete(&model.GroupMember{}).Error; err != nil {
			return err
		}
		if err := tx.Where("subject_type = ? AND subject_id = ?", "group", id).
			Delete(&model.RoleBinding{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Group{}, id).Error
	})
}

func (r *GroupRepository) AddMember(ctx context.Context, groupID, userID uint) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).
		Create(&model.GroupMember{GroupID: groupID, UserID: userID}).Error
}

func (r *GroupRepository) RemoveMember(ctx context.Context, groupID, userID uint) error {
	return r.db.WithContext(ctx).
		Where("group_id = ? AND user_id = ?", groupID, userID).
		Delete(&model.GroupMember{}).Error
}

func (r *GroupRepository) ListMembers(ctx context.Context, groupID uint) ([]uint, error) {
	var ids []uint
	err := r.db.WithContext(ctx).Model(&model.GroupMember{}).
		Where("group_id = ?", groupID).Pluck("user_id", &ids).Error
	return ids, err
}

// GroupIDsForUser 返回用户所属组（授权聚合用）。
func (r *GroupRepository) GroupIDsForUser(ctx context.Context, userID uint) ([]uint, error) {
	var ids []uint
	err := r.db.WithContext(ctx).Model(&model.GroupMember{}).
		Where("user_id = ?", userID).Pluck("group_id", &ids).Error
	return ids, err
}
