package service

import (
	"context"

	"github.com/yi-nology/git-ferry-core/model"
)

// Auth 返回身份与会话服务（壳层通过 corebridge.Service 访问）。
func (s *Service) Auth() *AuthService { return s.auth }

// ProjectAdmin 返回项目/用户组/项目授权管理服务（E2）。
func (s *Service) ProjectAdmin() *ProjectService { return s.projectAdmin }

// GetProject 按 ID 取项目（工具层/壳层做归档写冻结检查用）。
func (s *Service) GetProject(ctx context.Context, id uint) (*model.Project, error) {
	return s.projectAdmin.GetProject(ctx, id)
}
