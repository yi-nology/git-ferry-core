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

// TestHistoryRunRepo_MarkStuckFailed 只回收「超龄的 pending/running」:
// 崩溃/SIGKILL 留下的僵尸行(审计链挂幽灵)被标 failed,可人工重试;
// 新鲜的执行中记录与已终态(success/failed)记录不动。
// 被回收的行没有 EntryHash、不参与链,回收不破坏链。
func TestHistoryRunRepo_MarkStuckFailed(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/history.db"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.HistoryChannel{}, &model.HistoryRun{}))
	d := NewHistoryRunRepository(db)

	mk := func(status string, age time.Duration) *model.HistoryRun {
		r := &model.HistoryRun{ChannelID: 1, Kind: model.HistoryRunKindApply, Status: status}
		if age > 0 {
			old := time.Now().Add(-age)
			r.CreatedAt = old
			started := old.Add(time.Second)
			r.StartedAt = &started
		}
		require.NoError(t, db.Create(r).Error)
		return r
	}
	stalePending := mk(model.HistoryRunPending, 2*time.Hour)
	staleRunning := mk(model.HistoryRunRunning, 2*time.Hour)
	freshRunning := mk(model.HistoryRunRunning, time.Minute)
	doneSuccess := mk(model.HistoryRunSuccess, 2*time.Hour)
	doneFailed := mk(model.HistoryRunFailed, 2*time.Hour)

	n, err := d.MarkStuckFailed(time.Hour, "执行中断(进程重启或超时),已回收,可重新触发")
	require.NoError(t, err)
	assert.EqualValues(t, 2, n, "只回收超龄的 pending/running")

	var reload = func(id uint) *model.HistoryRun {
		var r model.HistoryRun
		require.NoError(t, db.First(&r, id).Error)
		return &r
	}
	assert.Equal(t, model.HistoryRunFailed, reload(stalePending.ID).Status, "超龄 pending 必须被回收")
	assert.NotEmpty(t, reload(stalePending.ID).Error, "回收必须留下原因")
	assert.NotNil(t, reload(stalePending.ID).FinishedAt, "回收必须落 finished_at")
	assert.Equal(t, model.HistoryRunFailed, reload(staleRunning.ID).Status, "超龄 running 必须被回收")
	assert.Equal(t, model.HistoryRunRunning, reload(freshRunning.ID).Status, "新鲜的执行中记录不得误伤")
	assert.Equal(t, model.HistoryRunSuccess, reload(doneSuccess.ID).Status, "已 success 的记录不动")
	assert.Equal(t, model.HistoryRunFailed, reload(doneFailed.ID).Status, "已 failed 的记录不动")
	assert.Empty(t, reload(freshRunning.ID).Error)
}
