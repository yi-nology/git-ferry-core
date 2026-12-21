package repository

import (
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/yi-nology/git-ferry-core/model"
)

// ===== P3 回归(2026-12-21 core 深扫):MarkStuckFailed 终态守卫 =====
//
// 两段式(Pluck 候选 ID → Go 侧比时间 → 按 id UPDATE)的收尾 UPDATE 缺
// status 复核:Pluck 与 UPDATE 之间该 run 可能已正常完成 —— 盲写把
// success 覆写成 failed(mirror),history 变体还会改掉已入链记录的
// status/error/finished_at ⇒ 审计链报 entry_hash mismatch(假警报)。
// 守卫:收尾 UPDATE 谓词补 status IN (pending,running),与 webhook 的
// 单语句版同口径。

func newStuckGuardDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.MirrorRun{}, &model.HistoryRun{}))
	return db
}

func TestMirrorMarkStuckFailed_DoesNotOverwriteFinished(t *testing.T) {
	db := newStuckGuardDB(t)
	d := NewMirrorRunRepository(db)
	old := time.Now().Add(-2 * time.Hour)

	run := &model.MirrorRun{ChannelID: 1, Kind: "publish", Status: model.MirrorRunRunning, CreatedAt: old, UpdatedAt: old}
	require.NoError(t, db.Create(run).Error)
	// 模拟竞态窗口:Pluck 之后、UPDATE 之前 run 正常完成
	require.NoError(t, db.Model(&model.MirrorRun{}).Where("id = ?", run.ID).
		Updates(map[string]any{"status": model.MirrorRunSuccess, "finished_at": time.Now()}).Error)

	n, err := d.MarkStuckFailed(time.Hour, "stuck")
	require.NoError(t, err)
	assert.Zero(t, n, "已完成 run 必须被守卫拦下,不得计入改写数")

	var after model.MirrorRun
	require.NoError(t, db.Where("id = ?", run.ID).First(&after).Error)
	assert.Equal(t, model.MirrorRunSuccess, after.Status, "已完成 run 不得被覆盖成 failed")
	assert.Empty(t, after.Error)

	// 对照:仍在 running 的过期 run 照常收场
	run2 := &model.MirrorRun{ChannelID: 1, Kind: "publish", Status: model.MirrorRunRunning, CreatedAt: old, UpdatedAt: old}
	require.NoError(t, db.Create(run2).Error)
	n, err = d.MarkStuckFailed(time.Hour, "stuck")
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	var after2 model.MirrorRun
	require.NoError(t, db.Where("id = ?", run2.ID).First(&after2).Error)
	assert.Equal(t, model.MirrorRunFailed, after2.Status)
}

func TestHistoryMarkStuckFailed_DoesNotOverwriteFinished(t *testing.T) {
	db := newStuckGuardDB(t)
	d := NewHistoryRunRepository(db)
	old := time.Now().Add(-2 * time.Hour)

	run := &model.HistoryRun{ChannelID: 1, Kind: "apply", Status: model.HistoryRunRunning, CreatedAt: old, UpdatedAt: old}
	require.NoError(t, db.Create(run).Error)
	require.NoError(t, db.Model(&model.HistoryRun{}).Where("id = ?", run.ID).
		Updates(map[string]any{"status": model.HistoryRunSuccess, "finished_at": time.Now()}).Error)

	n, err := d.MarkStuckFailed(time.Hour, "stuck")
	require.NoError(t, err)
	assert.Zero(t, n, "history 已完成 run 必须被守卫拦下")

	var after model.HistoryRun
	require.NoError(t, db.Where("id = ?", run.ID).First(&after).Error)
	assert.Equal(t, model.HistoryRunSuccess, after.Status)
}
