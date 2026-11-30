package repository

import (
	"context"
	"time"

	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DistributionGroupRepository 分发组存储(见 model.DistributionGroup)。
type DistributionGroupRepository struct {
	base[model.DistributionGroup, uint]
}

func NewDistributionGroupRepository(db *gorm.DB) *DistributionGroupRepository {
	return &DistributionGroupRepository{base: newBase[model.DistributionGroup, uint](db)}
}

// Create 创建组(name 唯一,OnConflict 兜底并发)。
func (d *DistributionGroupRepository) Create(ctx context.Context, g *model.DistributionGroup) error {
	return d.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(g).Error
}

// FindByID / FindByName / List 常规读取面。
func (d *DistributionGroupRepository) FindByID(ctx context.Context, id uint) (*model.DistributionGroup, error) {
	var g model.DistributionGroup
	if err := d.db.WithContext(ctx).First(&g, id).Error; err != nil {
		return nil, err
	}
	return &g, nil
}

func (d *DistributionGroupRepository) FindByName(ctx context.Context, name string) (*model.DistributionGroup, error) {
	var g model.DistributionGroup
	if err := d.db.WithContext(ctx).Where("name = ?", name).First(&g).Error; err != nil {
		return nil, err
	}
	return &g, nil
}

func (d *DistributionGroupRepository) List(ctx context.Context) ([]model.DistributionGroup, error) {
	var rows []model.DistributionGroup
	err := d.db.WithContext(ctx).Order("id").Find(&rows).Error
	return rows, err
}

// Update 组级配置(不含 Targets —— 目标变更走 ChangeTargets)。
func (d *DistributionGroupRepository) Update(ctx context.Context, g *model.DistributionGroup) error {
	return d.db.WithContext(ctx).Model(&model.DistributionGroup{}).
		Where("id = ?", g.ID).
		Updates(map[string]any{
			"description":   g.Description,
			"source_branch": g.SourceBranch,
			"target_branch": g.TargetBranch,
			"sync_mode":     g.SyncMode,
			"cron":          g.Cron,
			"targets_json":  g.TargetsJSON,
			"updated_at":    time.Now(),
		}).Error
}

// Delete 删除组(成员任务由调用方解绑,不级联删任务)。
func (d *DistributionGroupRepository) Delete(ctx context.Context, id uint) error {
	return d.db.WithContext(ctx).Where("id = ?", id).Delete(&model.DistributionGroup{}).Error
}

// ListTasksByGroup 组内成员任务(聚合视图的事实源)。
func (d *DistributionGroupRepository) ListTasksByGroup(ctx context.Context, groupID uint) ([]model.SyncTask, error) {
	var rows []model.SyncTask
	err := d.db.WithContext(ctx).
		Where("distribution_group_id = ?", groupID).
		Order("id").Find(&rows).Error
	return rows, err
}

// UnbindGroup 解绑全部成员任务(组删除;返回解绑数)。
func (d *DistributionGroupRepository) UnbindGroup(ctx context.Context, groupID uint) (int64, error) {
	res := d.db.WithContext(ctx).Model(&model.SyncTask{}).
		Where("distribution_group_id = ?", groupID).
		Update("distribution_group_id", 0)
	return res.RowsAffected, res.Error
}

// CountRecentRunsByTasks 组内成员的最近运行统计(单查询聚合,防 N+1)。
func (d *DistributionGroupRepository) CountRecentRunsByTasks(ctx context.Context, taskKeys []string) (int64, error) {
	if len(taskKeys) == 0 {
		return 0, nil
	}
	var n int64
	err := d.db.WithContext(ctx).Table("sync_runs").
		Where("task_key IN ?", taskKeys).Count(&n).Error
	return n, err
}
