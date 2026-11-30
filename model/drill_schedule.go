package model

import "time"

// DR 演练排程状态常量(DrillSchedule.LastStatus)。
const (
	// DrillStatusSuccess 最近一轮演练全部 bundle 通过。
	DrillStatusSuccess = "success"
	// DrillStatusFailed 最近一轮演练存在失败 bundle(进告警链路)。
	DrillStatusFailed = "failed"
	// DrillStatusSkipped 无可演练 bundle(空目录/任务无冷备),不算失败不告警。
	DrillStatusSkipped = "skipped"
)

// DrillSchedule DR 演练排程(#58):任务级或全局级的周期化演练计划。
//
// **调度复用 sync_tasks.next_fire_at 的 CAS 抢占模式(#40),不新增框架**:
// DB 的 next_fire_at 是唯一事实源,各实例周期扫描,到点用单条条件更新
// 抢占(RowsAffected=1 者触发),持有者退出后任意实例下一轮接手。
//
// TaskKey 空 = 全局计划(演练备份目录全部 bundle);
// 非空 = 任务级计划(只演练该任务的 bundle,按文件前缀解析)。
type DrillSchedule struct {
	ID uint `json:"id" gorm:"primaryKey"`
	// TaskKey 目标任务;空串 = 全局计划。唯一(每任务/全局至多一条计划)。
	TaskKey string `json:"taskKey" gorm:"size:128;not null;default:'';uniqueIndex:uk_drill_schedules_task_key"`
	// Cron 演练周期(cron 表达式,写路径经 cronx.Parse 校验)。
	Cron string `json:"cron" gorm:"size:64;not null"`
	// Enabled 停用后不再触发(排程保留)。
	Enabled bool `json:"enabled" gorm:"not null;default:true;index"`
	// NextFireAt 最早触发时间(共享调度事实源,nil = 待播种)。
	NextFireAt *time.Time `json:"nextFireAt" gorm:"index"`
	// LastRunAt 最近一轮演练发起时间。
	LastRunAt *time.Time `json:"lastRunAt"`
	// LastStatus ∈ DrillStatus* 常量。
	LastStatus string `json:"lastStatus" gorm:"size:20;not null;default:''"`
	// LastError 最近一轮失败摘要(观测面)。
	LastError string    `json:"lastError" gorm:"type:text"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (DrillSchedule) TableName() string { return TableDrillSchedules }
