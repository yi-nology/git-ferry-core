package model

import "time"

// ===== 身份与会话（企业化 E1） =====
//
// 这四张表由 core 持有（core 是唯一数据库与迁移机制的所有者）；
// 壳层只负责认证传输（Cookie/CSRF/OIDC Bearer），不直接读写这些表。
// 表名常量统一在 constants.go（TableUsers/TableRoleBindings/TableAuthSessions/TableAPIKeys）。

// 用户状态。
const (
	UserStatusActive   = "active"
	UserStatusDisabled = "disabled"
)

// 用户来源。
const (
	UserSourceLocal     = "local"
	UserSourceOIDC      = "oidc"
	UserSourceBootstrap = "bootstrap"
	UserSourceExternal  = "external"
)

// 角色（E1 全局三角色；E2 由 role_bindings.project_id 扩展作用域）。
const (
	RoleAdmin    = "admin"
	RoleOperator = "operator"
	RoleReadonly = "readonly"
)

// RoleRank 角色强度；未知角色返回 0。
func RoleRank(role string) int {
	switch role {
	case RoleAdmin:
		return 3
	case RoleOperator:
		return 2
	case RoleReadonly:
		return 1
	default:
		return 0
	}
}

// ClampRole 把 role 钳制到不高于 max；非法 role 回落 readonly。
func ClampRole(role, max string) string {
	if RoleRank(role) == 0 {
		return RoleReadonly
	}
	if RoleRank(role) > RoleRank(max) {
		return max
	}
	return role
}

// User 本地/OIDC 用户。
type User struct {
	ID                 uint       `json:"id" gorm:"primaryKey"`
	Username           string     `json:"username" gorm:"size:64;uniqueIndex;not null"`
	DisplayName        string     `json:"display_name" gorm:"size:128;not null;default:''"`
	Email              string     `json:"email" gorm:"size:255;not null;default:'';index"`
	Source             string     `json:"source" gorm:"size:16;not null;default:'local';index"`
	ExternalID         *string    `json:"-" gorm:"size:255;uniqueIndex"`
	PasswordHash       string     `json:"-" gorm:"size:255;not null;default:''"`
	MustChangePassword bool       `json:"must_change_password" gorm:"not null;default:false"`
	Status             string     `json:"status" gorm:"size:16;not null;default:'active';index"`
	LastLoginAt        *time.Time `json:"last_login_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

func (User) TableName() string { return TableUsers }

// RoleBinding 主体×项目×角色。E1 只有 user×0（全局）；E2 启用 group 与 project>0。
type RoleBinding struct {
	ID          uint      `json:"id" gorm:"primaryKey"`
	SubjectType string    `json:"subject_type" gorm:"size:16;not null;uniqueIndex:idx_role_subject_project"`
	SubjectID   uint      `json:"subject_id" gorm:"not null;uniqueIndex:idx_role_subject_project"`
	Role        string    `json:"role" gorm:"size:16;not null"`
	ProjectID   uint      `json:"project_id" gorm:"not null;default:0;index;uniqueIndex:idx_role_subject_project"`
	CreatedBy   uint      `json:"created_by" gorm:"not null;default:0"`
	CreatedAt   time.Time `json:"created_at"`
}

func (RoleBinding) TableName() string { return TableRoleBindings }

// AuthSession 服务端会话；只存 token 的 SHA-256。
type AuthSession struct {
	ID         uint       `json:"id" gorm:"primaryKey"`
	TokenHash  string     `json:"-" gorm:"size:64;uniqueIndex;not null"`
	UserID     uint       `json:"user_id" gorm:"not null;index"`
	CreatedAt  time.Time  `json:"created_at"`
	LastSeenAt time.Time  `json:"last_seen_at"`
	ExpiresAt  time.Time  `json:"expires_at" gorm:"index"`
	RevokedAt  *time.Time `json:"revoked_at"`
	IP         string     `json:"ip" gorm:"size:64"`
	UserAgent  string     `json:"user_agent" gorm:"size:512"`
}

func (AuthSession) TableName() string { return TableAuthSessions }

// APIKey 归属某个用户的长期凭据；只存 SHA-256，明文只在创建/重置时出现一次。
type APIKey struct {
	ID         uint       `json:"id" gorm:"primaryKey"`
	Name       string     `json:"name" gorm:"size:100;not null"`
	KeyHash    string     `json:"-" gorm:"size:64;uniqueIndex;not null"`
	Prefix     string     `json:"prefix" gorm:"size:16;not null"`
	UserID     uint       `json:"user_id" gorm:"not null;index"`
	Role       string     `json:"role" gorm:"size:16;not null;default:''"`
	ExpiresAt  *time.Time `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
	CreatedBy  uint       `json:"created_by" gorm:"not null;default:0"`
	CreatedAt  time.Time  `json:"created_at"`
}

func (APIKey) TableName() string { return TableAPIKeys }
