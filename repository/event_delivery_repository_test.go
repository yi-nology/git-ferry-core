package repository

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/yi-nology/git-ferry-core/model"
)

func setupDeliveryTestDB(t *testing.T) *EventDeliveryRepository {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.OutboxEvent{}, &model.EventDelivery{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	return NewEventDeliveryRepository(db)
}

// TestEventDelivery_EnsureRowsIdempotent 首次接触补建确认行,重复补建不产生脏行。
func TestEventDelivery_EnsureRowsIdempotent(t *testing.T) {
	d := setupDeliveryTestDB(t)
	ctx := context.Background()

	require.NoError(t, d.EnsureRows(ctx, 1, []string{"notify:octopus", "runwatch"}))
	require.NoError(t, d.EnsureRows(ctx, 1, []string{"notify:octopus"}))

	rows, err := d.ListByEvent(ctx, 1)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, r := range rows {
		assert.Equal(t, model.DeliveryPending, r.Status)
		assert.Equal(t, 0, r.Attempt)
	}
}

// TestEventDelivery_ClaimDueLifecycle claim→mark 全流程:
// 未到点不可认领;到点可认领(attempt+1);失败到预算 ⇒ exhausted;
// exhausted 不可再认领;人工重置后恢复。
func TestEventDelivery_ClaimDueLifecycle(t *testing.T) {
	d := setupDeliveryTestDB(t)
	ctx := context.Background()
	now := time.Now()
	require.NoError(t, d.EnsureRows(ctx, 1, []string{"notify:x"}))

	rows, _ := d.ListByEvent(ctx, 1)
	id := rows[0].ID

	// claim #1:立即可投
	claimed, err := d.ClaimDue(ctx, id, now, 30*time.Second)
	require.NoError(t, err)
	require.True(t, claimed)

	// 失败(attempt=1 < Max):仍 pending,退避时间已预写
	require.NoError(t, d.MarkResult(ctx, id, 1, false, "channel 500"))
	rows, _ = d.ListByEvent(ctx, 1)
	assert.Equal(t, model.DeliveryPending, rows[0].Status)
	assert.Equal(t, 1, rows[0].Attempt)
	assert.Equal(t, "channel 500", rows[0].LastError)
	require.NotNil(t, rows[0].NextAttemptAt)
	assert.True(t, rows[0].NextAttemptAt.After(now), "退避 not-before 必须预写")

	// 未到点不可认领
	claimed, err = d.ClaimDue(ctx, id, now, time.Second)
	require.NoError(t, err)
	assert.False(t, claimed, "退避期内不得认领")

	// 到点可认领,连续失败至预算耗尽(零退避:上一轮预写的 not-before
	// 不会被本轮再滚远,保证循环内每轮都可认领)
	for i := 2; i <= model.MaxDeliveryAttempts; i++ {
		claimed, err = d.ClaimDue(ctx, id, now.Add(time.Hour), 0)
		require.NoError(t, err)
		require.True(t, claimed, "attempt %d 应可认领", i)
		require.NoError(t, d.MarkResult(ctx, id, i, false, "channel 500"))
	}
	rows, _ = d.ListByEvent(ctx, 1)
	assert.Equal(t, model.DeliveryExhausted, rows[0].Status, "预算耗尽 ⇒ 人工可见终态")

	// exhausted 不可再认领
	claimed, err = d.ClaimDue(ctx, id, now.Add(2*time.Hour), time.Second)
	require.NoError(t, err)
	assert.False(t, claimed)

	// 人工处置重置
	reset, err := d.ResetExhausted(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), reset)
	rows, _ = d.ListByEvent(ctx, 1)
	assert.Equal(t, model.DeliveryPending, rows[0].Status)
	assert.Equal(t, 0, rows[0].Attempt)
	assert.Nil(t, rows[0].NextAttemptAt)
}

// TestEventDelivery_ClaimDueSingleWinner 并发 claim 单胜者(#55:确定性
// 并发测试):N 实例同时重试同一投递,恰好一个抢到。
func TestEventDelivery_ClaimDueSingleWinner(t *testing.T) {
	d := setupDeliveryTestDB(t)
	ctx := context.Background()
	require.NoError(t, d.EnsureRows(ctx, 2, []string{"notify:x"}))
	rows, _ := d.ListByEvent(ctx, 2)
	id := rows[0].ID

	const n = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	winners := make(chan bool, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			claimed, err := d.ClaimDue(ctx, id, time.Now(), time.Minute)
			errs <- err
			winners <- claimed
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	close(winners)
	for err := range errs {
		require.NoError(t, err)
	}
	won := 0
	for w := range winners {
		if w {
			won++
		}
	}
	assert.Equal(t, 1, won, "并发认领必须单胜者")
	rows, _ = d.ListByEvent(ctx, 2)
	assert.Equal(t, 1, rows[0].Attempt)
}

// TestEventDelivery_MarkResultTerminalOnly 成功确认只写 pending 行:
// 终态行(succeeded)不被后续 MarkResult 复写。
func TestEventDelivery_MarkResultTerminalOnly(t *testing.T) {
	d := setupDeliveryTestDB(t)
	ctx := context.Background()
	require.NoError(t, d.EnsureRows(ctx, 3, []string{"notify:x"}))
	rows, _ := d.ListByEvent(ctx, 3)
	id := rows[0].ID

	_, err := d.ClaimDue(ctx, id, time.Now(), time.Second)
	require.NoError(t, err)
	require.NoError(t, d.MarkResult(ctx, id, 1, true, ""))
	// 迟到的重复确认(另一实例)不得把终态打回
	require.NoError(t, d.MarkResult(ctx, id, 1, false, "late duplicate"))

	rows, _ = d.ListByEvent(ctx, 3)
	assert.Equal(t, model.DeliverySucceeded, rows[0].Status)
}

// TestEventDelivery_DeliveryCounts 观测计数:pending / exhausted / stalled。
func TestEventDelivery_DeliveryCounts(t *testing.T) {
	d := setupDeliveryTestDB(t)
	ctx := context.Background()
	require.NoError(t, d.EnsureRows(ctx, 1, []string{"a", "b"}))
	require.NoError(t, d.EnsureRows(ctx, 2, []string{"a"}))

	rows, _ := d.ListByEvent(ctx, 1)
	_, err := d.ClaimDue(ctx, rows[0].ID, time.Now(), time.Second)
	require.NoError(t, err)
	require.NoError(t, d.MarkResult(ctx, rows[0].ID, 1, true, ""))
	_, err = d.ClaimDue(ctx, rows[1].ID, time.Now(), time.Second)
	require.NoError(t, err)
	for i := 1; i <= model.MaxDeliveryAttempts; i++ {
		_, err := d.ClaimDue(ctx, rows[1].ID, time.Now().Add(time.Hour), time.Second)
		require.NoError(t, err)
		require.NoError(t, d.MarkResult(ctx, rows[1].ID, i, false, "down"))
	}
	// 事件 2 的行拨老 ⇒ stalled
	require.NoError(t, d.db.Model(&model.EventDelivery{}).
		Where("event_id = ?", 2).Update("updated_at", time.Now().Add(-time.Hour)).Error)

	pending, exhausted, stalled, err := d.DeliveryCounts(ctx, 15*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, int64(1), pending)
	assert.Equal(t, int64(1), exhausted)
	assert.Equal(t, int64(1), stalled)
}

// TestEventDelivery_CleanupTerminal 终态行保留期清理;pending/exhausted 重置后保留。
func TestEventDelivery_CleanupTerminal(t *testing.T) {
	d := setupDeliveryTestDB(t)
	ctx := context.Background()
	require.NoError(t, d.EnsureRows(ctx, 1, []string{"a", "b"}))
	rows, _ := d.ListByEvent(ctx, 1)
	_, err := d.ClaimDue(ctx, rows[0].ID, time.Now(), time.Second)
	require.NoError(t, err)
	require.NoError(t, d.MarkResult(ctx, rows[0].ID, 1, true, ""))

	// 拨老 succeeded 行,另一行保持 pending
	require.NoError(t, d.db.Model(&model.EventDelivery{}).
		Where("id = ?", rows[0].ID).Update("updated_at", time.Now().Add(-2*time.Hour)).Error)

	removed, err := d.CleanupTerminal(ctx, time.Hour)
	require.NoError(t, err)
	assert.Equal(t, int64(1), removed)
	left, err := d.ListByEvent(ctx, 1)
	require.NoError(t, err)
	require.Len(t, left, 1)
	assert.Equal(t, model.DeliveryPending, left[0].Status)
}
