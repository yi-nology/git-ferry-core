package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/model"
)

func seedMigrationPlatforms(t *testing.T, svc *Service) (*model.Platform, *model.Platform, *model.Repo) {
	t.Helper()
	src := &model.Platform{Key: "src-gl", Name: "src", Type: model.PlatformTypeGitLab,
		InstanceURL: "old.gitlab.example", APIURL: "https://old.gitlab.example/api/v4"}
	tgt := &model.Platform{Key: "tgt-gl", Name: "tgt", Type: model.PlatformTypeGitLab,
		InstanceURL: "new.gitlab.example", APIURL: "https://new.gitlab.example/api/v4"}
	require.NoError(t, svc.db.Create(src).Error)
	require.NoError(t, svc.db.Create(tgt).Error)
	repo := &model.Repo{Key: "src/app", ProjectID: 1, Name: "app", PlatformID: src.ID,
		Platform: model.PlatformTypeGitLab, PlatformOwner: "src-group", PlatformRepo: "app"}
	require.NoError(t, svc.db.Create(repo).Error)
	return src, tgt, repo
}

func TestCreateMigrationCampaignAndAddRepo(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	src, tgt, repo := seedMigrationPlatforms(t, svc)

	c, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		ProjectID: 1, Name: "m1", SourcePlatformID: src.ID, TargetPlatformID: tgt.ID,
		CallbackURL: "https://ferry.example/api/webhook/receive/src/app",
	})
	require.NoError(t, err)
	require.Equal(t, model.MigrationPhasePrepare, c.Phase)
	require.NotEmpty(t, c.Key)

	_, err = svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		Name: "same-instance", SourcePlatformID: src.ID, TargetPlatformID: src.ID,
	})
	require.Error(t, err, "source and target must be different platforms")

	mr, err := svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: repo.Key, TargetOwner: "dst-group", TargetName: "app",
	})
	require.NoError(t, err)
	require.Equal(t, model.MigrationRepoStatePending, mr.State)
	require.Equal(t, "dst-group", mr.TargetOwner)

	_, err = svc.AddMigrationRepo(ctx, c.ID, &model.AddMigrationRepoRequest{
		SourceRepoKey: repo.Key, TargetOwner: "dst-group", TargetName: "app",
	})
	require.Error(t, err, "duplicate source repo in same campaign must be rejected")

	upd, err := svc.UpdateMigrationCampaign(ctx, c.ID, &model.UpdateMigrationCampaignRequest{Name: "renamed"})
	require.NoError(t, err)
	require.Equal(t, "renamed", upd.Name)
}

func TestCreateMigrationCampaign_RejectsNonGitLab(t *testing.T) {
	svc, _, _ := newMigrationTestService(t)
	ctx := context.Background()
	gh1 := &model.Platform{Key: "gh1", Name: "gh1", Type: model.PlatformTypeGitHub,
		InstanceURL: "github.com", APIURL: "https://api.github.com"}
	gh2 := &model.Platform{Key: "gh2", Name: "gh2", Type: model.PlatformTypeGitHub,
		InstanceURL: "ghe.example.com", APIURL: "https://ghe.example.com/api/v3"}
	require.NoError(t, svc.db.Create(gh1).Error)
	require.NoError(t, svc.db.Create(gh2).Error)
	_, err := svc.CreateMigrationCampaign(ctx, &model.CreateMigrationCampaignRequest{
		Name: "bad", SourcePlatformID: gh1.ID, TargetPlatformID: gh2.ID,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "GitLab -> GitLab")
}
