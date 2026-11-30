package model

import (
	"encoding/json"
	"time"

	oekiterrors "github.com/oekit/pkg/errors"
)

// ===== 分发组(#54,壳层 git-ferry 同名 issue 的 core 数据层) =====
//
// 「一源多目标」的一等实体:一个 Source of Truth 仓分发到 N 个目标平台。
// 此前用户要手工建 N 个任务、状态分散在 N 个视图;组是一层聚合——
// **成员任务仍是普通 SyncTask**(可独立触发/改配置,不破坏既有习惯),
// 组只是它们的「拓扑声明 + 状态聚合视图」。

// DistributionTargetSpec 组内一个目标的规格(创建时展开成成员任务)。
type DistributionTargetSpec struct {
	// TargetRepoKey 目标仓 key(repos 表已导入的仓;必填)。
	// 目标平台由仓的平台归属决定 —— 组声明「谁」,平台维度由仓库事实给。
	TargetRepoKey string `json:"target_repo_key"`
	// Enabled 停用的目标不展开成员任务(规格保留,可改回 true 再补建)。
	Enabled bool `json:"enabled"`
}

// DistributionGroup 分发组:一源多目标的拓扑声明。
type DistributionGroup struct {
	ID   uint   `json:"id" gorm:"primaryKey"`
	Name string `json:"name" gorm:"size:128;not null;uniqueIndex:uk_distribution_groups_name"`
	// SourceRepoKey Source of Truth(源仓 key)。
	SourceRepoKey string `json:"sourceRepoKey" gorm:"size:128;not null;index"`
	// SourceBranch/TargetBranch 组级分支映射,创建成员任务时下发
	// (成员任务创建后可独立改配置,组不回写)。
	SourceBranch string `json:"sourceBranch" gorm:"size:255;not null;default:main"`
	TargetBranch string `json:"targetBranch" gorm:"size:255;not null;default:main"`
	// SyncMode 同步模式(透传成员任务)。
	SyncMode string `json:"syncMode" gorm:"size:16;not null;default:single"`
	// TargetsJSON 目标规格列表([]DistributionTargetSpec,JSON)。
	TargetsJSON string `json:"targetsJson" gorm:"type:text"`
	// Cron 组级调度(创建成员任务时下发;空 = 成员手动触发)。
	Cron string `json:"cron" gorm:"size:64"`
	// Description 用途说明。
	Description string    `json:"description" gorm:"size:255"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func (DistributionGroup) TableName() string { return TableDistributionGroups }

// Targets 解析目标规格(坏 JSON 返回错误——写入口已校验)。
func (g *DistributionGroup) Targets() ([]DistributionTargetSpec, error) {
	if g.TargetsJSON == "" {
		return nil, nil
	}
	var specs []DistributionTargetSpec
	if err := json.Unmarshal([]byte(g.TargetsJSON), &specs); err != nil {
		return nil, oekiterrors.Wrap(err, "distribution targets corrupt")
	}
	return specs, nil
}

// SetTargets 序列化目标规格(至少一个目标;平台 key 必填)。
func (g *DistributionGroup) SetTargets(specs []DistributionTargetSpec) error {
	if len(specs) == 0 {
		return oekiterrors.New("distribution group requires at least one target")
	}
	for i := range specs {
		if specs[i].TargetRepoKey == "" {
			return oekiterrors.New("distribution target target_repo_key must not be empty")
		}
	}
	b, err := json.Marshal(specs)
	if err != nil {
		return err
	}
	g.TargetsJSON = string(b)
	return nil
}

// DistributionMemberStatus 成员任务的组内状态(聚合视图用,不落库)。
type DistributionMemberStatus struct {
	TaskKey        string     `json:"task_key"`
	TargetRepoKey  string     `json:"target_repo_key"`
	TargetPlatform string     `json:"target_platform,omitempty"`
	Enabled        bool       `json:"enabled"`
	LastStatus     string     `json:"last_status"`
	LastRunAt      *time.Time `json:"last_run_at"`
	LastRunID      uint       `json:"last_run_id"`
	DriftStatus    string     `json:"drift_status,omitempty"` // 对账状态(in_sync/drift/…;未启用对账为空)
	HealthScore    *int       `json:"health_score,omitempty"`
}

// DistributionGroupStatus 组级聚合状态(一次查询取回全组,#54 验收)。
type DistributionGroupStatus struct {
	Group       *DistributionGroup         `json:"group"`
	Members     []DistributionMemberStatus `json:"members"`
	Healthy     int                        `json:"healthy"`  // last_status=success 且启用的成员数
	Degraded    int                        `json:"degraded"` // failed/partial/unknown
	Disabled    int                        `json:"disabled"` // 停用成员
	Unrun       int                        `json:"unrun"`    // 从未执行
	TotalRuns   int64                      `json:"total_runs"`
	SuccessRate float64                    `json:"success_rate"`
	UpdatedAt   time.Time                  `json:"updated_at"`
}
