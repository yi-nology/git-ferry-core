package executor

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRetentionPolicyDecision TD-6:统一删除判据的语义矩阵。
func TestRetentionPolicyDecision(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	protectedSince := now.AddDate(0, 0, -7)

	tests := []struct {
		name   string
		policy RetentionPolicy
		rank   int
		mod    time.Time
		del    bool
		reason string
	}{
		{name: "legal hold 冻结一切", policy: RetentionPolicy{Keep: 1, Retention: time.Hour, LegalHold: true}, rank: 5, mod: now.AddDate(0, 0, -100), del: false, reason: "legal_hold"},
		{name: "protected 窗口内不删", policy: RetentionPolicy{Keep: 1, ProtectedSince: &protectedSince}, rank: 5, mod: now.AddDate(0, 0, -2), del: false, reason: "protected"},
		{name: "keep 内保留", policy: RetentionPolicy{Keep: 3}, rank: 2, mod: now.AddDate(0, 0, -100), del: false, reason: "within_keep"},
		{name: "超 keep 且无 retention ⇒ 删", policy: RetentionPolicy{Keep: 3}, rank: 3, mod: now.AddDate(0, 0, -1), del: true, reason: "expired"},
		{name: "retention 未到不删", policy: RetentionPolicy{Retention: 7 * 24 * time.Hour}, rank: 0, mod: now.AddDate(0, 0, -1), del: false, reason: "within_retention"},
		{name: "retention 已过删", policy: RetentionPolicy{Retention: 7 * 24 * time.Hour}, rank: 0, mod: now.AddDate(0, 0, -10), del: true, reason: "expired"},
		{
			name:   "keep+retention 取更严者:超 keep 但未过期 ⇒ 保留",
			policy: RetentionPolicy{Keep: 1, Retention: 7 * 24 * time.Hour},
			rank:   1, mod: now.AddDate(0, 0, -2), del: false, reason: "within_retention",
		},
		{
			name:   "keep+retention 取更严者:已过期但在 keep 内 ⇒ 保留",
			policy: RetentionPolicy{Keep: 3, Retention: 7 * 24 * time.Hour},
			rank:   1, mod: now.AddDate(0, 0, -30), del: false, reason: "within_keep",
		},
		{name: "无策略不删", policy: RetentionPolicy{}, rank: 99, mod: now.AddDate(0, 0, -100), del: false, reason: "no_policy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			del, reason := tt.policy.DeleteDecision(tt.rank, tt.mod, now)
			assert.Equal(t, tt.del, del)
			assert.Equal(t, tt.reason, reason)
		})
	}
}

// TestRotateBundles_KeepAndRetentionIntersection 轮转也遵守「取更严者」:
// 超出 keep 但仍在 retention 内的最新文件保留,更老的删除。
func TestRotateBundles_KeepAndRetentionIntersection(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	writeBundle(t, dir, "t1-main-"+now.AddDate(0, 0, -30).Format("20060102-150405")+".bundle", now.AddDate(0, 0, -30))
	writeBundle(t, dir, "t1-main-"+now.AddDate(0, 0, -5).Format("20060102-150405")+".bundle", now.AddDate(0, 0, -5))
	writeBundle(t, dir, "t1-main-"+now.AddDate(0, 0, -1).Format("20060102-150405")+".bundle", now.AddDate(0, 0, -1))

	policy := RetentionPolicy{Keep: 1, Retention: 7 * 24 * time.Hour}
	removed, protected, err := rotateBundles(dir, "t1", policy)
	require.NoError(t, err)
	assert.Equal(t, 1, removed, "只删既超 keep 又超 retention 的 30d 那份")
	assert.Zero(t, protected)

	left, err := ListBundles(dir, "t1")
	require.NoError(t, err)
	assert.Len(t, left, 2, "最新的（keep）+ 5d 的（retention 内）都保留")
}
