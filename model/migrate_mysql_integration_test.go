//go:build integration

package model

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// openMySQLTestDB 复用基准容器的 DSN(GITFERRY_BENCH_MYSQL_DSN);未设置则跳过。
func openMySQLTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("GITFERRY_BENCH_MYSQL_DSN")
	if dsn == "" {
		t.Skip("GITFERRY_BENCH_MYSQL_DSN 未设置,跳过真实 MySQL 迁移测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

// TestMySQLMigrationV24BackfillsAttemptTaskKey v24 的回填 SQL 在真实 MySQL
// (相关子查询 + COALESCE)上必须生效 —— sqlite 通过不代表 MySQL 通过。
func TestMySQLMigrationV24BackfillsAttemptTaskKey(t *testing.T) {
	db := openMySQLTestDB(t)
	require.NoError(t, db.AutoMigrate(&ExecutionJob{}, &ExecutionAttempt{}))
	require.NoError(t, db.Exec("DELETE FROM execution_attempts").Error)
	require.NoError(t, db.Exec("DELETE FROM execution_jobs").Error)

	job := ExecutionJob{
		TaskKey: "legacy-mysql-task", Trigger: "manual", Status: JobStatusPending,
		QueuedAt: time.Now(),
	}
	require.NoError(t, db.Create(&job).Error)
	attempt := ExecutionAttempt{
		JobID: job.ID, AttemptNo: 1, WorkerID: "worker-a",
		StartedAt: time.Now(), Result: AttemptRunning,
	}
	require.NoError(t, db.Create(&attempt).Error)
	// 模拟迁移前的旧行(无 task_key)。
	require.NoError(t, db.Model(&ExecutionAttempt{}).Where("id = ?", attempt.ID).
		Update("task_key", "").Error)

	var v24 *Migration
	for i := range migrations {
		if migrations[i].Version == 24 {
			v24 = &migrations[i]
			break
		}
	}
	require.NotNil(t, v24, "v24 迁移必须存在")
	require.NoError(t, v24.Apply(db))

	var got ExecutionAttempt
	require.NoError(t, db.First(&got, attempt.ID).Error)
	require.Equal(t, "legacy-mysql-task", got.TaskKey)
}

// TestMySQLMigrationV23LoginThrottleSchema v23 在真实 MySQL 上建表 +
// (scope,key_hash) 唯一索引生效(重复行被拒)。
func TestMySQLMigrationV23LoginThrottleSchema(t *testing.T) {
	db := openMySQLTestDB(t)
	require.NoError(t, db.AutoMigrate(&LoginThrottle{}))
	require.NoError(t, db.Exec("DELETE FROM login_throttles").Error)

	row := LoginThrottle{Scope: LoginThrottleScopeIP, KeyHash: "deadbeef", WindowStart: time.Now()}
	require.NoError(t, db.Create(&row).Error)
	dup := LoginThrottle{Scope: LoginThrottleScopeIP, KeyHash: "deadbeef", WindowStart: time.Now()}
	require.Error(t, db.Create(&dup).Error, "唯一索引必须拒绝重复 (scope,key_hash)")
}
