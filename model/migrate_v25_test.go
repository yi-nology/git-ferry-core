package model

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func findV25Migration(t *testing.T) *Migration {
	t.Helper()
	for i := range migrations {
		if migrations[i].Version == 25 {
			return &migrations[i]
		}
	}
	t.Fatal("v25 migration must exist")
	return nil
}

// sqliteIndexesOnColumn 统计 sqlite 表上包含指定列（含单列/复合）的索引数量。
func sqliteIndexesOnColumn(t *testing.T, db *gorm.DB, table, column string) int {
	t.Helper()
	type indexListRow struct {
		Seq     int    `gorm:"column:seq"`
		Name    string `gorm:"column:name"`
		Unique  int    `gorm:"column:unique"`
		Origin  string `gorm:"column:origin"`
		Partial int    `gorm:"column:partial"`
	}
	type indexInfoRow struct {
		Seqno int    `gorm:"column:seqno"`
		Cid   int    `gorm:"column:cid"`
		Name  string `gorm:"column:name"`
	}
	var idxs []indexListRow
	require.NoError(t, db.Raw(fmt.Sprintf("PRAGMA index_list('%s')", table)).Scan(&idxs).Error)
	count := 0
	for _, idx := range idxs {
		var cols []indexInfoRow
		safeName := strings.ReplaceAll(idx.Name, "'", "''")
		require.NoError(t, db.Raw(fmt.Sprintf("PRAGMA index_info('%s')", safeName)).Scan(&cols).Error)
		for _, c := range cols {
			if c.Name == column {
				count++
				break
			}
		}
	}
	return count
}

func TestMigrationV25CreatesTablesAndColumns(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&MigrationMapping{}))

	v25 := findV25Migration(t)
	require.NoError(t, v25.Apply(db))

	for _, m := range []any{
		&MigrationCampaign{}, &MigrationRepo{}, &MigrationRun{}, &MigrationEventJob{}, &MigrationMapping{},
	} {
		require.True(t, db.Migrator().HasTable(m), "table missing for %T", m)
	}
	require.True(t, db.Migrator().HasColumn(&MigrationMapping{}, "campaign_id"))
	// 迁移可重复执行(幂等),不因已存在表/列失败。
	require.NoError(t, v25.Apply(db))
	// v28 把 campaign_id 并入唯一身份索引后,旧单列索引被移除。
	v28 := findV28Migration(t)
	require.NoError(t, v28.Apply(db))
	require.True(t, db.Migrator().HasIndex(&MigrationMapping{}, "uk_migration_mappings_source"))
	require.Equal(t, 1, sqliteIndexesOnColumn(t, db, TableMigrationMappings, "campaign_id"),
		"campaign_id must have exactly one index (fresh schema after v28)")
	require.NoError(t, v28.Apply(db))
	require.Equal(t, 1, sqliteIndexesOnColumn(t, db, TableMigrationMappings, "campaign_id"))
}

// TestMigrationV25LegacyUpgradePreservesRows 旧版 migration_mappings(v13 建表,无 campaign_id)
// 升级 v25:补列/补索引,既有行原样保留。
func TestMigrationV25LegacyUpgradePreservesRows(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "legacy.db")), &gorm.Config{})
	require.NoError(t, err)

	require.NoError(t, db.Exec(`CREATE TABLE migration_mappings (
		id integer PRIMARY KEY AUTOINCREMENT,
		source_platform varchar(32) NOT NULL,
		source_repo varchar(255) NOT NULL,
		object_type varchar(32) NOT NULL,
		source_number varchar(64) NOT NULL,
		target_platform varchar(32),
		target_repo varchar(255),
		target_number varchar(64),
		source_updated_at datetime,
		content_fingerprint varchar(64),
		status varchar(20) NOT NULL,
		last_error text,
		migrated_at datetime,
		created_at datetime,
		updated_at datetime
	)`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX uk_migration_mappings_source ON migration_mappings
		(source_platform, source_repo, object_type, source_number)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO migration_mappings
		(source_platform, source_repo, object_type, source_number, target_platform, target_repo, target_number, status)
		VALUES ('github', 'acme/src', 'issue', '7', 'gitlab', 'acme/dst', '42', 'migrated')`).Error)

	require.False(t, db.Migrator().HasColumn(&MigrationMapping{}, "campaign_id"))

	v25 := findV25Migration(t)
	require.NoError(t, v25.Apply(db))

	require.True(t, db.Migrator().HasColumn(&MigrationMapping{}, "campaign_id"))
	require.True(t, db.Migrator().HasIndex(&MigrationMapping{}, "idx_migration_mappings_campaign"))
	// v28:把旧四元组唯一索引替换为含 campaign_id 的五元组并移除冗余单列索引。
	require.NoError(t, findV28Migration(t).Apply(db))
	require.True(t, db.Migrator().HasIndex(&MigrationMapping{}, "uk_migration_mappings_source"))
	require.Equal(t, 1, sqliteIndexesOnColumn(t, db, TableMigrationMappings, "campaign_id"),
		"legacy upgrade+v28 must leave exactly one campaign_id index")
	// 重复 Apply 幂等。
	require.NoError(t, findV28Migration(t).Apply(db))

	var row MigrationMapping
	require.NoError(t, db.Where("source_number = ?", "7").First(&row).Error)
	require.Equal(t, "github", row.SourcePlatform)
	require.Equal(t, "acme/src", row.SourceRepo)
	require.Equal(t, "42", row.TargetNumber)
	require.Equal(t, MigrationMappingMigrated, row.Status)
	require.EqualValues(t, 0, row.CampaignID)

	// v28 重复 Apply 幂等(已在上面验证);此处不再重跑 v25,避免人为重建旧单列索引。
	require.NoError(t, findV28Migration(t).Apply(db))
	require.Equal(t, 1, sqliteIndexesOnColumn(t, db, TableMigrationMappings, "campaign_id"))
}
