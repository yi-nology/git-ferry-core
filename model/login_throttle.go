package model

import "time"

// 登录限流作用域。
const (
	// LoginThrottleScopeIP 单 IP 分钟窗口(失败计数,跨副本共享)。
	LoginThrottleScopeIP = "ip"
	// LoginThrottleScopeUserIP username|ip 维度的失败计数与指数退避。
	LoginThrottleScopeUserIP = "user_ip"
	// LoginThrottleScopeUser 仅 username 维度的失败计数与指数退避。
	//
	// 为什么要有它(P2b,2026-12-20 安全深扫):user_ip 的键含 IP,而 IP 可被
	// X-Forwarded-For 伪造(未配可信代理时 hertz 默认信任 0.0.0.0/0)——
	// 攻击者每次尝试换一个 XFF 即重置计数,在线爆破没有有效约束。仅
	// username 维度不受 IP 轮换影响;对已知用户名的爆破在用户名维度就被
	// 指数退避拦住。误伤面:同一用户名在不同来源的正常登录共享同一退避
	// 状态——可接受(封禁窗口秒级封顶 60s)。
	LoginThrottleScopeUser = "user"
)

// LoginThrottle 跨副本共享的登录限流状态(替代壳层进程内 map)。
//
// 为什么放 DB:多副本部署时进程内限流可被攻击者按副本分摊绕过;DB 是
// 所有副本已有的一致性存储,不需要额外引入 Redis。QPS 量级是登录尝试,
// 写放大可接受;热路径只在失败时写。
//
// KeyHash 存 SHA256(小写 username|ip 或 ip),不落明文用户名/IP(隐私面);
// (Scope, KeyHash) 唯一索引保证 upsert 单行。
type LoginThrottle struct {
	ID uint `json:"id" gorm:"primaryKey"`
	// Scope ∈ LoginThrottleScope*。
	Scope string `json:"scope" gorm:"size:16;not null;uniqueIndex:uk_login_throttles_scope_key,priority:1"`
	// KeyHash SHA256(scope 对应键)。
	KeyHash string `json:"keyHash" gorm:"size:64;not null;uniqueIndex:uk_login_throttles_scope_key,priority:2"`
	// Count 当前窗口内失败次数。
	Count int `json:"count" gorm:"not null;default:0"`
	// WindowStart 当前计数窗口起点(IP 窗口 1 分钟,user_ip 窗口按策略)。
	WindowStart time.Time `json:"windowStart" gorm:"not null"`
	// BlockedUntil 指数退避截止(NULL=未封禁)。
	BlockedUntil *time.Time `json:"blockedUntil"`
	UpdatedAt    time.Time  `json:"updatedAt" gorm:"index"`
}

func (LoginThrottle) TableName() string { return TableLoginThrottles }
