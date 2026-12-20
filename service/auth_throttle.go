package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yi-nology/git-ferry-core/model"
)

// LoginThrottlePolicy 登录限流的策略参数(壳层运行时配置注入)。
// 零值字段走默认(与壳层默认一致:5 次失败 / 15 分钟窗口 / 30 次失败每分钟每 IP)。
type LoginThrottlePolicy struct {
	MaxFailures int
	Window      time.Duration
	IPPerMinute int
}

func (p LoginThrottlePolicy) normalized() LoginThrottlePolicy {
	if p.MaxFailures <= 0 {
		p.MaxFailures = 5
	}
	if p.Window <= 0 {
		p.Window = 15 * time.Minute
	}
	if p.IPPerMinute <= 0 {
		p.IPPerMinute = 30
	}
	return p
}

// LoginThrottleResult 限流判定结果。
type LoginThrottleResult struct {
	// Allowed false = 拒绝本次登录尝试。
	Allowed bool
	// RetryAfter > 0 时建议回填 Retry-After(封禁剩余时间或 IP 窗口剩余)。
	RetryAfter time.Duration
}

const loginThrottleIPWindow = time.Minute

// loginThrottleKey SHA256(小写化后按 | 连接)。不落明文用户名/IP。
func loginThrottleKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.Join(parts, "|"))))
	return hex.EncodeToString(sum[:])
}

// throttleLockingReads 只有 MySQL 支持 SELECT ... FOR UPDATE;sqlite 单写者
// 天然串行(登录尝试并发度低,竞态最多少记一次失败,不影响安全语义)。
func (s *AuthService) throttleLockingReads() bool {
	if s.db == nil {
		return false
	}
	dialector := s.db.Dialector
	return dialector != nil && dialector.Name() == "mysql"
}

func (s *AuthService) throttleNow() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// LoginAllowed 跨副本检查:IP 分钟失败窗口 + username|ip 指数退避。
//
// 读路径不写库(与进程内实现口径一致:窗口计数只在失败时递增);判定语义:
//   - 该 IP 当前分钟窗口失败数 ≥ IPPerMinute ⇒ 拒绝,RetryAfter=窗口剩余;
//   - username|ip 处于指数退避封禁中 ⇒ 拒绝,RetryAfter=封禁剩余。
func (s *AuthService) LoginAllowed(ctx context.Context, username, ip string, p LoginThrottlePolicy) (LoginThrottleResult, error) {
	p = p.normalized()
	now := s.throttleNow()

	var ipRow model.LoginThrottle
	ipRes := s.db.WithContext(ctx).
		Where("scope = ? AND key_hash = ?", model.LoginThrottleScopeIP, loginThrottleKey(ip)).
		Limit(1).Find(&ipRow)
	if ipRes.Error != nil {
		return LoginThrottleResult{}, ipRes.Error
	}
	if ipRes.RowsAffected > 0 && now.Sub(ipRow.WindowStart) < loginThrottleIPWindow && ipRow.Count >= p.IPPerMinute {
		res := LoginThrottleResult{Allowed: false}
		if remain := loginThrottleIPWindow - now.Sub(ipRow.WindowStart); remain > 0 {
			res.RetryAfter = remain
		}
		return res, nil
	}

	var userRow model.LoginThrottle
	userRes := s.db.WithContext(ctx).
		Where("scope = ? AND key_hash = ?", model.LoginThrottleScopeUserIP, loginThrottleKey(username, ip)).
		Limit(1).Find(&userRow)
	if userRes.Error != nil {
		return LoginThrottleResult{}, userRes.Error
	}
	if userRes.RowsAffected > 0 && userRow.BlockedUntil != nil && now.Before(*userRow.BlockedUntil) {
		return LoginThrottleResult{Allowed: false, RetryAfter: userRow.BlockedUntil.Sub(now)}, nil
	}
	// 仅用户名维度(P2b):IP 可被 XFF 伪造,该维度不受轮换影响。
	var userOnlyRow model.LoginThrottle
	userOnlyRes := s.db.WithContext(ctx).
		Where("scope = ? AND key_hash = ?", model.LoginThrottleScopeUser, loginThrottleKey(username)).
		Limit(1).Find(&userOnlyRow)
	if userOnlyRes.Error != nil {
		return LoginThrottleResult{}, userOnlyRes.Error
	}
	if userOnlyRes.RowsAffected > 0 && userOnlyRow.BlockedUntil != nil && now.Before(*userOnlyRow.BlockedUntil) {
		return LoginThrottleResult{Allowed: false, RetryAfter: userOnlyRow.BlockedUntil.Sub(now)}, nil
	}
	return LoginThrottleResult{Allowed: true}, nil
}

// LoginFailed 记一次失败(跨副本):IP 窗口计数 +1;username|ip 与 username
// 计数 +1,达到阈值后指数退避(1s→2s→…→60s),与壳层原进程内语义一致。
// user 维度(P2b):IP 可被 XFF 伪造,仅用户名的退避不受 IP 轮换影响——
// 对已知用户名的爆破在用户名维度就被拦住。
func (s *AuthService) LoginFailed(ctx context.Context, username, ip string, p LoginThrottlePolicy) error {
	p = p.normalized()
	now := s.throttleNow()
	backoff := func(row *model.LoginThrottle) {
		if now.Sub(row.WindowStart) >= p.Window {
			row.Count = 0
			row.WindowStart = now
			row.BlockedUntil = nil
		}
		row.Count++
		if row.Count >= p.MaxFailures {
			n := row.Count - p.MaxFailures
			if n > 6 {
				n = 6
			}
			d := time.Duration(1<<uint(n)) * time.Second
			if d > time.Minute {
				d = time.Minute
			}
			until := now.Add(d)
			row.BlockedUntil = &until
		}
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.bumpLoginThrottle(tx, model.LoginThrottleScopeIP, loginThrottleKey(ip), now,
			func(row *model.LoginThrottle) {
				if now.Sub(row.WindowStart) >= loginThrottleIPWindow {
					row.Count = 0
					row.WindowStart = now
				}
				row.Count++
			}); err != nil {
			return err
		}
		if err := s.bumpLoginThrottle(tx, model.LoginThrottleScopeUserIP, loginThrottleKey(username, ip), now, backoff); err != nil {
			return err
		}
		return s.bumpLoginThrottle(tx, model.LoginThrottleScopeUser, loginThrottleKey(username), now, backoff)
	})
}

// LoginSucceeded 清零该 username|ip 与 username 的失败/封禁状态(IP 窗口
// 计数保留,与进程内实现一致)。
func (s *AuthService) LoginSucceeded(ctx context.Context, username, ip string) error {
	return s.db.WithContext(ctx).
		Where("scope IN ? AND key_hash IN ?",
			[]string{model.LoginThrottleScopeUserIP, model.LoginThrottleScopeUser},
			[]string{loginThrottleKey(username, ip), loginThrottleKey(username)}).
		Delete(&model.LoginThrottle{}).Error
}

// CleanupLoginThrottles 清理长期未更新的限流行(防随机 username/IP 撑大表)。
func (s *AuthService) CleanupLoginThrottles(ctx context.Context, retention time.Duration) (int64, error) {
	if retention <= 0 {
		retention = 24 * time.Hour
	}
	cutoff := s.throttleNow().Add(-retention)
	res := s.db.WithContext(ctx).
		Where("updated_at < ?", cutoff).
		Delete(&model.LoginThrottle{})
	return res.RowsAffected, res.Error
}

// bumpLoginThrottle 行级 upsert + 锁:先 OnConflict DoNothing 占行(并发安全),
// 再锁定读当前值、应用变更、写回。MySQL 用 FOR UPDATE 串行化同键并发失败;
// sqlite 单写者由事务串行化。
func (s *AuthService) bumpLoginThrottle(tx *gorm.DB, scope, key string, now time.Time, mutate func(*model.LoginThrottle)) error {
	seed := model.LoginThrottle{
		Scope: scope, KeyHash: key, WindowStart: now, UpdatedAt: now,
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
		return err
	}
	q := tx.Where("scope = ? AND key_hash = ?", scope, key)
	if s.throttleLockingReads() {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var row model.LoginThrottle
	if err := q.First(&row).Error; err != nil {
		return err
	}
	mutate(&row)
	row.UpdatedAt = now
	return tx.Model(&model.LoginThrottle{}).Where("id = ?", row.ID).Updates(map[string]any{
		"count":         row.Count,
		"window_start":  row.WindowStart,
		"blocked_until": row.BlockedUntil,
		"updated_at":    now,
	}).Error
}
