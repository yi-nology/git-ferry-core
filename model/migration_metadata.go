package model

import (
	"strings"
	"time"

	"github.com/oekit/pkg/errors"
)

// 搬迁元数据类型(M2 元数据双写)。
const (
	MigrationMetadataLabel           = "label"
	MigrationMetadataMilestone       = "milestone"
	MigrationMetadataIssue           = "issue"
	MigrationMetadataIssueComment    = "issue_comment"
	MigrationMetadataPullRequest     = "pull_request"
	MigrationMetadataCRComment       = "cr_comment"
	MigrationMetadataRelease         = "release"
	MigrationMetadataWikiPage        = "wiki_page"
	MigrationMetadataProtectedBranch = "protected_branch"
	MigrationMetadataMember          = "member"
	MigrationMetadataSetting         = "setting"
)

// migrationMetadataTypes 支持的元数据类型(唯一事实源,顺序即展示/校验顺序)。
var migrationMetadataTypes = []string{
	MigrationMetadataLabel,
	MigrationMetadataMilestone,
	MigrationMetadataIssue,
	MigrationMetadataIssueComment,
	MigrationMetadataPullRequest,
	MigrationMetadataCRComment,
	MigrationMetadataRelease,
	MigrationMetadataWikiPage,
	MigrationMetadataProtectedBranch,
	MigrationMetadataMember,
	MigrationMetadataSetting,
}

// SupportedMigrationMetadataTypes 返回支持的元数据类型(副本,调用方修改不污染包内常量)。
func SupportedMigrationMetadataTypes() []string {
	out := make([]string, len(migrationMetadataTypes))
	copy(out, migrationMetadataTypes)
	return out
}

// ValidateMigrationMetadataTypes 校验元数据类型列表:
//   - 空列表合法(M1 纯 Git 双写语义);
//   - 非法类型报错;
//   - 依赖缺失报错:issue_comment 需要 issue;cr_comment 需要 pull_request。
//
// 返回普通 error(非哨兵),由 service 转成迁移参数校验错误(migrationInvalid)。
func ValidateMigrationMetadataTypes(types []string) error {
	for _, t := range types {
		known := false
		for _, s := range migrationMetadataTypes {
			if t == s {
				known = true
				break
			}
		}
		if !known {
			return errors.New("unsupported migration metadata type: " + strings.TrimSpace(t) +
				" (supported: " + strings.Join(migrationMetadataTypes, ", ") + ")")
		}
	}
	if HasMigrationMetadataType(types, MigrationMetadataIssueComment) &&
		!HasMigrationMetadataType(types, MigrationMetadataIssue) {
		return errors.New("migration metadata type issue_comment requires issue")
	}
	if HasMigrationMetadataType(types, MigrationMetadataCRComment) &&
		!HasMigrationMetadataType(types, MigrationMetadataPullRequest) {
		return errors.New("migration metadata type cr_comment requires pull_request")
	}
	return nil
}

// HasMigrationMetadataType 判断类型列表是否包含指定类型。
func HasMigrationMetadataType(types []string, t string) bool {
	for _, v := range types {
		if v == t {
			return true
		}
	}
	return false
}

// MigrationWaiver 元数据对齐/奇偶校验的豁免项(表 migration_waivers)。
//
// 唯一键 (repo_id, category, key):同一仓库同一类检查对象只有一条有效豁免;
// 重复登记按 (repo_id, category, key) upsert,更新 reason/waived_by。
type MigrationWaiver struct {
	ID         uint      `json:"id" gorm:"primaryKey"`
	CampaignID uint      `json:"campaign_id" gorm:"not null;default:0;index"`
	RepoID     uint      `json:"repo_id" gorm:"not null;uniqueIndex:uk_migration_waivers_key,priority:1"`
	Category   string    `json:"category" gorm:"size:32;not null;uniqueIndex:uk_migration_waivers_key,priority:2"`
	Key        string    `json:"key" gorm:"size:255;not null;uniqueIndex:uk_migration_waivers_key,priority:3"`
	Reason     string    `json:"reason" gorm:"type:text"`
	WaivedBy   string    `json:"waived_by" gorm:"size:128"`
	CreatedAt  time.Time `json:"created_at"`
}

func (MigrationWaiver) TableName() string { return TableMigrationWaivers }

// 元数据事件作业类型与状态(M2 持久事件队列)。
const (
	MigrationEventKindEvent = "event"
	MigrationEventKindSweep = "sweep"

	MigrationEventStatusPending   = "pending"
	MigrationEventStatusRunning   = "running"
	MigrationEventStatusSucceeded = "succeeded"
	MigrationEventStatusFailed    = "failed"
	MigrationEventStatusExhausted = "exhausted"

	// MigrationEventMaxAttempts 元数据事件作业最大认领尝试次数:达到上限后
	// RequeueOrExhaust 进入 exhausted 终态,不再无限重试。
	MigrationEventMaxAttempts = 5
)
