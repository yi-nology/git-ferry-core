package model

import (
	"encoding/json"
	"time"

	"github.com/oekit/pkg/errors"
	"gorm.io/gorm"
)

// 搬迁活动阶段(设计 §6.1)。
const (
	MigrationPhasePrepare    = "prepare"
	MigrationPhaseDualWrite  = "dual_write"
	MigrationPhaseVerifying  = "verifying"
	MigrationPhaseCutover    = "cutover"
	MigrationPhaseCompleted  = "completed"
	MigrationPhaseRolledBack = "rolled_back"
	MigrationPhaseFailed     = "failed"
)

// MigrationRepoStatePending 仓库对尚未 prepare 的状态(阶段值复用 MigrationPhase*)。
const MigrationRepoStatePending = "pending"

// MigrationRun.Kind / Status。
const (
	MigrationRunKindPreflight = "preflight"
	MigrationRunKindSeedGit   = "seed_git"
	MigrationRunKindSeedMeta  = "seed_meta"
	MigrationRunKindSweep     = "sweep"
	MigrationRunKindVerify    = "verify"
	MigrationRunKindCutover   = "cutover"
	MigrationRunKindRollback  = "rollback"
	MigrationRunKindCleanup   = "cleanup"

	MigrationRunStatusRunning = "running"
	MigrationRunStatusSuccess = "success"
	MigrationRunStatusFailed  = "failed"
)

// MigrationPolicy 活动策略(JSON 存 migration_campaigns.policy)。
type MigrationPolicy struct {
	MetadataTypes    []string          `json:"metadata_types,omitempty"`
	SeedStrategy     string            `json:"seed_strategy,omitempty"`
	PropagateDeletes bool              `json:"propagate_deletes"`
	SweepIntervalSec int               `json:"sweep_interval_sec"`
	ForcePushPolicy  string            `json:"force_push_policy"`
	AllowWaivers     bool              `json:"allow_waivers"`
	MemberMap        map[string]string `json:"member_map,omitempty"`
	CallbackURL      string            `json:"callback_url"`
}

// DefaultMigrationPolicy 返回默认策略(M1 只支持 api_replay 种子)。
func DefaultMigrationPolicy() MigrationPolicy {
	return MigrationPolicy{
		SeedStrategy:     "api_replay",
		PropagateDeletes: true,
		SweepIntervalSec: 300,
		ForcePushPolicy:  "allow",
		AllowWaivers:     true,
	}
}

// ParseMigrationPolicy 解析 Policy JSON;空串返回默认值。
func ParseMigrationPolicy(raw string) (MigrationPolicy, error) {
	p := DefaultMigrationPolicy()
	if raw == "" {
		return p, nil
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return MigrationPolicy{}, errors.Wrap(err, "parse migration policy")
	}
	return p, nil
}

// Marshal 序列化策略。
func (p MigrationPolicy) Marshal() (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", errors.Wrap(err, "marshal migration policy")
	}
	return string(b), nil
}

// MigrationCampaign 搬迁活动:源/目标平台 + 阶段 + 策略。
type MigrationCampaign struct {
	ID               uint           `json:"id" gorm:"primaryKey"`
	ProjectID        uint           `json:"project_id" gorm:"not null;default:0;index"`
	Key              string         `json:"key" gorm:"uniqueIndex;size:128;not null"`
	Name             string         `json:"name" gorm:"size:200;not null"`
	Description      string         `json:"description" gorm:"type:text"`
	SourcePlatformID uint           `json:"source_platform_id" gorm:"not null;index"`
	TargetPlatformID uint           `json:"target_platform_id" gorm:"not null;index"`
	Phase            string         `json:"phase" gorm:"size:20;not null;default:'prepare';index"`
	Policy           string         `json:"policy" gorm:"type:text"`
	CreatedBy        string         `json:"created_by" gorm:"size:128"`
	StartedAt        *time.Time     `json:"started_at"`
	CompletedAt      *time.Time     `json:"completed_at"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
	DeletedAt        gorm.DeletedAt `json:"-" gorm:"index"`
}

func (MigrationCampaign) TableName() string { return TableMigrationCampaigns }

// MigrationRepo 活动内的一个仓库对(源 → 目标)。
type MigrationRepo struct {
	ID                uint       `json:"id" gorm:"primaryKey"`
	CampaignID        uint       `json:"campaign_id" gorm:"not null;uniqueIndex:uk_migration_repos_source,priority:1;index"`
	SourceRepoKey     string     `json:"source_repo_key" gorm:"size:255;not null;uniqueIndex:uk_migration_repos_source,priority:2"`
	TargetRepoKey     string     `json:"target_repo_key" gorm:"size:255;index"`
	TargetOwner       string     `json:"target_owner" gorm:"size:200;not null"`
	TargetName        string     `json:"target_name" gorm:"size:200;not null"`
	State             string     `json:"state" gorm:"size:20;not null;default:'pending';index"`
	SyncTaskKey       string     `json:"sync_task_key" gorm:"size:64"`
	WikiSyncTaskKey   string     `json:"wiki_sync_task_key" gorm:"size:64"`
	SourceWebhookID   int64      `json:"source_webhook_id"`
	SeedStrategyUsed  string     `json:"seed_strategy_used" gorm:"size:32"`
	MetadataWatermark string     `json:"metadata_watermark" gorm:"type:text"`
	EventWatermark    uint       `json:"event_watermark" gorm:"not null;default:0"`
	Parity            string     `json:"parity" gorm:"type:text"`
	ParityCheckedAt   *time.Time `json:"parity_checked_at"`
	TargetWritable    bool       `json:"target_writable" gorm:"not null;default:false"`
	SourceFrozenAt    *time.Time `json:"source_frozen_at"`
	LastError         string     `json:"last_error" gorm:"type:text"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

func (MigrationRepo) TableName() string { return TableMigrationRepos }

// MigrationRun 活动级/仓库级动作记录。
type MigrationRun struct {
	ID         uint       `json:"id" gorm:"primaryKey"`
	CampaignID uint       `json:"campaign_id" gorm:"not null;index"`
	RepoID     uint       `json:"repo_id" gorm:"not null;default:0;index"`
	Kind       string     `json:"kind" gorm:"size:32;not null"`
	Trigger    string     `json:"trigger" gorm:"size:32"`
	Status     string     `json:"status" gorm:"size:20;not null;index"`
	Summary    string     `json:"summary" gorm:"type:text"`
	Error      string     `json:"error" gorm:"type:text"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	DurationMs int64      `json:"duration_ms"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

func (MigrationRun) TableName() string { return TableMigrationRuns }

// MigrationEventJob 元数据增量持久作业(M1 建表,worker 在 M2 启用)。
type MigrationEventJob struct {
	ID            uint       `json:"id" gorm:"primaryKey"`
	CampaignID    uint       `json:"campaign_id" gorm:"not null;index"`
	RepoID        uint       `json:"repo_id" gorm:"not null;index;uniqueIndex:uk_migration_event_jobs_event,priority:1"`
	EventID       *uint      `json:"event_id" gorm:"uniqueIndex:uk_migration_event_jobs_event,priority:2"`
	Kind          string     `json:"kind" gorm:"size:20;not null"`
	ObjectType    string     `json:"object_type" gorm:"size:32;not null"`
	SourceKey     string     `json:"source_key" gorm:"size:255;not null"`
	Status        string     `json:"status" gorm:"size:20;not null;default:'pending';index"`
	Attempt       int        `json:"attempt" gorm:"not null;default:0"`
	NextAttemptAt *time.Time `json:"next_attempt_at"`
	LeaseUntil    *time.Time `json:"lease_until"`
	Owner         string     `json:"owner" gorm:"size:128"`
	LastError     string     `json:"last_error" gorm:"type:text"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (MigrationEventJob) TableName() string { return TableMigrationEventJobs }

// CreateMigrationCampaignRequest 创建搬迁活动请求。
type CreateMigrationCampaignRequest struct {
	ProjectID        uint     `json:"project_id"`
	Name             string   `json:"name"`
	Description      string   `json:"description"`
	SourcePlatformID uint     `json:"source_platform_id"`
	TargetPlatformID uint     `json:"target_platform_id"`
	MetadataTypes    []string `json:"metadata_types"`
	SeedStrategy     string   `json:"seed_strategy"`
	CallbackURL      string   `json:"callback_url"`
}

// UpdateMigrationCampaignRequest 更新活动(仅展示字段;策略进入 dual_write 后冻结)。
type UpdateMigrationCampaignRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// AddMigrationRepoRequest 添加仓库对(prepare 阶段)。
type AddMigrationRepoRequest struct {
	SourceRepoKey string `json:"source_repo_key"`
	TargetOwner   string `json:"target_owner"`
	TargetName    string `json:"target_name"`
}
