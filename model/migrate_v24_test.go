package model

import (
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestMigrationV24BackfillsAttemptTaskKey TD-9:存量尝试行必须从
// execution_jobs 回填 task_key(作业删除后仍能按任务聚合)。
func TestMigrationV24BackfillsAttemptTaskKey(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&ExecutionJob{}, &ExecutionAttempt{}))

	job := ExecutionJob{
		TaskKey: "legacy-task", Trigger: "manual", Status: JobStatusPending,
		QueuedAt: time.Now(),
	}
	require.NoError(t, db.Create(&job).Error)
	attempt := ExecutionAttempt{
		JobID: job.ID, AttemptNo: 1, WorkerID: "worker-a",
		StartedAt: time.Now(), Result: AttemptRunning,
	}
	require.NoError(t, db.Create(&attempt).Error)
	require.Empty(t, attempt.TaskKey)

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
	require.Equal(t, "legacy-task", got.TaskKey)
}

// TestMigrationV24LeavesUnlinkedAttemptsEmpty 关联不到作业的行留空,
// 不阻塞迁移(作业可能已按 7 天保留期清理)。
func TestMigrationV24LeavesUnlinkedAttemptsEmpty(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&ExecutionJob{}, &ExecutionAttempt{}))

	orphan := ExecutionAttempt{
		JobID: 999, AttemptNo: 1, WorkerID: "worker-a",
		StartedAt: time.Now(), Result: AttemptRunning,
	}
	require.NoError(t, db.Create(&orphan).Error)

	for i := range migrations {
		if migrations[i].Version == 24 {
			require.NoError(t, migrations[i].Apply(db))
		}
	}
	var got ExecutionAttempt
	require.NoError(t, db.First(&got, orphan.ID).Error)
	require.Empty(t, got.TaskKey)
}
