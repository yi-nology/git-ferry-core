package service

import (
	"context"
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
	UpdateDefaultBranch(ctx context.Context, p *model.Platform, owner, repo, branch string) error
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
	WaitTaskRun(ctx context.Context, taskKey string, afterRunID uint) error
}

type sdkMigrationOps struct{ svc *Service }

func (o *sdkMigrationOps) WaitTaskRun(ctx context.Context, taskKey string, afterRunID uint) error {
	return o.svc.waitTaskRunSuccess(ctx, taskKey, afterRunID)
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

func (m *sdkMigrationPlatform) UpdateDefaultBranch(ctx context.Context, p *model.Platform, owner, repo, branch string) error {
	if branch == "" {
		return nil
	}
	prov, err := m.prov(p)
	if err != nil {
		return err
	}
	_, err = prov.UpdateRepo(ctx, owner, repo, sdkprov.UpdateRepoOptions{DefaultBranch: branch})
	return err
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
		return errors.Newf("platform type %s does not support archive", p.Type)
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
		return errors.Newf("platform type %s does not support unarchive", p.Type)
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

const migrationTaskWaitTimeout = 30 * time.Minute

// 轮询/退避间隔做成变量便于测试注入短间隔(生产默认值见下)。
var (
	migrationTaskPollInterval = 2 * time.Second
	migrationTaskRetryMin     = 200 * time.Millisecond
	migrationTaskRetryMax     = 2 * time.Second
)

type defaultMigrationGitSyncer struct {
	svc *Service
	// runTask 默认 svc.RunTask;测试可替换以模拟 ErrTaskRunning / 队列受理语义。
	runTask func(ctx context.Context, taskKey string) error
}

func (g *defaultMigrationGitSyncer) RunAndWait(ctx context.Context, taskKey string) error {
	baseID, err := g.baseRunID(ctx, taskKey)
	if err != nil {
		return errors.Wrap(err, "record migration sync run watermark")
	}
	trigger := g.runTask
	if trigger == nil {
		trigger = g.svc.RunTask
	}
	waitCtx, cancel := context.WithTimeout(ctx, migrationTaskWaitTimeout)
	defer cancel()
	if err := triggerMigrationRunWithDrain(waitCtx, taskKey, trigger); err != nil {
		return errors.Wrap(err, "trigger migration sync task")
	}
	return g.svc.migOps.WaitTaskRun(waitCtx, taskKey, baseID)
}

// baseRunID 记录触发前的最大 SyncRun ID(列表按 id 倒序),作为只认「本次触发后新 run」的水位。
func (g *defaultMigrationGitSyncer) baseRunID(ctx context.Context, taskKey string) (uint, error) {
	runs, _, err := g.svc.ListHistory(ctx, taskKey, 0, 1)
	if err != nil {
		return 0, err
	}
	if len(runs) == 0 {
		return 0, nil
	}
	return runs[0].ID, nil
}

// triggerMigrationRunWithDrain 触发一次同步;若任务正忙(ErrTaskRunning)则按退避轮询直到受理,
// 受 ctx 的 30m 上界约束。
func triggerMigrationRunWithDrain(ctx context.Context, taskKey string, trigger func(context.Context, string) error) error {
	delay := migrationTaskRetryMin
	for {
		err := trigger(ctx, taskKey)
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrTaskRunning) {
			return err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.Wrapf(ctx.Err(), "wait for migration sync task %s to become idle", taskKey)
		case <-timer.C:
		}
		if delay < migrationTaskRetryMax {
			delay *= 2
			if delay > migrationTaskRetryMax {
				delay = migrationTaskRetryMax
			}
		}
	}
}

func (g *defaultMigrationGitSyncer) Disable(ctx context.Context, taskKey string) error {
	disabled := false
	_, err := g.svc.UpdateTask(ctx, &model.UpdateTaskRequest{Key: taskKey, Enabled: &disabled})
	return err
}

func (s *Service) waitTaskRunSuccess(ctx context.Context, taskKey string, afterRunID uint) error {
	deadline := time.NewTimer(migrationTaskWaitTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(migrationTaskPollInterval)
	defer ticker.Stop()
	for {
		runs, _, err := s.ListHistory(ctx, taskKey, 0, 5)
		if err != nil {
			return err
		}
		// 只认 ID > 触发前水位的新 run:历史/预置 run 不能冒充本次触发结果
		// (durable queue 入队立即返回的场景尤其重要)。
		var newest *model.SyncRun
		for _, r := range runs {
			if r.ID > afterRunID {
				newest = r // 列表按 id 倒序,第一条即最新新 run
				break
			}
		}
		if newest != nil {
			switch newest.Status {
			case model.StatusSuccess:
				return nil
			case model.StatusFailed, model.StatusPartial, model.StatusUnknown:
				return errors.Newf("migration sync task %s ended with status %s (terminal failure): %s",
					taskKey, newest.Status, newest.ErrorMessage)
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
