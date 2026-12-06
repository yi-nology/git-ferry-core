package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestListBundlesForRPOCache TD-5:bundle 列表按目录快照缓存,
// TTL 内不重复 stat;主动失效后立刻看到新文件。
func TestListBundlesForRPOCache(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600))
	}
	write("task-a-1.bundle")
	write("task-b-1.bundle")

	svc := &Service{}
	first, err := svc.listBundlesForRPO(dir)
	require.NoError(t, err)
	require.Len(t, first, 2)

	// 缓存窗口内新增文件:仍读到 2 条(证明走了缓存)。
	write("task-c-1.bundle")
	second, err := svc.listBundlesForRPO(dir)
	require.NoError(t, err)
	assert.Len(t, second, 2, "TTL 内应复用目录快照")

	// 不同目录不串缓存。
	other := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(other, "x.bundle"), []byte("x"), 0o600))
	third, err := svc.listBundlesForRPO(other)
	require.NoError(t, err)
	assert.Len(t, third, 1)

	// 主动失效(清理等写路径)后重新扫描。
	svc.invalidateRPOCache()
	fourth, err := svc.listBundlesForRPO(dir)
	require.NoError(t, err)
	assert.Len(t, fourth, 3, "失效后必须看到新增文件")

	// TTL 过期自动失效。
	svc.rpoCacheMu.Lock()
	svc.rpoCache.at = time.Now().Add(-2 * rpoBundleCacheTTL)
	svc.rpoCacheMu.Unlock()
	write("task-d-1.bundle")
	fifth, err := svc.listBundlesForRPO(dir)
	require.NoError(t, err)
	assert.Len(t, fifth, 4, "TTL 过期后必须重新扫描")
}
