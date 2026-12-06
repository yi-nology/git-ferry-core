package executor

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRotateBundles_ProtectedWindow 轮转保留期锁定(#59):窗口内文件
// 不删并计数(宁可超 keep,不可破保留期)。
func TestRotateBundles_ProtectedWindow(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old := now.AddDate(0, 0, -40)
	for i, ts := range []time.Time{old, old.Add(time.Hour), now.AddDate(0, 0, -2)} {
		name := "t1-main-" + ts.Format("20060102-150405") + ".bundle"
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte{byte('a' + i)}, 0o640))
		require.NoError(t, os.Chtimes(p, ts, ts))
	}

	// 无锁定:keep=1 ⇒ 删 2 份
	removed, protected, err := rotateBundles(dir, "t1", RetentionPolicy{Keep: 1})
	require.NoError(t, err)
	assert.Equal(t, 2, removed)
	assert.Equal(t, 0, protected)
	left, err := ListBundles(dir, "t1")
	require.NoError(t, err)
	assert.Len(t, left, 1)
}

// TestRotateBundles_ProtectedSkipsWithinWindow 独立目录:锁定窗口内
// 的文件跳过轮转(宁可超 keep,不可破保留期)。
func TestRotateBundles_ProtectedSkipsWithinWindow(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old := now.AddDate(0, 0, -40)
	for i, ts := range []time.Time{old, old.Add(time.Hour)} {
		name := "t1-main-" + ts.Format("20060102-150405") + ".bundle"
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte{byte('a' + i)}, 0o640))
		require.NoError(t, os.Chtimes(p, ts, ts))
	}

	// 4 文件(40d/39d/2d/1d)+ keep=1 ⇒ 候选是除最新外的全部:
	// 40d/39d 照删,2d 在保护窗口内跳过(锁定语义生效点)。
	writeBundle(t, dir, "t1-main-"+now.AddDate(0, 0, -2).Format("20060102-150405")+".bundle", now.AddDate(0, 0, -2))
	writeBundle(t, dir, "t1-main-"+now.AddDate(0, 0, -1).Format("20060102-150405")+".bundle", now.AddDate(0, 0, -1))
	prot := now.AddDate(0, 0, -7)
	removed, protected, err := rotateBundles(dir, "t1", RetentionPolicy{Keep: 1, ProtectedSince: &prot})
	require.NoError(t, err)
	assert.Equal(t, 2, removed, "窗口外的最旧两份照常删")
	assert.Equal(t, 1, protected, "窗口内文件成为候选时必须跳过")
	left, err := ListBundles(dir, "t1")
	require.NoError(t, err)
	assert.Len(t, left, 2, "窗口内文件保留(超 keep 是锁定语义)")
}

func writeBundle(t *testing.T, dir, name string, ts time.Time) {
	t.Helper()
	p := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(p, []byte("x"), 0o640))
	require.NoError(t, os.Chtimes(p, ts, ts))
}
