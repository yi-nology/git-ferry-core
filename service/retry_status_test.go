package service

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/yi-nology/git-ferry-core/model"
)

// TestShouldRetry_FourValueSemantics #56:自动重试只对真 failed 放行。
// unknown 先对账(TriggerReconcileOnce),partial 不整体重跑 ——
// 反向验证:把 ShouldRetry 的 status 闸改回放行一切,本用例变红。
func TestShouldRetry_FourValueSemantics(t *testing.T) {
	tracker := NewRetryTracker(0)
	policy := AutoRetryPolicy{MaxAutoRetries: 3}

	cases := []struct {
		name       string
		status     string
		wantRetry  bool
		wantReason string
	}{
		// chain 未注入时预算/冷却检查被跳过 ⇒ failed 直接放行(Retry=true),
		// 证明 status 闸只拦非 failed;真实预算链路由既有链测试覆盖。
		{"failed 放行(不被 status 闸拦下)", model.StatusFailed, true, ""},
		{"unknown 拦下:先对账", model.StatusUnknown, false, "run unknown: reconcile first, no blind retry"},
		{"partial 拦下:不整体重跑", model.StatusPartial, false, "run partial: review failed steps, no blanket retry"},
		{"running 拦下", model.StatusRunning, false, "run not failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := &model.SyncRun{ID: 1, TaskKey: "t", Status: tc.status}
			d := tracker.ShouldRetry(run, policy)
			assert.Equal(t, tc.wantRetry, d.Retry)
			if tc.wantReason != "" {
				assert.Equal(t, tc.wantReason, d.Reason)
			}
		})
	}
}
