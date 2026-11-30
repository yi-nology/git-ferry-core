package service

import (
	"context"
	"sort"
	"time"

	"github.com/yi-nology/git-ferry-core/model"
)

// ===== DR 指标输出(#58,供壳层 DR Dashboard 消费,git-ferry#55) =====
//
// 一次调用取回全部恢复就绪度指标:
//   - Last Successful Backup(事实源 sync_runs.backup_status=success)
//   - RPO 实测(最近一次成功备份距今;复用 RPOReport 的逐任务口径)
//   - Restore Verification(最近演练结果与时间,哈希链校验一并给出)
//   - Protection Coverage(启用备份的任务占比)
//   - Estimated RTO **只取实测演练耗时**,禁止凭配置值/文件大小推断
//     (RPOReport.EstRTO 是粗估,本接口不用它当 RTO 事实)
//   - 演练计划状态(下次演练时间/最近结果)

// DRDashboardMetrics 恢复就绪度视图(壳层首屏直渲染)。
type DRDashboardMetrics struct {
	Generated time.Time `json:"generated"`

	// ProtectionCoverage 保护覆盖率:启用冷备(GitBundle)且启用的任务占比。
	ProtectionCoverage ProtectionCoverage `json:"protection_coverage"`

	// RPO 逐任务实测(复用 RPOReport 口径:rpoMaxSeconds>0 标超标)。
	RPO *RPOReport `json:"rpo,omitempty"`
	// LastSuccessfulBackup 全局最近一次备份成功时间(RPO 事实键)。
	LastSuccessfulBackup *time.Time `json:"last_successful_backup,omitempty"`
	// BackupAgeSeconds 最近一次成功备份距今(RPOSeconds 的全局最大值)。
	BackupAgeSeconds int64 `json:"backup_age_seconds"`

	// RestoreVerification 恢复验证(最近演练)。
	RestoreVerification RestoreVerification `json:"restore_verification"`

	// Schedules 演练计划状态(下次时间/最近结果)。
	Schedules []model.DrillSchedule `json:"schedules"`
}

// ProtectionCoverage 保护覆盖率。
type ProtectionCoverage struct {
	EnabledTasks int     `json:"enabled_tasks"` // 启用冷备且任务启用的数量
	TotalTasks   int     `json:"total_tasks"`   // 启用的任务总数
	Percent      float64 `json:"percent"`       // 0-100
}

// RestoreVerification 恢复验证视图。
type RestoreVerification struct {
	HasDrill    bool      `json:"has_drill"`
	LastDrillAt time.Time `json:"last_drill_at,omitempty"`
	LastSuccess bool      `json:"last_success"`
	// LastDurationMS 最近一次**成功**演练的实测耗时(Estimated RTO 事实源;
	// 失败演练的耗时不可当 RTO——它没有恢复成功这个前提)。
	LastDurationMS int64 `json:"last_duration_ms"`
	// MeasuredRTOHuman 实测 RTO 人类可读(如 "12s");无成功演练 = 空串
	// (显式「未知」,不回退到估算值 —— 禁止凭配置推断)。
	MeasuredRTOHuman string `json:"measured_rto_human,omitempty"`
	// ChainValid 演练历史哈希链校验(防篡改可见性)。
	ChainValid  bool   `json:"chain_valid"`
	ChainDetail string `json:"chain_detail,omitempty"`
	DrillCount  int    `json:"drill_count"`
}

// DRDashboard 聚合全部 DR 指标(一次调用;壳层 DR Dashboard 契约)。
func (s *Service) DRDashboard(ctx context.Context, rpoMaxSeconds int64) (*DRDashboardMetrics, error) {
	out := &DRDashboardMetrics{Generated: time.Now().UTC()}

	// ---- 保护覆盖率(任务面)----
	tasks, _, err := s.ListTasks(ctx, "", 0, 1000)
	if err != nil {
		return nil, err
	}
	for _, t := range tasks {
		if t == nil || t.Key == "" {
			continue
		}
		if t.GitBundle && t.Enabled {
			out.ProtectionCoverage.EnabledTasks++
		}
		if t.Enabled {
			out.ProtectionCoverage.TotalTasks++
		}
	}
	if out.ProtectionCoverage.TotalTasks > 0 {
		out.ProtectionCoverage.Percent = float64(out.ProtectionCoverage.EnabledTasks) * 100 / float64(out.ProtectionCoverage.TotalTasks)
	}

	// ---- RPO(冷备目录面;备份未配置时为 nil,不算错误)----
	if s.config.Sync.BackupDir != "" {
		rep, rerr := s.RPOReport(rpoMaxSeconds)
		if rerr != nil {
			return nil, rerr
		}
		out.RPO = rep
		out.BackupAgeSeconds = rep.OverallRPOSec
		if rep.OverallRPOSec >= 0 {
			// 最近一次成功备份 = RPO 最小(最新)的任务的备份时间;
			// 全局口径取最新(Min RPO)——与「最近一次成功备份」语义一致。
			var latest time.Time
			for i := range rep.Metrics {
				if latest.IsZero() || rep.Metrics[i].LastBackupAt.After(latest) {
					latest = rep.Metrics[i].LastBackupAt
				}
			}
			if !latest.IsZero() {
				out.LastSuccessfulBackup = &latest
				out.BackupAgeSeconds = int64(time.Since(latest).Seconds())
			}
		}
	}

	// ---- Restore Verification(演练历史哈希链)----
	out.RestoreVerification.ChainValid, out.RestoreVerification.DrillCount, out.RestoreVerification.ChainDetail = s.VerifyDrillChain()
	entries, derr := s.DrillHistory(200)
	if derr == nil && len(entries) > 0 {
		// 历史按写入序返回,取最新一条作最近验证;实测 RTO 取最新一条
		// **成功**演练的耗时(失败演练的耗时没有「恢复成功」前提)。
		last := entries[len(entries)-1]
		if last.Report != nil {
			out.RestoreVerification.HasDrill = true
			out.RestoreVerification.LastDrillAt = last.Report.FinishedAt
			out.RestoreVerification.LastSuccess = last.Report.Success
		}
		for i := len(entries) - 1; i >= 0; i-- {
			r := entries[i].Report
			if r == nil || !r.Success {
				continue
			}
			out.RestoreVerification.LastDurationMS = r.DurationMS
			out.RestoreVerification.MeasuredRTOHuman = humanSeconds(r.DurationMS / 1000)
			break
		}
	}

	// ---- 演练计划状态 ----
	if s.drillSchedules != nil {
		if scheds, serr := s.drillSchedules.List(ctx); serr == nil {
			out.Schedules = scheds
		}
	}
	return out, nil
}

// SortedScheduleTaskKeys 排程任务 key 稳定排序(测试/文档用)。
func SortedScheduleTaskKeys(scheds []model.DrillSchedule) []string {
	keys := make([]string, 0, len(scheds))
	for i := range scheds {
		keys = append(keys, scheds[i].TaskKey)
	}
	sort.Strings(keys)
	return keys
}
