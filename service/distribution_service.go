package service

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/oekit/logx"
	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/yi-nology/git-ferry-core/model"
)

// ===== 分发组服务(#54) =====
//
// 组创建 = 一次操作展开 N 个成员任务(验收:建一个 Group 挂三个目标平台,
// 一次操作可创建三任务);组状态 = 一次查询聚合全组(验收:组级状态接口
// 一次返回);成员任务仍是普通任务,可独立触发(验收:不破坏既有习惯)。

// CreateDistributionGroupRequest 创建分发组的入参。
type CreateDistributionGroupRequest struct {
	Name          string                         `json:"name"`
	Description   string                         `json:"description"`
	SourceRepoKey string                         `json:"source_repo_key"`
	SourceBranch  string                         `json:"source_branch"`
	TargetBranch  string                         `json:"target_branch"`
	SyncMode      string                         `json:"sync_mode"`
	Cron          string                         `json:"cron"`
	TargetPrefix  string                         `json:"target_prefix"`
	Targets       []model.DistributionTargetSpec `json:"targets"`
}

// DistributionGroupCreateResult 创建结果(组 + 展开的成员任务)。
type DistributionGroupCreateResult struct {
	Group   *model.DistributionGroup `json:"group"`
	Members []*model.SyncTask        `json:"members"`
	// Skipped 停用目标(spec.Enabled=false)的数量。
	Skipped int `json:"skipped"`
}

// CreateDistributionGroup 创建组并展开成员任务。
// 任一成员创建失败即整体失败(已建成员回滚删除)——组要么完整成立,
// 要么不存在(半成品组的状态聚合会误导运维)。
func (s *Service) CreateDistributionGroup(ctx context.Context, req CreateDistributionGroupRequest) (*DistributionGroupCreateResult, error) {
	if req.Name == "" {
		return nil, oekiterrors.New("distribution group name is required")
	}
	if req.SourceRepoKey == "" {
		return nil, oekiterrors.New("source_repo_key is required")
	}
	if _, err := s.repos.GetRepoByKey(req.SourceRepoKey); err != nil {
		return nil, oekiterrors.Wrap(err, "source repo not found")
	}

	g := &model.DistributionGroup{
		Name:          req.Name,
		Description:   req.Description,
		SourceRepoKey: req.SourceRepoKey,
		SourceBranch:  orDefault(req.SourceBranch, model.DefaultBranch),
		TargetBranch:  orDefault(req.TargetBranch, model.DefaultBranch),
		SyncMode:      orDefault(req.SyncMode, model.DefaultSyncMode),
		Cron:          req.Cron,
	}
	if err := g.SetTargets(req.Targets); err != nil {
		return nil, err
	}
	if err := s.distribution.Create(ctx, g); err != nil {
		return nil, oekiterrors.Wrap(err, "create distribution group")
	}

	// 展开成员任务(一次操作创建 N 个)。
	res := &DistributionGroupCreateResult{Group: g}
	var created []*model.SyncTask
	for i, spec := range req.Targets {
		if !spec.Enabled {
			res.Skipped++
			continue
		}
		member, err := s.createGroupMember(ctx, g, spec, i)
		if err != nil {
			// 回滚:删除已建成员 + 组,整体失败。
			for _, m := range created {
				_ = s.DeleteTask(ctx, m.Key)
			}
			_ = s.distribution.Delete(ctx, g.ID)
			return nil, oekiterrors.Wrap(err, fmt.Sprintf("create member #%d (target %s)", i+1, spec.TargetRepoKey))
		}
		created = append(created, member)
		res.Members = append(res.Members, member)
	}
	logx.Info("distribution: 组已创建", "name", g.Name, "members", len(res.Members), "skipped", res.Skipped)
	return res, nil
}

// createGroupMember 展开一个成员任务(组级分支映射/调度下发)。
func (s *Service) createGroupMember(ctx context.Context, g *model.DistributionGroup, spec model.DistributionTargetSpec, idx int) (*model.SyncTask, error) {
	if _, err := s.repos.GetRepoByKey(spec.TargetRepoKey); err != nil {
		return nil, oekiterrors.Wrap(err, "target repo not found")
	}
	member, err := s.CreateTask(ctx, &model.CreateTaskRequest{
		Name:          fmt.Sprintf("%s → %s", g.Name, spec.TargetRepoKey),
		SourceRepoKey: g.SourceRepoKey,
		SourceBranch:  g.SourceBranch,
		TargetRepoKey: spec.TargetRepoKey,
		TargetBranch:  g.TargetBranch,
		SyncMode:      g.SyncMode,
		Cron:          g.Cron,
	})
	if err != nil {
		return nil, err
	}
	// 挂组(CreateTaskRequest 无组字段,建后补挂——组关系不是任务创建
	// 的必填面,普通任务继续以 0 默认)。
	if uerr := s.tasks.taskRepository.AttachDistributionGroup(ctx, member.ID, g.ID); uerr != nil {
		_ = s.DeleteTask(ctx, member.Key)
		return nil, oekiterrors.Wrap(uerr, "attach member to group")
	}
	member.DistributionGroupID = g.ID
	_ = idx
	return member, nil
}

// ListDistributionGroups 全部组(含每组成员 key;管理面列表)。
type DistributionGroupSummary struct {
	Group      *model.DistributionGroup `json:"group"`
	MemberKeys []string                 `json:"member_keys"`
	Healthy    int                      `json:"healthy"`
	Members    int                      `json:"members"`
}

func (s *Service) ListDistributionGroups(ctx context.Context) ([]DistributionGroupSummary, error) {
	groups, err := s.distribution.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DistributionGroupSummary, 0, len(groups))
	for i := range groups {
		g := groups[i]
		tasks, terr := s.distribution.ListTasksByGroup(ctx, g.ID)
		if terr != nil {
			return nil, terr
		}
		sum := DistributionGroupSummary{Group: &g, Members: len(tasks)}
		for j := range tasks {
			sum.MemberKeys = append(sum.MemberKeys, tasks[j].Key)
			if tasks[j].Enabled && tasks[j].LastStatus == model.StatusSuccess {
				sum.Healthy++
			}
		}
		out = append(out, sum)
	}
	return out, nil
}

// GetDistributionGroupStatus 组级聚合状态(一次查询;#54 验收)。
func (s *Service) GetDistributionGroupStatus(ctx context.Context, name string) (*model.DistributionGroupStatus, error) {
	g, err := s.distribution.FindByName(ctx, name)
	if err != nil {
		return nil, oekiterrors.Wrap(err, "distribution group not found")
	}
	tasks, terr := s.distribution.ListTasksByGroup(ctx, g.ID)
	if terr != nil {
		return nil, terr
	}
	// 对账状态一次取全(task → status)。
	driftByTask := map[string]string{}
	if s.reconciles != nil {
		if records, derr := s.reconciles.ListAll(ctx); derr == nil {
			for _, r := range records {
				driftByTask[r.TaskKey] = r.Status
			}
		}
	}

	st := &model.DistributionGroupStatus{
		Group:     g,
		Members:   []model.DistributionMemberStatus{},
		UpdatedAt: time.Now().UTC(),
	}
	keys := make([]string, 0, len(tasks))
	for i := range tasks {
		keys = append(keys, tasks[i].Key)
	}
	totalRuns, _ := s.distribution.CountRecentRunsByTasks(ctx, keys)
	st.TotalRuns = totalRuns

	for i := range tasks {
		t := &tasks[i]
		m := model.DistributionMemberStatus{
			TaskKey:       t.Key,
			TargetRepoKey: t.TargetRepoKey,
			Enabled:       t.Enabled,
			LastStatus:    t.LastStatus,
			LastRunAt:     t.LastRunAt,
			DriftStatus:   driftByTask[t.Key],
		}
		// 目标平台(仓的平台归属,读失败不阻塞聚合)。
		if repo, rerr := s.repos.GetRepoByKey(t.TargetRepoKey); rerr == nil && repo != nil {
			m.TargetPlatform = repo.Platform
		}
		st.Members = append(st.Members, m)
		switch {
		case !t.Enabled:
			st.Disabled++
		case t.LastStatus == "":
			st.Unrun++
		case t.LastStatus == model.StatusSuccess:
			st.Healthy++
		default:
			st.Degraded++
		}
	}
	if len(tasks) > 0 {
		st.SuccessRate = float64(st.Healthy) * 100 / float64(len(tasks))
	}
	sort.SliceStable(st.Members, func(i, j int) bool { return st.Members[i].TaskKey < st.Members[j].TaskKey })
	return st, nil
}

// DeleteDistributionGroup 删除组:成员任务**解绑保留**(验收:成员任务
// 仍可独立触发,不破坏既有习惯)。返回解绑数。
func (s *Service) DeleteDistributionGroup(ctx context.Context, name string) (int64, error) {
	g, err := s.distribution.FindByName(ctx, name)
	if err != nil {
		return 0, oekiterrors.Wrap(err, "distribution group not found")
	}
	unbound, uerr := s.distribution.UnbindGroup(ctx, g.ID)
	if uerr != nil {
		return 0, uerr
	}
	if derr := s.distribution.Delete(ctx, g.ID); derr != nil {
		return unbound, derr
	}
	logx.Info("distribution: 组已删除(成员任务解绑保留)", "name", name, "unbound", unbound)
	return unbound, nil
}

// AddDistributionTarget 向组追加目标并补建成员任务(增量扩展拓扑)。
func (s *Service) AddDistributionTarget(ctx context.Context, name string, spec model.DistributionTargetSpec) (*model.SyncTask, error) {
	g, err := s.distribution.FindByName(ctx, name)
	if err != nil {
		return nil, oekiterrors.Wrap(err, "distribution group not found")
	}
	specs, serr := g.Targets()
	if serr != nil {
		return nil, serr
	}
	for _, existing := range specs {
		if existing.TargetRepoKey == spec.TargetRepoKey {
			return nil, oekiterrors.New("target already in group: " + spec.TargetRepoKey)
		}
	}
	specs = append(specs, spec)
	ng := *g
	if terr := ng.SetTargets(specs); terr != nil {
		return nil, terr
	}
	if uerr := s.distribution.Update(ctx, &ng); uerr != nil {
		return nil, uerr
	}
	if !spec.Enabled {
		return nil, nil // 停用目标只记规格,不建任务
	}
	member, merr := s.createGroupMember(ctx, g, spec, len(specs)-1)
	if merr != nil {
		// 回滚目标登记。
		rollback := *g
		trimmed := specs[:len(specs)-1]
		_ = rollback.SetTargets(trimmed)
		_ = s.distribution.Update(ctx, &rollback)
		return nil, merr
	}
	return member, nil
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
