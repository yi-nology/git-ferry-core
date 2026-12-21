package repository

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/yi-nology/git-ferry-core/model"
)

func setupMigrationMappingDB(t *testing.T) *MigrationMappingRepository {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+filepath.Join(t.TempDir(), "map.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.MigrationMapping{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	return NewMigrationMappingRepository(db)
}

// TestMigrationMapping_IdentityIsSourceNumberNotTitle 身份键是
// 平台/仓库/类型/源编号;同标题的不同源编号各占一条映射(#41)。
func TestMigrationMapping_IdentityIsSourceNumberNotTitle(t *testing.T) {
	d := setupMigrationMappingDB(t)

	mk := func(num string) *model.MigrationMapping {
		return &model.MigrationMapping{
			SourcePlatform: "github", SourceRepo: "acme/src", ObjectType: model.MigrationObjectIssue,
			SourceNumber: num, Status: model.MigrationMappingPending,
		}
	}
	created, err := d.CreatePending(mk("1"))
	require.NoError(t, err)
	assert.True(t, created)
	created, err = d.CreatePending(mk("2"))
	require.NoError(t, err)
	assert.True(t, created, "同标题不同编号必须各自建映射")
	created, err = d.CreatePending(mk("1"))
	require.NoError(t, err)
	assert.False(t, created, "同一源编号重复占位必须被唯一键挡住")

	// 回填目标编号与状态。
	m, err := d.Find(0, "github", "acme/src", model.MigrationObjectIssue, "1")
	require.NoError(t, err)
	require.NotNil(t, m)
	m.TargetPlatform = "gitlab"
	m.TargetRepo = "acme/dst"
	m.TargetNumber = "42"
	m.Status = model.MigrationMappingMigrated
	require.NoError(t, d.Save(m))

	got, err := d.Find(0, "github", "acme/src", model.MigrationObjectIssue, "1")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "42", got.TargetNumber)
	assert.Equal(t, model.MigrationMappingMigrated, got.Status)

	// #2 仍是 pending 且无目标编号 ⇒ 未闭环可被报告。
	unclosed, err := d.ListUnclosed(0, "github", "acme/src", model.MigrationObjectIssue)
	require.NoError(t, err)
	require.Len(t, unclosed, 1)
	assert.Equal(t, "2", unclosed[0].SourceNumber)
}

// TestMigrationMapping_CampaignIDScopesIdentity 活动归属是映射身份键的一部分:
// 同一源对象可在不同活动下各有一条映射(重迁移/跨源实例互不复用/覆盖)。
func TestMigrationMapping_CampaignIDScopesIdentity(t *testing.T) {
	d := setupMigrationMappingDB(t)
	mk := func(campaignID uint) *model.MigrationMapping {
		return &model.MigrationMapping{
			CampaignID: campaignID, SourcePlatform: "gitlab", SourceRepo: "src/app",
			ObjectType: model.MigrationObjectIssue, SourceNumber: "1", Status: model.MigrationMappingPending,
		}
	}
	created, err := d.CreatePending(mk(0))
	require.NoError(t, err)
	require.True(t, created)
	created, err = d.CreatePending(mk(9))
	require.NoError(t, err)
	require.True(t, created, "同一源对象在不同活动下应各自建映射")

	m9, err := d.Find(9, "gitlab", "src/app", model.MigrationObjectIssue, "1")
	require.NoError(t, err)
	m9.TargetNumber = "1"
	m9.Status = model.MigrationMappingMigrated
	require.NoError(t, d.Save(m9))
	got, err := d.Find(9, "gitlab", "src/app", model.MigrationObjectIssue, "1")
	require.NoError(t, err)
	require.EqualValues(t, 9, got.CampaignID)
	require.Equal(t, "1", got.TargetNumber)
	// 活动 0 的旧映射不被覆盖。
	got0, err := d.Find(0, "gitlab", "src/app", model.MigrationObjectIssue, "1")
	require.NoError(t, err)
	require.Equal(t, "", got0.TargetNumber)
	require.Equal(t, model.MigrationMappingPending, got0.Status)

	rows, err := d.ListByCampaign(context.Background(), 9)
	require.NoError(t, err)
	require.Len(t, rows, 1)
}
