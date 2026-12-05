package model

import "time"

// ===== 项目作用域与用户组（企业化 E2） =====

const (
	TableProjects     = "projects"
	TableGroups       = "groups"
	TableGroupMembers = "group_members"
)

// DefaultProjectID 默认项目 ID；迁移保证该行存在，创建资源未指定项目时归入。
const DefaultProjectID uint = 1

// DefaultProjectKey 默认项目 key（不可改）。
const DefaultProjectKey = "default"

// 项目状态。
const (
	ProjectStatusActive   = "active"
	ProjectStatusArchived = "archived"
)

// Project 资源归属边界。
type Project struct {
	ID          uint      `json:"id" gorm:"primaryKey"`
	Key         string    `json:"key" gorm:"size:64;uniqueIndex;not null"`
	Name        string    `json:"name" gorm:"size:128;not null"`
	Description string    `json:"description" gorm:"type:text"`
	Status      string    `json:"status" gorm:"size:16;not null;default:'active';index"`
	CreatedBy   uint      `json:"created_by" gorm:"not null;default:0"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (Project) TableName() string { return TableProjects }

// Group 用户组：授权主体（成员继承组绑定）。
type Group struct {
	ID          uint      `json:"id" gorm:"primaryKey"`
	Key         string    `json:"key" gorm:"size:64;uniqueIndex;not null"`
	Name        string    `json:"name" gorm:"size:128;not null"`
	Description string    `json:"description" gorm:"type:text"`
	CreatedBy   uint      `json:"created_by" gorm:"not null;default:0"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (Group) TableName() string { return TableGroups }

// GroupMember 组成员。
type GroupMember struct {
	ID        uint      `json:"id" gorm:"primaryKey"`
	GroupID   uint      `json:"group_id" gorm:"not null;uniqueIndex:idx_group_member"`
	UserID    uint      `json:"user_id" gorm:"not null;uniqueIndex:idx_group_member;index"`
	CreatedAt time.Time `json:"created_at"`
}

func (GroupMember) TableName() string { return TableGroupMembers }
