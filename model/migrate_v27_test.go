package model

import (
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func findV28Migration(t *testing.T) *Migration {
	t.Helper()
	for i := range migrations {
		if migrations[i].Version == 28 {
			return &migrations[i]
		}
	}
	t.Fatal("v28 migration must exist")
	return nil
}

func findV27Migration(t *testing.T) *Migration {
	t.Helper()
	for i := range migrations {
		if migrations[i].Version == 27 {
			return &migrations[i]
		}
	}
	t.Fatal("v27 migration must exist")
	return nil
}

// TestMigrationV27LegacyUpgradeCreatesWaiversAndWatermark 旧库(无 migration_waivers、
// migration_repos 缺 event_watermark)升级 v27:建表/补列/补唯一索引,存量行保留。
func TestMigrationV27LegacyUpgradeCreatesWaiversAndWatermark(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "v27-legacy.db")), &gorm.Config{})
	require.NoError(t, err)

	// 模拟旧 schema:migration_repos 没有 event_watermark 列(手工建表)。
	require.NoError(t, db.Exec(`CREATE TABLE migration_repos (
		id integer PRIMARY KEY AUTOINCREMENT,
		campaign_id integer NOT NULL,
		source_repo_key varchar(255) NOT NULL,
		target_repo_key varchar(255),
		target_owner varchar(200) NOT NULL,
		target_name varchar(200) NOT NULL,
		state varchar(20) NOT NULL DEFAULT 'pending',
		sync_task_key varchar(64),
		wiki_sync_task_key varchar(64),
		source_webhook_id integer,
		seed_strategy_used varchar(32),
		metadata_watermark text,
		parity text,
		parity_checked_at datetime,
		target_writable integer NOT NULL DEFAULT 0,
		source_frozen_at datetime,
		last_error text,
		created_at datetime,
		updated_at datetime
	)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO migration_repos
		(campaign_id, source_repo_key, target_owner, target_name, state, metadata_watermark)
		VALUES (1, 'acme/src', 'dst', 'src', 'dual_write', 'cursor-1')`).Error)

	require.False(t, db.Migrator().HasTable(&MigrationWaiver{}))
	require.False(t, db.Migrator().HasColumn(&MigrationRepo{}, "event_watermark"))

	v27 := findV27Migration(t)
	require.NoError(t, v27.Apply(db))

	require.True(t, db.Migrator().HasTable(&MigrationWaiver{}))
	for _, col := range []string{"repo_id", "campaign_id", "category", "key", "reason", "waived_by", "created_at"} {
		require.True(t, db.Migrator().HasColumn(&MigrationWaiver{}, col), "missing column %s", col)
	}
	require.True(t, db.Migrator().HasIndex(&MigrationWaiver{}, "uk_migration_waivers_key"))
	require.Equal(t, 1, sqliteIndexesOnColumn(t, db, TableMigrationWaivers, "repo_id"),
		"migration_waivers must have exactly one index covering repo_id")

	require.True(t, db.Migrator().HasColumn(&MigrationRepo{}, "event_watermark"))

	// 存量行原样保留,新列默认 0。
	var row MigrationRepo
	require.NoError(t, db.Where("source_repo_key = ?", "acme/src").First(&row).Error)
	require.Equal(t, MigrationPhaseDualWrite, row.State)
	require.Equal(t, "cursor-1", row.MetadataWatermark)
	require.EqualValues(t, 0, row.EventWatermark)

	// 唯一索引 (repo_id, category, key) 真实生效。
	w := MigrationWaiver{RepoID: row.ID, Category: "field", Key: "labels", Reason: "accepted"}
	require.NoError(t, db.Create(&w).Error)
	dup := MigrationWaiver{RepoID: row.ID, Category: "field", Key: "labels"}
	require.Error(t, db.Create(&dup).Error)

	// 重复 Apply 幂等:不重复建索引、不因已存在对象失败。
	require.NoError(t, v27.Apply(db))
	require.Equal(t, 1, sqliteIndexesOnColumn(t, db, TableMigrationWaivers, "repo_id"))
	var cnt int64
	require.NoError(t, db.Model(&MigrationWaiver{}).Count(&cnt).Error)
	require.EqualValues(t, 1, cnt)
}

// TestMigrationV27FreshAutoMigrate 全新安装:allModels AutoMigrate 后的 schema
// 与 v27 期望一致(列/表/索引已在),v27 Apply 幂等。
func TestMigrationV27FreshAutoMigrate(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&MigrationWaiver{}, &MigrationRepo{}, &MigrationCampaign{}))

	require.True(t, db.Migrator().HasTable(&MigrationWaiver{}))
	require.True(t, db.Migrator().HasColumn(&MigrationRepo{}, "event_watermark"))
	require.True(t, db.Migrator().HasIndex(&MigrationWaiver{}, "uk_migration_waivers_key"))

	v27 := findV27Migration(t)
	require.NoError(t, v27.Apply(db))
	require.Equal(t, 1, sqliteIndexesOnColumn(t, db, TableMigrationWaivers, "repo_id"))
}
