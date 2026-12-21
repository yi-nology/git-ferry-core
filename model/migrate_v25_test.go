package model

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMigrationV25CreatesTablesAndColumns(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&MigrationMapping{}))

	var v25 *Migration
	for i := range migrations {
		if migrations[i].Version == 25 {
			v25 = &migrations[i]
			break
		}
	}
	require.NotNil(t, v25, "v25 migration must exist")
	require.NoError(t, v25.Apply(db))

	for _, m := range []any{
		&MigrationCampaign{}, &MigrationRepo{}, &MigrationRun{}, &MigrationEventJob{}, &MigrationMapping{},
	} {
		require.True(t, db.Migrator().HasTable(m), "table missing for %T", m)
	}
	require.True(t, db.Migrator().HasColumn(&MigrationMapping{}, "campaign_id"))

	// 迁移可重复执行(幂等),不因已存在表/列失败。
	require.NoError(t, v25.Apply(db))
}
