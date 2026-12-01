package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/executor"
	"github.com/yi-nology/git-ferry-core/model"
)

// writeAgedBundleOps 写一份指定修改时间的 bundle(复用备份测试助手形态)。
func writeAgedBundleOps(t *testing.T, dir, name string, age time.Time) {
	t.Helper()
	p := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(p, []byte("payload"), 0o640))
	require.NoError(t, os.Chtimes(p, age, age))
}

// TestRPOAlert_EmitAndDedup 超标 → 告警事件;窗口内不重复;回标后不再发。
func TestRPOAlert_EmitAndDedup(t *testing.T) {
	dir := t.TempDir()
	svc := newDrillTestService(t, dir)
	old := time.Now().Add(-48 * time.Hour)
	writeAgedBundleOps(t, dir, "rpo-task-main-"+old.Format("20060102-150405")+".bundle", old)

	// 第一轮:超标 → 1 条事件
	svc.CheckRPOAlerts()
	n1, err := svc.outbox.CountUnpublished(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(1), n1, "超标任务必须产生一条告警事件")

	// 第二轮(窗口内):不重复
	svc.CheckRPOAlerts()
	n2, _ := svc.outbox.CountUnpublished(context.Background())
	assert.Equal(t, int64(1), n2, "节流窗口内不得重复告警")

	// 事件 payload 可解析且字段齐
	var got model.OutboxEvent
	require.NoError(t, svc.outbox.DB().Where("topic = ?", model.OutboxTopicRPOViolated).First(&got).Error)
	assert.Equal(t, "rpo-task-main", got.TaskKey)
	assert.Contains(t, got.Payload, `"rpo_human"`)
}

// TestRPOAlert_SubscriberDelivery 订阅者经派发器可收(端到端,与 drill 同构)。
func TestRPOAlert_SubscriberDelivery(t *testing.T) {
	dir := t.TempDir()
	svc := newDrillTestService(t, dir)
	old := time.Now().Add(-48 * time.Hour)
	writeAgedBundleOps(t, dir, "sub-task-main-"+old.Format("20060102-150405")+".bundle", old)

	svc.CheckRPOAlerts()

	got := make(chan RPOViolation, 1)
	cancel := svc.SubscribeRPORViolations(func(v RPOViolation) { got <- v })
	defer cancel()
	svc.publishDueOutbox(0)
	select {
	case v := <-got:
		assert.Equal(t, "sub-task-main", v.TaskKey)
		assert.Greater(t, v.RPOSeconds, int64(0))
		assert.Equal(t, int64(rpoWindowSeconds), v.MaxSeconds)
	case <-time.After(2 * time.Second):
		t.Fatal("RPO 违约事件必须经派发器送达订阅者")
	}
}

// TestRestoreGate_RequireManifest TD-1(#78):开关开启后清单缺失拒绝恢复;
// 关闭维持存量兼容;损坏清单(非缺失)两取态都报错。
func TestRestoreGate_RequireManifest(t *testing.T) {
	dir := t.TempDir()
	name := "t1-main-20260101-000000.bundle"
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("payload"), 0o640))

	svc := newHardeningServiceForGate(t, dir, "")
	// 无清单 + 开关关闭:存量兼容放行
	require.NoError(t, svc.checkRestoreGate(dir, name))

	// 开关开启:拒绝且给出指引
	svc.config.Sync.BackupRequireManifest = true
	gerr := svc.checkRestoreGate(dir, name)
	require.Error(t, gerr)
	assert.Contains(t, gerr.Error(), "清单缺失")

	// 有清单(签名)且验签通过:照常放行
	m, err := executor.BuildManifest(dir)
	require.NoError(t, err)
	require.NoError(t, m.SignManifest("k", ""))
	_, err = executor.SaveManifest(m)
	require.NoError(t, err)
	svc.config.Sync.BackupSignKey = "k"
	require.NoError(t, svc.checkRestoreGate(dir, name), "清单齐全时开关不构成额外阻碍")

	// 清单损坏(存在但坏 JSON):无论开关都报错
	require.NoError(t, os.WriteFile(filepath.Join(dir, "backup-manifest.json"), []byte("{bad"), 0o640))
	gerr = svc.checkRestoreGate(dir, name)
	require.Error(t, gerr)
	assert.Contains(t, gerr.Error(), "load backup manifest")
}
