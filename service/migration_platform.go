package service

import (
	"context"
	"fmt"
	"time"

	"github.com/oekit/pkg/errors"
	"github.com/yi-nology/git-ferry-core/migration"
	"github.com/yi-nology/git-ferry-core/model"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
	sdkprov "github.com/yi-nology/go-git-platform/provider"
)

// migrationPlatform 搬迁编排对平台侧的最小操作面(默认真实实现走 SDK,测试注入 fake)。
type migrationPlatform interface {
	CheckRepo(ctx context.Context, p *model.Platform, owner, repo string) (*sdkmodel.PlatformRepo, error)
	CreateRepo(ctx context.Context, p *model.Platform, owner, name string) (*sdkmodel.PlatformRepo, error)
	ListBranches(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.PlatformBranch, error)
	CreateWebhook(ctx context.Context, p *model.Platform, owner, repo, url, secret string, events []string) (*sdkmodel.PlatformWebhook, error)
	DeleteWebhook(ctx context.Context, p *model.Platform, owner, repo string, id int64) error
	ArchiveRepo(ctx context.Context, p *model.Platform, owner, repo string) error
	UnarchiveRepo(ctx context.Context, p *model.Platform, owner, repo string) error
	CollectRefs(ctx context.Context, p *model.Platform, owner, repo string) (migration.RefSnapshot, error)
}

// migrationGitSyncer 搬迁编排触发/停止托管同步任务的最小面(测试可注入)。
type migrationGitSyncer interface {
	RunAndWait(ctx context.Context, taskKey string) error
	Disable(ctx context.Context, taskKey string) error
}

// migrationOps 阻塞等待类操作的缝(测试注入 no-op,避免真等待)。
type migrationOps interface {
	WaitTaskRun(ctx context.Context, taskKey string, since time.Time) error
}

type sdkMigrationOps struct{ svc *Service }

func (o *sdkMigrationOps) WaitTaskRun(ctx context.Context, taskKey string, since time.Time) error {
	return o.svc.waitTaskRunSuccess(ctx, taskKey, since)
}

type sdkMigrationPlatform struct{ svc *Service }

func (m *sdkMigrationPlatform) prov(p *model.Platform) (sdkprov.Provider, error) {
	return m.svc.ProviderForPlatform(p, "")
}

func (m *sdkMigrationPlatform) CheckRepo(ctx context.Context, p *model.Platform, owner, repo string) (*sdkmodel.PlatformRepo, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	return prov.GetRepo(ctx, owner, repo)
}

func (m *sdkMigrationPlatform) CreateRepo(ctx context.Context, p *model.Platform, owner, name string) (*sdkmodel.PlatformRepo, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	return prov.CreateRepo(ctx, owner, sdkprov.CreateRepoOptions{Name: name, AutoInit: false})
}

func (m *sdkMigrationPlatform) ListBranches(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.PlatformBranch, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	return prov.ListBranches(ctx, owner, repo)
}

func (m *sdkMigrationPlatform) CreateWebhook(ctx context.Context, p *model.Platform, owner, repo, url, secret string, events []string) (*sdkmodel.PlatformWebhook, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	return prov.CreateWebhook(ctx, sdkprov.CreateWebhookOptions{Owner: owner, Repo: repo, URL: url, Secret: secret, Events: events})
}

func (m *sdkMigrationPlatform) DeleteWebhook(ctx context.Context, p *model.Platform, owner, repo string, id int64) error {
	prov, err := m.prov(p)
	if err != nil {
		return err
	}
	return prov.DeleteWebhook(ctx, owner, repo, id)
}

func (m *sdkMigrationPlatform) ArchiveRepo(ctx context.Context, p *model.Platform, owner, repo string) error {
	prov, err := m.prov(p)
	if err != nil {
		return err
	}
	am, ok := prov.(sdkprov.ArchiveManager)
	if !ok {
		return fmt.Errorf("platform type %s does not support archive", p.Type)
	}
	return am.ArchiveRepo(ctx, owner, repo)
}

func (m *sdkMigrationPlatform) UnarchiveRepo(ctx context.Context, p *model.Platform, owner, repo string) error {
	prov, err := m.prov(p)
	if err != nil {
		return err
	}
	am, ok := prov.(sdkprov.ArchiveManager)
	if !ok {
		return fmt.Errorf("platform type %s does not support unarchive", p.Type)
	}
	return am.UnarchiveRepo(ctx, owner, repo)
}

func (m *sdkMigrationPlatform) CollectRefs(ctx context.Context, p *model.Platform, owner, repo string) (migration.RefSnapshot, error) {
	prov, err := m.prov(p)
	if err != nil {
		return migration.RefSnapshot{}, err
	}
	info, err := prov.GetRepo(ctx, owner, repo)
	if err != nil {
		return migration.RefSnapshot{}, errors.Wrap(err, "get repo for refs")
	}
	snap := migration.RefSnapshot{
		DefaultBranch: info.DefaultBranch,
		Branches:      map[string]string{},
		Tags:          map[string]string{},
	}
	branches, err := prov.ListBranches(ctx, owner, repo)
	if err != nil {
		return migration.RefSnapshot{}, errors.Wrap(err, "list branches")
	}
	for _, b := range branches {
		commits, cerr := prov.ListCommits(ctx, owner, repo, sdkprov.ListCommitsOptions{
			Branch: b.Name, Page: 1, PerPage: 1,
		})
		if cerr != nil {
			return migration.RefSnapshot{}, errors.Wrap(cerr, "list head commit for branch "+b.Name)
		}
		if len(commits) > 0 {
			snap.Branches[b.Name] = commits[0].SHA
		}
	}
	tags, err := prov.ListTags(ctx, owner, repo)
	if err != nil {
		return migration.RefSnapshot{}, errors.Wrap(err, "list tags")
	}
	for _, t := range tags {
		snap.Tags[t.Name] = t.Commit
	}
	return snap, nil
}

type defaultMigrationGitSyncer struct{ svc *Service }

func (g *defaultMigrationGitSyncer) RunAndWait(ctx context.Context, taskKey string) error {
	since := time.Now().Add(-time.Second)
	if err := g.svc.RunTask(ctx, taskKey); err != nil {
		return err
	}
	return g.svc.migOps.WaitTaskRun(ctx, taskKey, since)
}

func (g *defaultMigrationGitSyncer) Disable(ctx context.Context, taskKey string) error {
	disabled := false
	_, err := g.svc.UpdateTask(ctx, &model.UpdateTaskRequest{Key: taskKey, Enabled: &disabled})
	return err
}

const migrationTaskWaitTimeout = 30 * time.Minute

func (s *Service) waitTaskRunSuccess(ctx context.Context, taskKey string, since time.Time) error {
	deadline := time.NewTimer(migrationTaskWaitTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		runs, _, err := s.ListHistory(ctx, taskKey, 0, 5)
		if err != nil {
			return err
		}
		for _, r := range runs {
			if r.CreatedAt.Before(since) {
				continue
			}
			switch r.Status {
			case model.StatusSuccess:
				return nil
			case model.StatusFailed, model.StatusPartial, model.StatusUnknown:
				return errors.Newf("migration sync task %s ended with status %s (terminal failure): %s", taskKey, r.Status, r.ErrorMessage)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("wait migration sync task timeout")
		case <-ticker.C:
		}
	}
}
