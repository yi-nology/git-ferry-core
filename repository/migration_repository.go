package repository

import (
	"context"

	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
)

type MigrationCampaignRepository struct {
	base[model.MigrationCampaign, uint]
}

func NewMigrationCampaignRepository(db *gorm.DB) *MigrationCampaignRepository {
	return &MigrationCampaignRepository{base: newBase[model.MigrationCampaign, uint](db)}
}

func (r *MigrationCampaignRepository) Create(ctx context.Context, c *model.MigrationCampaign) error {
	return r.create(ctx, c)
}
func (r *MigrationCampaignRepository) Get(ctx context.Context, id uint) (*model.MigrationCampaign, error) {
	return r.getByID(ctx, id)
}
func (r *MigrationCampaignRepository) FindByKey(ctx context.Context, key string) (*model.MigrationCampaign, error) {
	return r.getByCondition(ctx, "`key` = ?", key)
}
func (r *MigrationCampaignRepository) Update(ctx context.Context, c *model.MigrationCampaign) error {
	return r.update(ctx, c)
}
func (r *MigrationCampaignRepository) UpdateFields(ctx context.Context, id uint, fields map[string]any) error {
	_, err := r.updateFields(ctx, id, fields)
	return err
}
func (r *MigrationCampaignRepository) List(ctx context.Context, projectID uint, offset, limit int) ([]*model.MigrationCampaign, int64, error) {
	page := DefaultPagination(offset, limit)
	q := r.db.WithContext(ctx).Model(&model.MigrationCampaign{})
	if projectID > 0 {
		q = q.Where("project_id = ?", projectID)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []*model.MigrationCampaign
	if err := q.Order("id DESC").Offset(page.Offset).Limit(page.Limit).Find(&out).Error; err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

type MigrationRepoRepository struct {
	base[model.MigrationRepo, uint]
}

func NewMigrationRepoRepository(db *gorm.DB) *MigrationRepoRepository {
	return &MigrationRepoRepository{base: newBase[model.MigrationRepo, uint](db)}
}

func (r *MigrationRepoRepository) Create(ctx context.Context, m *model.MigrationRepo) error {
	return r.create(ctx, m)
}
func (r *MigrationRepoRepository) Get(ctx context.Context, id uint) (*model.MigrationRepo, error) {
	return r.getByID(ctx, id)
}
func (r *MigrationRepoRepository) FindByCampaignAndSource(ctx context.Context, campaignID uint, sourceRepoKey string) (*model.MigrationRepo, error) {
	return r.getByCondition(ctx, "campaign_id = ? AND source_repo_key = ?", campaignID, sourceRepoKey)
}
func (r *MigrationRepoRepository) ListByCampaign(ctx context.Context, campaignID uint) ([]*model.MigrationRepo, error) {
	var out []*model.MigrationRepo
	err := r.db.WithContext(ctx).Where("campaign_id = ?", campaignID).Order("id ASC").Find(&out).Error
	return out, err
}
func (r *MigrationRepoRepository) UpdateFields(ctx context.Context, id uint, fields map[string]any) error {
	_, err := r.updateFields(ctx, id, fields)
	return err
}

type MigrationRunRepository struct {
	base[model.MigrationRun, uint]
}

func NewMigrationRunRepository(db *gorm.DB) *MigrationRunRepository {
	return &MigrationRunRepository{base: newBase[model.MigrationRun, uint](db)}
}

func (r *MigrationRunRepository) Create(ctx context.Context, run *model.MigrationRun) error {
	return r.create(ctx, run)
}
func (r *MigrationRunRepository) Update(ctx context.Context, run *model.MigrationRun) error {
	return r.update(ctx, run)
}
func (r *MigrationRunRepository) ListByCampaign(ctx context.Context, campaignID, repoID uint, offset, limit int) ([]*model.MigrationRun, int64, error) {
	page := DefaultPagination(offset, limit)
	q := r.db.WithContext(ctx).Model(&model.MigrationRun{}).Where("campaign_id = ?", campaignID)
	if repoID > 0 {
		q = q.Where("repo_id = ?", repoID)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []*model.MigrationRun
	if err := q.Order("id DESC").Offset(page.Offset).Limit(page.Limit).Find(&out).Error; err != nil {
		return nil, 0, err
	}
	return out, total, nil
}
