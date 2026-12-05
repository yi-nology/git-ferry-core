package service

// Auth 返回身份与会话服务（壳层通过 corebridge.Service 访问）。
func (s *Service) Auth() *AuthService { return s.auth }
