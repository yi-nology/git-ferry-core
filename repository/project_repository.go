package repository

import (
	"context"

	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
)

// ProjectRepository 项目仓储。
type ProjectRepository struct {
	base[model.Project, uint]
}

func NewProjectRepository(db *gorm.DB) *ProjectRepository {
	return &ProjectRepository{base: newBase[model.Project, uint](db)}
}

func (r *ProjectRepository) Create(ctx context.Context, p *model.Project) error {
	return r.create(ctx, p)
}

func (r *ProjectRepository) GetByID(ctx context.Context, id uint) (*model.Project, error) {
	return r.getByID(ctx, id)
}

func (r *ProjectRepository) GetByKey(ctx context.Context, key string) (*model.Project, error) {
	return r.getByCondition(ctx, "`key` = ?", key)
}

func (r *ProjectRepository) List(ctx context.Context) ([]*model.Project, error) {
	var list []*model.Project
	err := r.db.WithContext(ctx).Order("id ASC").Find(&list).Error
	return list, err
}

func (r *ProjectRepository) Update(ctx context.Context, p *model.Project) error {
	return r.update(ctx, p)
}
