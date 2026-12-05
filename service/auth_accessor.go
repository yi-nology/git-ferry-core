package service

// Auth 返回身份与会话服务（壳层通过 corebridge.Service 访问）。
func (s *Service) Auth() *AuthService { return s.auth }

// ProjectAdmin 返回项目/用户组/项目授权管理服务（E2）。
func (s *Service) ProjectAdmin() *ProjectService { return s.projectAdmin }
