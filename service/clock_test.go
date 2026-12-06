package service

import (
	"context"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestDBClockSkewSQLite 时钟偏差探测(TD-11):本机 sqlite 应接近 0
// (sqlite strftime 精度到秒,容许 2s)。
func TestDBClockSkewSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	svc := &Service{db: db}
	skew, err := svc.dbClockSkew(context.Background())
	require.NoError(t, err)
	assert.Less(t, skew.Abs(), 2*time.Second, "本机 DB 时钟偏差应远小于告警阈值")
}

// TestHealthCheckMeasuresClockSkewWithoutChangingReadiness 时钟探测挂在
// 健康检查上,但不得把 /health 打成不健康(偏差不是重启能修复的状态)。
func TestHealthCheckMeasuresClockSkewWithoutChangingReadiness(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	svc := &Service{
		config: &Config{},
		db:     db,
		sqlDB:  sqlDB,
	}
	status := svc.HealthCheck()
	assert.Equal(t, "ok", status["database"])
	assert.Equal(t, "not configured", status["redis"])
	assert.Equal(t, "ok", status["service"])
	// 探测失败/超阈值都不应新增非 ok 状态键(TD-11 只做观测)。
	for k, v := range status {
		assert.Truef(t, v == "ok" || v == "not configured",
			"状态 %s=%q 不应因时钟探测变为不健康", k, v)
	}
}

// TestDBClockSkewNoDB 未装配 DB 时返回错误而不是 panic。
func TestDBClockSkewNoDB(t *testing.T) {
	svc := &Service{}
	_, err := svc.dbClockSkew(context.Background())
	require.Error(t, err)
}
