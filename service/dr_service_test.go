package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/yi-nology/git-ferry-core/executor"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

// TestRPOReport 冷备新鲜度聚合：超标标记、排序、整体指标与边界防护。
func TestRPOReport(t *testing.T) {
	dir := t.TempDir()
	s := newBackupService(dir, 0, false)

	// 命名需 ≥3 段才能从文件名推断 taskKey（inferTaskFromBundle）
	oldB := filepath.Join(dir, "taskB-20260101-010101.bundle")
	newB := filepath.Join(dir, "taskA-20260101-020202.bundle")
	prevA := filepath.Join(dir, "taskA-20260101-010101.bundle")
	require.NoError(t, os.WriteFile(oldB, make([]byte, 10), 0o600))
	require.NoError(t, os.WriteFile(newB, make([]byte, 20), 0o600))
	require.NoError(t, os.WriteFile(prevA, make([]byte, 30), 0o600))
	old := time.Now().Add(-10 * time.Hour)
	require.NoError(t, os.Chtimes(oldB, old, old))
	require.NoError(t, os.Chtimes(prevA, old, old))

	rep, err := s.RPOReport(3600) // 1 小时 RPO 目标
	require.NoError(t, err)
	require.Len(t, rep.Metrics, 2)
	assert.Equal(t, "taskB", rep.WorstTask, "最旧备份的任务为 worst")
	assert.Equal(t, 1, rep.Violations)
	assert.Greater(t, rep.OverallRPOSec, int64(35000))
	assert.Equal(t, "10h", rep.OverallRPOHuman)
	// 按 RPOSeconds 降序：超标任务在前
	assert.Equal(t, "taskB", rep.Metrics[0].TaskKey)
	assert.True(t, rep.Metrics[0].RPOViolated)
	assert.Equal(t, "10h", rep.Metrics[0].RPOHuman)
	assert.False(t, rep.Metrics[1].RPOViolated)
	assert.Equal(t, 2, rep.Metrics[1].BundleCount)
	assert.Equal(t, "3s", rep.Metrics[0].EstRTO, "小文件估算 = 落盘1s + fsck 2s")

	// 不设上限 → 不标记违规
	rep2, err := s.RPOReport(0)
	require.NoError(t, err)
	assert.Equal(t, 0, rep2.Violations)
	assert.False(t, rep2.Metrics[0].RPOViolated)

	// 未配置 backup_dir
	_, err = newBackupService("", 0, false).RPOReport(1)
	require.ErrorIs(t, err, ErrBackupDisabled)

	// 空目录
	empty, err := newBackupService(filepath.Join(dir, "none"), 0, false).RPOReport(1)
	require.NoError(t, err)
	assert.Empty(t, empty.Metrics)
	assert.EqualValues(t, -1, empty.OverallRPOSec)
}

// TestRPOReport_IncludesTasksWithoutRecoveryPoint 启用备份(GitBundle)但
// 从未产出 bundle 的任务必须进入 RPO 统计全集,标记 no_recovery_point,
// 而不是从 Metrics 中消失。
func TestRPOReport_IncludesTasksWithoutRecoveryPoint(t *testing.T) {
	dir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.SyncTask{}))

	taskRepo := repository.NewSyncTaskRepository(db)
	require.NoError(t, taskRepo.Create(&model.SyncTask{
		Key: "never-backed-up", Name: "n1", GitBundle: true, Enabled: true,
		WebhookToken: "wh-rpo-1",
	}))
	require.NoError(t, taskRepo.Create(&model.SyncTask{
		Key: "no-backup", Name: "n2", GitBundle: false, Enabled: true,
		WebhookToken: "wh-rpo-2",
	}))
	// 两小时前创建、从未备份 ⇒ 已超过 1 小时 RPO 窗口
	created := time.Now().Add(-2 * time.Hour)
	require.NoError(t, db.Model(&model.SyncTask{}).
		Where("key = ?", "never-backed-up").Update("created_at", created).Error)

	s := newBackupService(dir, 0, false)
	s.tasks = &TaskService{taskRepository: taskRepo}

	rep, err := s.RPOReport(3600)
	require.NoError(t, err)
	require.Len(t, rep.Metrics, 1, "GitBundle 任务即使无 bundle 也必须进入统计")
	m := rep.Metrics[0]
	assert.Equal(t, "never-backed-up", m.TaskKey)
	assert.True(t, m.NoRecoveryPoint)
	assert.Zero(t, m.BundleCount)
	assert.GreaterOrEqual(t, m.RPOSeconds, int64(7100))
	assert.True(t, m.RPOViolated, "超过 RPO 窗口仍无恢复点 ⇒ 违约")
	assert.Equal(t, 1, rep.Violations)
	assert.Equal(t, "never-backed-up", rep.WorstTask)
}

// TestDrillHistoryChain 演练历史 JSONL 读取、limit、哈希链校验与篡改检测。
func TestDrillHistoryChain(t *testing.T) {
	dir := t.TempDir()
	s := newBackupService(dir, 0, false)
	history := filepath.Join(dir, "drill-history.jsonl")

	rep1 := &executor.DrillReport{BundleName: "a.bundle", Success: true, FsckOK: true}
	rep2 := &executor.DrillReport{BundleName: "b.bundle", Success: false}
	_, err := executor.SaveDrillReport(history, rep1)
	require.NoError(t, err)
	_, err = executor.SaveDrillReport(history, rep2)
	require.NoError(t, err)

	entries, err := s.DrillHistory(10)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	// LoadDrillHistory 返回新在前
	assert.Equal(t, "b.bundle", entries[0].Report.BundleName)
	assert.Equal(t, "a.bundle", entries[1].Report.BundleName)
	assert.Equal(t, entries[1].Hash, entries[0].PrevHash, "哈希链相连")

	limited, err := s.DrillHistory(1)
	require.NoError(t, err)
	require.Len(t, limited, 1)

	ok, n, detail := s.VerifyDrillChain()
	assert.True(t, ok, "链路应完整: %s", detail)
	assert.Equal(t, 2, n)

	// 篡改：改掉第一行内容
	raw, err := os.ReadFile(history)
	require.NoError(t, err)
	lines := strings.SplitN(string(raw), "\n", 2)
	tampered := strings.Replace(lines[0], "a.bundle", "evil.bundle", 1)
	require.NoError(t, os.WriteFile(history, []byte(tampered+"\n"+lines[1]), 0o600))
	ok, _, _ = s.VerifyDrillChain()
	assert.False(t, ok, "篡改后应被检出")

	// 导出 CSV / JSON
	ct, data, err := s.ExportDrillHistory("csv", 10)
	require.NoError(t, err)
	assert.Contains(t, ct, "text/csv")
	assert.Contains(t, string(data), "bundle_name")
	ct, data, err = s.ExportDrillHistory("json", 10)
	require.NoError(t, err)
	assert.Contains(t, ct, "json")
	assert.NotEmpty(t, data)
}

// TestBackupManifest 生成 + 校验 + 篡改检出。
func TestBackupManifest(t *testing.T) {
	dir := t.TempDir()
	s := newBackupService(dir, 0, false)
	bundle := filepath.Join(dir, "taskA-20260101-010101.bundle")
	require.NoError(t, os.WriteFile(bundle, []byte("payload"), 0o600))

	m, err := s.BuildBackupManifest()
	require.NoError(t, err)
	require.Len(t, m.Entries, 1)
	assert.Equal(t, "taskA-20260101-010101.bundle", m.Entries[0].Name)

	res, err := s.VerifyBackupManifest()
	require.NoError(t, err)
	assert.True(t, res.OK, "未篡改应通过: %+v", res)

	// 篡改 bundle 内容
	require.NoError(t, os.WriteFile(bundle, []byte("tampered!"), 0o600))
	res, err = s.VerifyBackupManifest()
	require.NoError(t, err)
	assert.False(t, res.OK, "篡改后应失败")
	assert.NotEmpty(t, res.HashMismatch, "应报告哈希差异项")
	assert.NotEmpty(t, res.Message)

	// 未配置 backup_dir
	_, err = newBackupService("", 0, false).BuildBackupManifest()
	require.ErrorIs(t, err, ErrBackupDisabled)
	_, err = newBackupService("", 0, false).VerifyBackupManifest()
	require.ErrorIs(t, err, ErrBackupDisabled)
}

// TestRPOReport_SeparatesTaskKeysWithSharedPrefix 任务 key 共享前缀时,
// RPO 报告必须**分成多条指标**。
//
// 回归背景(P0):旧实现从文件名按 "-" 切第一段反推 taskKey ⇒
// "prod-eu-main-*.bundle" 与 "prod-us-main-*.bundle" 都被推成 "prod" ⇒
// **两个任务合成一条指标**,该指标取最新那份 bundle 的时间 ⇒
// 停更 3 天的任务被另一个 5 分钟前备份的任务"洗白",超标不报警。
func TestRPOReport_SeparatesTaskKeysWithSharedPrefix(t *testing.T) {
	dir := t.TempDir()
	s := newBackupService(dir, 0, false)

	oldB := filepath.Join(dir, "prod-eu-main-20260101-010101.bundle")
	newB := filepath.Join(dir, "prod-us-main-20260101-020202.bundle")
	require.NoError(t, os.WriteFile(oldB, make([]byte, 10), 0o600))
	require.NoError(t, os.WriteFile(newB, make([]byte, 20), 0o600))
	old := time.Now().Add(-10 * time.Hour)
	require.NoError(t, os.Chtimes(oldB, old, old))

	rep, err := s.RPOReport(3600)
	require.NoError(t, err)
	require.Len(t, rep.Metrics, 2, "两个任务必须是两条指标(旧实现会合成一条)")

	// 停更的那个必须被标超标
	var violated *RPOMetric
	for i := range rep.Metrics {
		if rep.Metrics[i].RPOViolated {
			violated = &rep.Metrics[i]
		}
	}
	require.NotNil(t, violated, "停更 10 小时的 prod-eu 必须被标超标(不能被另一个任务洗白)")
	assert.Contains(t, violated.TaskKey, "prod-eu", "超标项必须归属到正确的任务")
	assert.Equal(t, 1, rep.Violations)
}
