package repository

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/yi-nology/git-ferry-core/model"
)

func setupMigrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+filepath.Join(t.TempDir(), "mig.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.MigrationCampaign{}, &model.MigrationRepo{}, &model.MigrationRun{}, &model.MigrationMapping{},
	))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	return db
}

func TestMigrationCampaignRepositoryCRUD(t *testing.T) {
	db := setupMigrationDB(t)
	r := NewMigrationCampaignRepository(db)
	ctx := context.Background()
	c := &model.MigrationCampaign{ProjectID: 1, Key: "k1", Name: "m1", SourcePlatformID: 2, TargetPlatformID: 3, Phase: model.MigrationPhasePrepare}
	require.NoError(t, r.Create(ctx, c))

	got, err := r.Get(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, "k1", got.Key)

	require.NoError(t, r.UpdateFields(ctx, c.ID, map[string]any{"phase": model.MigrationPhaseDualWrite}))
	got, err = r.Get(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhaseDualWrite, got.Phase)

	list, total, err := r.List(ctx, 1, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, list, 1)
}

func TestMigrationRepoRepositoryUniqueSourcePerCampaign(t *testing.T) {
	db := setupMigrationDB(t)
	r := NewMigrationRepoRepository(db)
	ctx := context.Background()
	mr := &model.MigrationRepo{CampaignID: 1, SourceRepoKey: "src/app", TargetOwner: "dst", TargetName: "app", State: model.MigrationRepoStatePending}
	require.NoError(t, r.Create(ctx, mr))

	_, err := r.FindByCampaignAndSource(ctx, 1, "src/app")
	require.NoError(t, err)

	dup := &model.MigrationRepo{CampaignID: 1, SourceRepoKey: "src/app", TargetOwner: "dst", TargetName: "app"}
	require.Error(t, r.Create(ctx, dup), "duplicate source repo in campaign must be rejected")

	require.NoError(t, r.UpdateFields(ctx, mr.ID, map[string]any{"state": model.MigrationPhaseDualWrite}))
	list, err := r.ListByCampaign(ctx, 1)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, model.MigrationPhaseDualWrite, list[0].State)
}

func TestMigrationRunRepositoryList(t *testing.T) {
	db := setupMigrationDB(t)
	r := NewMigrationRunRepository(db)
	ctx := context.Background()
	run := &model.MigrationRun{CampaignID: 7, RepoID: 0, Kind: model.MigrationRunKindVerify, Status: model.MigrationRunStatusRunning}
	require.NoError(t, r.Create(ctx, run))
	run.Status = model.MigrationRunStatusSuccess
	require.NoError(t, r.Update(ctx, run))

	list, total, err := r.ListByCampaign(ctx, 7, 0, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, list, 1)
	require.Equal(t, model.MigrationRunStatusSuccess, list[0].Status)
}
