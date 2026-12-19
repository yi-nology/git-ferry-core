package service

import (
	"context"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"
)

const authJanitorInterval = 24 * time.Hour
const authSessionRetention = 7 * 24 * time.Hour
const authThrottleRetention = 24 * time.Hour

// startAuthJanitor 随 Service 生命周期清理过期/已吊销会话。
func (s *Service) startAuthJanitor(ctx context.Context) {
	if s.auth == nil {
		return
	}
	s.wg.Add(1)
	// GoSafe 与 Service 其余后台 goroutine 同口径:panic 走统一 recover+告警面,
	// 不再裸跑击穿进程。
	async.GoSafe(func() {
		defer s.wg.Done()
		ticker := time.NewTicker(authJanitorInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if n, err := s.auth.CleanupExpiredSessions(ctx, authSessionRetention); err != nil {
					logx.Warn("auth session janitor failed", "error", err)
				} else if n > 0 {
					logx.Info("auth session janitor removed sessions", "count", n)
				}
				if n, err := s.auth.CleanupLoginThrottles(ctx, authThrottleRetention); err != nil {
					logx.Warn("login throttle janitor failed", "error", err)
				} else if n > 0 {
					logx.Info("login throttle janitor removed rows", "count", n)
				}
			}
		}
	})
}
