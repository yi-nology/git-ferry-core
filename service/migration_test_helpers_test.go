package service

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/oekit/pkg/errors"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/git-ferry-core/migration"
	"github.com/yi-nology/git-ferry-core/model"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
)

type fakeMigrationPlatform struct {
	repoByPath       map[string]*sdkmodel.PlatformRepo
	branchesByPath   map[string][]*sdkmodel.PlatformBranch
	refsByPath       map[string]migration.RefSnapshot
	created          *sdkmodel.PlatformRepo
	createdByPath    map[string]*sdkmodel.PlatformRepo
	webhookID        int64
	webhooks         []string
	webhookURLs      []string
	webhookSecrets   []string
	deletedWebhooks  []int64
	archived         []string
	unarchived       []string
	archiveErr       error
	archiveErrByPath map[string]error
	unarchiveErr     error
	unarchiveHook    func(owner, repo string)
	defaultBranches  map[string]string
	defaultBranchErr error
}

func newFakeMigrationPlatform() *fakeMigrationPlatform {
	return &fakeMigrationPlatform{
		repoByPath:       map[string]*sdkmodel.PlatformRepo{},
		branchesByPath:   map[string][]*sdkmodel.PlatformBranch{},
		refsByPath:       map[string]migration.RefSnapshot{},
		createdByPath:    map[string]*sdkmodel.PlatformRepo{},
		archiveErrByPath: map[string]error{},
		defaultBranches:  map[string]string{},
		webhookID:        77,
	}
}

func (f *fakeMigrationPlatform) CheckRepo(_ context.Context, _ *model.Platform, owner, repo string) (*sdkmodel.PlatformRepo, error) {
	r, ok := f.repoByPath[owner+"/"+repo]
	if !ok {
		return nil, errors.New("repo not found")
	}
	return r, nil
}

func (f *fakeMigrationPlatform) CreateRepo(_ context.Context, _ *model.Platform, owner, name string) (*sdkmodel.PlatformRepo, error) {
	created := f.created
	if r, ok := f.createdByPath[owner+"/"+name]; ok {
		created = r
	}
	if created == nil {
		return nil, errors.New("no created repo fixture")
	}
	f.repoByPath[owner+"/"+name] = created
	return created, nil
}

func (f *fakeMigrationPlatform) ListBranches(_ context.Context, _ *model.Platform, owner, repo string) ([]*sdkmodel.PlatformBranch, error) {
	return f.branchesByPath[owner+"/"+repo], nil
}

func (f *fakeMigrationPlatform) CreateWebhook(_ context.Context, _ *model.Platform, _, _, callbackURL, secret string, _ []string) (*sdkmodel.PlatformWebhook, error) {
	f.webhooks = append(f.webhooks, "created")
	f.webhookURLs = append(f.webhookURLs, callbackURL)
	f.webhookSecrets = append(f.webhookSecrets, secret)
	return &sdkmodel.PlatformWebhook{ID: f.webhookID}, nil
}

func (f *fakeMigrationPlatform) UpdateDefaultBranch(_ context.Context, _ *model.Platform, owner, repo, branch string) error {
	if f.defaultBranchErr != nil {
		return f.defaultBranchErr
	}
	f.defaultBranches[owner+"/"+repo] = branch
	return nil
}

func (f *fakeMigrationPlatform) DeleteWebhook(_ context.Context, _ *model.Platform, _, _ string, id int64) error {
	f.deletedWebhooks = append(f.deletedWebhooks, id)
	return nil
}

func (f *fakeMigrationPlatform) ArchiveRepo(_ context.Context, _ *model.Platform, owner, repo string) error {
	if err := f.archiveErrByPath[owner+"/"+repo]; err != nil {
		return err
	}
	if f.archiveErr != nil {
		return f.archiveErr
	}
	f.archived = append(f.archived, owner+"/"+repo)
	return nil
}

func (f *fakeMigrationPlatform) UnarchiveRepo(_ context.Context, _ *model.Platform, owner, repo string) error {
	if f.unarchiveHook != nil {
		f.unarchiveHook(owner, repo)
	}
	if f.unarchiveErr != nil {
		return f.unarchiveErr
	}
	f.unarchived = append(f.unarchived, owner+"/"+repo)
	return nil
}

func (f *fakeMigrationPlatform) CollectRefs(_ context.Context, _ *model.Platform, owner, repo string) (migration.RefSnapshot, error) {
	return f.refsByPath[owner+"/"+repo], nil
}

type fakeMigrationGitSyncer struct {
	ran        []string
	disabled   []string
	runHook    func(taskKey string) error
	disableErr error
}

func (f *fakeMigrationGitSyncer) RunAndWait(_ context.Context, taskKey string) error {
	f.ran = append(f.ran, taskKey)
	if f.runHook != nil {
		return f.runHook(taskKey)
	}
	return nil
}

func (f *fakeMigrationGitSyncer) Disable(_ context.Context, taskKey string) error {
	if f.disableErr != nil {
		return f.disableErr
	}
	f.disabled = append(f.disabled, taskKey)
	return nil
}

func newMigrationTestService(t *testing.T) (*Service, *fakeMigrationPlatform, *fakeMigrationGitSyncer) {
	t.Helper()
	t.Setenv("ENCRYPTION_KEY", "0123456789abcdef0123456789abcdef")
	cfg := &model.Config{
		Database: model.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "mig.db")},
		Git:      model.GitConfig{TempDir: t.TempDir()},
	}
	svc, err := NewService(cfg, WithMigrationWorkerEnabled(false))
	require.NoError(t, err)
	t.Cleanup(svc.Stop)

	fp := newFakeMigrationPlatform()
	fg := &fakeMigrationGitSyncer{}
	svc.migPlatform = fp
	svc.migGit = fg
	svc.migOps = &migrationTestOps{svc: svc}
	svc.migMeta = newFakeMigrationMetadata()
	return svc, fp, fg
}

// migrationTestOps 测试用:跳过真实时间等待。
type migrationTestOps struct{ svc *Service }

func (o *migrationTestOps) WaitTaskRun(_ context.Context, _ string, _ uint) error { return nil }
