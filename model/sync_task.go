package model

import (
	"time"

	"gorm.io/gorm"
)

type SyncTask struct {
	ID uint `json:"id" gorm:"primaryKey"`
	// ProjectID 资源归属项目(E2)；0=未归属(迁移后应为 default=1)。
	ProjectID     uint   `json:"project_id" gorm:"not null;default:0;index"`
	Key           string `json:"key" gorm:"uniqueIndex;size:64;not null;default:''"`
	Name          string `json:"name" gorm:"size:100;not null;default:''"`
	SourceRepoKey string `json:"source_repo_key" gorm:"size:255;not null;index;default:''"`
	SourceBranch  string `json:"source_branch" gorm:"size:255;not null;default:''"`
	TargetRepoKey string `json:"target_repo_key" gorm:"size:255;not null;index;default:''"`
	TargetBranch  string `json:"target_branch" gorm:"size:255;not null;default:''"`
	SyncMode      string `json:"sync_mode" gorm:"size:20;default:single"`
	Cron          string `json:"cron" gorm:"size:100"`
	// DistributionGroupID 所属分发组(0 = 不属于任何组;#54)。
	// 组是拓扑声明与聚合视图,成员任务仍是普通任务(可独立触发/改配置);
	// 组删除时解绑(置 0),不删任务。
	DistributionGroupID uint   `json:"distribution_group_id" gorm:"not null;default:0;index"`
	WebhookToken        string `json:"webhook_token" gorm:"uniqueIndex;size:36"`
	Enabled             bool   `json:"enabled" gorm:"default:true;index"`
	GitTags             bool   `json:"git_tags" gorm:"default:false"`
	GitForce            bool   `json:"git_force" gorm:"default:false"`
	// GitLFS 同步 Git LFS 对象(需要环境安装 git-lfs)
	GitLFS bool `json:"git_lfs" gorm:"default:false"`
	// SyncWiki 同步 wiki 仓库(源/目标 URL 按 .wiki.git 规则推导)
	SyncWiki bool `json:"sync_wiki" gorm:"default:false"`
	// GitBundle 同步成功后生成 git bundle 冷备(需配置 Sync.BackupDir)
	GitBundle bool `json:"git_bundle" gorm:"default:false"`
	// Submodules 递归同步 git 子模块
	Submodules bool `json:"submodules" gorm:"default:false"`
	// GitPushPrune 推送后删除目标上源已不存在的同名分支(refspec prune)
	GitPushPrune bool `json:"git_push_prune" gorm:"default:false"`
	// ForcePushPolicy 强制推送保护策略:allow | block | backup_on_demand。
	// 空值 = 未显式配置 ⇒ block(最安全)。解析见 ResolveForcePushPolicy。
	ForcePushPolicy string `json:"force_push_policy" gorm:"size:32"`
	// IncludeBranches 逗号分隔分支 glob 白名单(如 "main,release/*")。
	// 空=不过滤；非空时推送侧仅同步匹配分支(在 SourceBranch 基础上再收窄)。
	IncludeBranches string `json:"include_branches" gorm:"size:512"`
	// ExcludeRefPatterns 逗号分隔 ref glob 黑名单(如 "refs/pull/*,refs/merge-requests/*")。
	// fetch/clone 后删除匹配 ref,避免 PR 引用污染目标。空=默认排除 refs/pull/* 与 refs/merge-requests/*。
	ExcludeRefPatterns string `json:"exclude_ref_patterns" gorm:"size:512"`
	// NextFireAt cron 下一次触发的数据库事实源(#40):各实例共享该列,
	// 调度器只做「算下次时间 + 条件更新抢占」,不再维护本地 robfig 表。
	// nil = 尚未排程(启动/改 cron 后由调度器按当前时间播种)。
	NextFireAt *time.Time     `json:"next_fire_at" gorm:"index"`
	LastRunAt  *time.Time     `json:"last_run_at"`
	LastStatus string         `json:"last_status" gorm:"size:20"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	DeletedAt  gorm.DeletedAt `json:"-" gorm:"index"`
}

func (SyncTask) TableName() string {
	return TableSyncTasks
}

type CreateTaskRequest struct {
	ProjectID uint `json:"project_id"`
	// Key 可选:显式指定任务 key(策略回放用,保持策略文件与环境间
	// 同一身份);空 = 生成 UUID(普通创建路径)。
	// 非空时须为 [a-zA-Z0-9-]{1,64}(防注入怪 key)。
	Key           string `json:"key"`
	Name          string `json:"name"`
	SourceRepoKey string `json:"source_repo_key"`
	SourceBranch  string `json:"source_branch"`
	TargetRepoKey string `json:"target_repo_key"`
	TargetBranch  string `json:"target_branch"`
	SyncMode      string `json:"sync_mode"`
	Cron          string `json:"cron"`
	GitTags       bool   `json:"git_tags"`
	GitForce      bool   `json:"git_force"`
	GitLFS        bool   `json:"git_lfs"`
	SyncWiki      bool   `json:"sync_wiki"`
	GitBundle     bool   `json:"git_bundle"`
	Submodules    bool   `json:"submodules"`
	GitPushPrune  bool   `json:"git_push_prune"`
	// ForcePushPolicy allow|block|backup_on_demand;空=block(默认最安全)
	ForcePushPolicy string `json:"force_push_policy"`
	// IncludeBranches 逗号分隔 glob 白名单;空=全部
	IncludeBranches string `json:"include_branches"`
	// ExcludeRefPatterns 逗号分隔 ref glob 黑名单;空=使用默认 PR refs 排除
	ExcludeRefPatterns string `json:"exclude_ref_patterns"`
}

type UpdateTaskRequest struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// SourceBranch/TargetBranch/SyncMode:空字符串=不修改
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	SyncMode     string `json:"sync_mode"`
	// Cron 用指针:nil=不修改,**空串=清空定时**。
	// 之前是普通 string,空串与"没传"不可区分 ⇒ 一旦设了 cron 就再也改不掉
	// (只能删任务重建)。
	Cron *string `json:"cron"`
	// bool 字段用指针:nil=不修改,false=显式关闭。
	// 替代旧 bool 零值语义——此前客户端只改 name 也会把任务静默禁用。
	Enabled      *bool `json:"enabled"`
	GitTags      *bool `json:"git_tags"`
	GitForce     *bool `json:"git_force"`
	GitLFS       *bool `json:"git_lfs"`
	SyncWiki     *bool `json:"sync_wiki"`
	GitBundle    *bool `json:"git_bundle"`
	Submodules   *bool `json:"submodules"`
	GitPushPrune *bool `json:"git_push_prune"`
	// ForcePushPolicy 用指针:nil=不修改,**空串=清空**。
	// 之前是普通 string,空串与"没传"不可区分 ⇒ 一旦设过就再也改不回去
	// (只能删任务重建)。与 Cron 同一口径。
	ForcePushPolicy *string `json:"force_push_policy"`
	// IncludeBranches/ExcludeRefPatterns 同样用指针:nil=不修改,空串=清空。
	IncludeBranches    *string `json:"include_branches"`
	ExcludeRefPatterns *string `json:"exclude_ref_patterns"`
}
