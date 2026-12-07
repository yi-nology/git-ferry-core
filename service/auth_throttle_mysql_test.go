//go:build integration

package service

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yi-nology/git-ferry-core/model"
)

func openThrottleMySQL(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("GITFERRY_BENCH_MYSQL_DSN")
	if dsn == "" {
		t.Skip("GITFERRY_BENCH_MYSQL_DSN 未设置,跳过真实 MySQL 登录限流测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(16)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.LoginThrottle{}))
	require.NoError(t, db.Exec("DELETE FROM login_throttles").Error)
	return db
}

// TestMySQLAuthThrottleSharedAcrossInstances 真实 MySQL 上验证跨实例语义
// (sqlite 单写者测不到 FOR UPDATE 路径)。
func TestMySQLAuthThrottleSharedAcrossInstances(t *testing.T) {
	db := openThrottleMySQL(t)
	ctx := context.Background()
	svcA := NewAuthService(db)
	svcB := NewAuthService(db)
	p := LoginThrottlePolicy{MaxFailures: 3, Window: 15 * time.Minute, IPPerMinute: 30}

	for i := 0; i < 3; i++ {
		require.NoError(t, svcA.LoginFailed(ctx, "alice", "10.8.0.1", p))
	}
	res, err := svcB.LoginAllowed(ctx, "alice", "10.8.0.1", p)
	require.NoError(t, err)
	require.False(t, res.Allowed, "A 记的失败必须在 B 的判定里生效(共享 DB)")
	require.Positive(t, res.RetryAfter)

	require.NoError(t, svcA.LoginSucceeded(ctx, "alice", "10.8.0.1"))
	res, err = svcB.LoginAllowed(ctx, "alice", "10.8.0.1", p)
	require.NoError(t, err)
	require.True(t, res.Allowed, "成功登录必须跨实例清零")
}

// TestMySQLAuthThrottleConcurrentFailuresNoLostUpdates 同键并发失败:
// MySQL FOR UPDATE 串行化后计数不得丢(20 次全部记账)。
func TestMySQLAuthThrottleConcurrentFailuresNoLostUpdates(t *testing.T) {
	db := openThrottleMySQL(t)
	ctx := context.Background()
	svc := NewAuthService(db)
	p := LoginThrottlePolicy{MaxFailures: 100, Window: 15 * time.Minute, IPPerMinute: 1000}

	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := svc.LoginFailed(ctx, "bob", "10.8.0.2", p); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	var row model.LoginThrottle
	require.NoError(t, db.Where("scope = ? AND key_hash = ?",
		model.LoginThrottleScopeUserIP, loginThrottleKey("bob", "10.8.0.2")).First(&row).Error)
	require.Equal(t, n, row.Count, "并发失败计数不得丢更新(FOR UPDATE 串行化)")
}
