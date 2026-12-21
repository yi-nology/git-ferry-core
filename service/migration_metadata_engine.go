package service

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/git-ferry-core/migration"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
	sdkprov "github.com/yi-nology/go-git-platform/provider"
)

// metaSync 单个仓库对的元数据双写/种子收敛执行器。
// 生命周期:每次种子/事件/回扫运行时新建;缓存源/目标清单与目标成员集,避免重复列取。
type metaSync struct {
	svc     *Service
	meta    migrationMetadata
	c       *model.MigrationCampaign
	policy  model.MigrationPolicy
	mr      *model.MigrationRepo
	srcRepo *model.Repo
	tgtRepo *model.Repo
	srcPlat *model.Platform
	tgtPlat *model.Platform
	// members policy.MemberMap 的副本(源用户名 → 目标用户名)。
	members map[string]string
	// targetMembers 目标侧已有成员集合(username → username);nil 表示未成功加载。
	targetMembers map[string]string
	degraded      []string

	srcLabels     map[string]*sdkmodel.Label
	tgtLabels     map[string]*sdkmodel.Label
	srcMilestones *milestoneCatalog
	tgtMilestones map[string]sdkmodel.Milestone
	membersLoaded bool
}

type milestoneCatalog struct {
	byTitle  map[string]sdkmodel.Milestone
	byNumber map[string]sdkmodel.Milestone
}

func newMetaSync(svc *Service, c *model.MigrationCampaign, policy model.MigrationPolicy, mr *model.MigrationRepo,
	srcRepo, tgtRepo *model.Repo, srcPlat, tgtPlat *model.Platform) *metaSync {
	e := &metaSync{
		svc: svc, c: c, policy: policy, mr: mr,
		srcRepo: srcRepo, tgtRepo: tgtRepo, srcPlat: srcPlat, tgtPlat: tgtPlat,
		members: map[string]string{},
	}
	if svc != nil {
		e.meta = svc.migMeta
	}
	for src, tgt := range policy.MemberMap {
		e.members[src] = tgt
	}
	return e
}

func (e *metaSync) noteDegraded(format string, args ...any) {
	e.degraded = append(e.degraded, fmt.Sprintf(format, args...))
}

func (e *metaSync) campaignID() uint {
	if e.c != nil {
		return e.c.ID
	}
	return 0
}

func (e *metaSync) srcPlatformType() string {
	if e.srcPlat != nil {
		return e.srcPlat.Type
	}
	return ""
}

func (e *metaSync) tgtPlatformType() string {
	if e.tgtPlat != nil {
		return e.tgtPlat.Type
	}
	return ""
}

func (e *metaSync) srcOwnerRepo() (string, string) {
	if e.srcRepo != nil {
		return e.srcRepo.PlatformOwner, e.srcRepo.PlatformRepo
	}
	if e.mr != nil {
		if owner, repo, ok := strings.Cut(e.mr.SourceRepoKey, "/"); ok {
			return owner, repo
		}
		return "", e.mr.SourceRepoKey
	}
	return "", ""
}

func (e *metaSync) tgtOwnerRepo() (string, string) {
	if e.tgtRepo != nil {
		return e.tgtRepo.PlatformOwner, e.tgtRepo.PlatformRepo
	}
	if e.mr != nil {
		return e.mr.TargetOwner, e.mr.TargetName
	}
	return "", ""
}

func (e *metaSync) srcRepoKey() string {
	owner, repo := e.srcOwnerRepo()
	return owner + "/" + repo
}

func (e *metaSync) tgtRepoKey() string {
	owner, repo := e.tgtOwnerRepo()
	return owner + "/" + repo
}

func (e *metaSync) requireMeta() error {
	if e.meta == nil {
		return errors.New("migration metadata adapter is not configured")
	}
	return nil
}

// --- 映射持久化 helper ---
//
// 身份键 = (SourcePlatform=源平台类型, SourceRepo=owner/repo, ObjectType, SourceNumber);
// 先写 pending 再创建目标对象,成功后回填 TargetNumber 并置 converged。

func (e *metaSync) findMapping(ctx context.Context, objectType, key string) (*model.MigrationMapping, error) {
	if e.svc == nil || e.svc.migrationMappings == nil {
		return nil, errors.New("migration mapping repository is not configured")
	}
	m, err := e.svc.migrationMappings.Find(e.srcPlatformType(), e.srcRepoKey(), objectType, key)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return m, nil
}

// beginMapping 登记 pending 映射;已存在则返回现有映射(旧 failed 重置为 pending 可重试)。
func (e *metaSync) beginMapping(ctx context.Context, objectType, key string) (*model.MigrationMapping, error) {
	if e.svc == nil || e.svc.migrationMappings == nil {
		return nil, errors.New("migration mapping repository is not configured")
	}
	existing, err := e.findMapping(ctx, objectType, key)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if existing.Status == model.MigrationMappingFailed {
			existing.Status = model.MigrationMappingPending
			existing.LastError = ""
			if existing.CampaignID == 0 {
				existing.CampaignID = e.campaignID()
			}
			if existing.SourcePlatform == "" {
				existing.SourcePlatform = e.srcPlatformType()
			}
			if existing.SourceRepo == "" {
				existing.SourceRepo = e.srcRepoKey()
			}
			if existing.TargetPlatform == "" {
				existing.TargetPlatform = e.tgtPlatformType()
			}
			if existing.TargetRepo == "" {
				existing.TargetRepo = e.tgtRepoKey()
			}
			if serr := e.svc.migrationMappings.Save(existing); serr != nil {
				return nil, serr
			}
		}
		return existing, nil
	}
	m := &model.MigrationMapping{
		CampaignID:     e.campaignID(),
		SourcePlatform: e.srcPlatformType(),
		SourceRepo:     e.srcRepoKey(),
		ObjectType:     objectType,
		SourceNumber:   key,
		TargetPlatform: e.tgtPlatformType(),
		TargetRepo:     e.tgtRepoKey(),
		Status:         model.MigrationMappingPending,
	}
	placed, err := e.svc.migrationMappings.CreatePending(m)
	if err != nil {
		return nil, err
	}
	if !placed {
		again, ferr := e.findMapping(ctx, objectType, key)
		if ferr != nil {
			return nil, ferr
		}
		if again != nil {
			return again, nil
		}
		return nil, errors.Newf("migration mapping %s/%s exists but could not be loaded", objectType, key)
	}
	return m, nil
}

func (e *metaSync) saveConverged(_ context.Context, m *model.MigrationMapping, fp string) error {
	if m == nil {
		return errors.New("migration mapping is nil")
	}
	if e.svc == nil || e.svc.migrationMappings == nil {
		return errors.New("migration mapping repository is not configured")
	}
	now := time.Now()
	m.CampaignID = e.campaignID()
	m.SourcePlatform = e.srcPlatformType()
	m.SourceRepo = e.srcRepoKey()
	m.TargetPlatform = e.tgtPlatformType()
	m.TargetRepo = e.tgtRepoKey()
	m.ContentFingerprint = fp
	m.Status = model.MigrationMappingConverged
	m.LastError = ""
	m.MigratedAt = &now
	return e.svc.migrationMappings.Save(m)
}

// persistMapping 以整行 upsert 持久化映射当前状态(含 target_number)。
func (e *metaSync) persistMapping(_ context.Context, m *model.MigrationMapping) error {
	if m == nil {
		return errors.New("migration mapping is nil")
	}
	if e.svc == nil || e.svc.migrationMappings == nil {
		return errors.New("migration mapping repository is not configured")
	}
	m.CampaignID = e.campaignID()
	m.SourcePlatform = e.srcPlatformType()
	m.SourceRepo = e.srcRepoKey()
	m.TargetPlatform = e.tgtPlatformType()
	m.TargetRepo = e.tgtRepoKey()
	return e.svc.migrationMappings.Save(m)
}

func (e *metaSync) markMappingFailed(ctx context.Context, m *model.MigrationMapping, cause error) {
	if m == nil || e.svc == nil || e.svc.migrationMappings == nil {
		return
	}
	m.Status = model.MigrationMappingFailed
	if cause != nil {
		m.LastError = cause.Error()
	} else {
		m.LastError = ""
	}
	merr := e.svc.migrationMappings.MarkFailed(e.srcPlatformType(), e.srcRepoKey(), m.ObjectType, m.SourceNumber, cause)
	if merr != nil || m.TargetNumber != "" {
		// MarkFailed 只写 status/last_error;已回填目标编号(采纳/创建后收敛失败)或
		// MarkFailed 自身失败时走整行 upsert 兜底,确保 target_number 不丢,重试不重复创建。
		_ = e.persistMapping(ctx, m)
	}
}

func (e *metaSync) mappingTargetNumber(ctx context.Context, objectType, key string) (string, error) {
	m, err := e.findMapping(ctx, objectType, key)
	if err != nil {
		return "", err
	}
	if m == nil {
		return "", nil
	}
	return m.TargetNumber, nil
}

// --- 源/目标清单加载(单次运行内缓存) ---

func (e *metaSync) ensureSourceLabels(ctx context.Context) (map[string]*sdkmodel.Label, error) {
	if e.srcLabels != nil {
		return e.srcLabels, nil
	}
	if err := e.requireMeta(); err != nil {
		return nil, err
	}
	owner, repo := e.srcOwnerRepo()
	labels, err := e.meta.ListLabels(ctx, e.srcPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list source labels")
	}
	m := make(map[string]*sdkmodel.Label, len(labels))
	for _, l := range labels {
		if l != nil && l.Name != "" {
			m[l.Name] = l
		}
	}
	e.srcLabels = m
	return m, nil
}

func (e *metaSync) targetLabels(ctx context.Context) (map[string]*sdkmodel.Label, error) {
	if e.tgtLabels != nil {
		return e.tgtLabels, nil
	}
	if err := e.requireMeta(); err != nil {
		return nil, err
	}
	owner, repo := e.tgtOwnerRepo()
	labels, err := e.meta.ListLabels(ctx, e.tgtPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list target labels")
	}
	m := make(map[string]*sdkmodel.Label, len(labels))
	for _, l := range labels {
		if l != nil && l.Name != "" {
			m[l.Name] = l
		}
	}
	e.tgtLabels = m
	return m, nil
}

func (e *metaSync) ensureSourceMilestones(ctx context.Context) (*milestoneCatalog, error) {
	if e.srcMilestones != nil {
		return e.srcMilestones, nil
	}
	if err := e.requireMeta(); err != nil {
		return nil, err
	}
	owner, repo := e.srcOwnerRepo()
	list, err := e.meta.ListMilestones(ctx, e.srcPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list source milestones")
	}
	cat := &milestoneCatalog{
		byTitle:  make(map[string]sdkmodel.Milestone, len(list)),
		byNumber: make(map[string]sdkmodel.Milestone, len(list)),
	}
	for _, m := range list {
		if m.Number != "" {
			cat.byNumber[m.Number] = m
		}
		if m.Title != "" {
			cat.byTitle[m.Title] = m
		}
	}
	e.srcMilestones = cat
	return cat, nil
}

func (e *metaSync) targetMilestones(ctx context.Context) (map[string]sdkmodel.Milestone, error) {
	if e.tgtMilestones != nil {
		return e.tgtMilestones, nil
	}
	if err := e.requireMeta(); err != nil {
		return nil, err
	}
	owner, repo := e.tgtOwnerRepo()
	list, err := e.meta.ListMilestones(ctx, e.tgtPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list target milestones")
	}
	m := make(map[string]sdkmodel.Milestone, len(list))
	for _, ms := range list {
		if ms.Number != "" {
			m[ms.Number] = ms
		}
	}
	e.tgtMilestones = m
	return m, nil
}

// loadTargetMembers 拉取目标仓成员集合;不可用属于软失败(记录 degraded,
// 后续 assignee 映射降级为跳过而非报错,避免未知用户写入失败)。
func (e *metaSync) loadTargetMembers(ctx context.Context) {
	if e.membersLoaded {
		return
	}
	e.membersLoaded = true
	if e.meta == nil {
		return
	}
	owner, repo := e.tgtOwnerRepo()
	list, err := e.meta.ListCollaborators(ctx, e.tgtPlat, owner, repo)
	if err != nil {
		e.targetMembers = nil
		e.noteDegraded("target member set unavailable: %v", err)
		return
	}
	set := make(map[string]string, len(list))
	for _, c := range list {
		if c != nil && strings.TrimSpace(c.Username) != "" {
			set[c.Username] = c.Username
		}
	}
	e.targetMembers = set
}

func (e *metaSync) lookupTargetMember(username string) (string, bool) {
	if e.targetMembers == nil {
		return "", false
	}
	if actual, ok := e.targetMembers[username]; ok {
		return actual, true
	}
	for name := range e.targetMembers {
		if strings.EqualFold(name, username) {
			return name, true
		}
	}
	return "", false
}

// mapAssignees 映射 issue 指派人:policy.MemberMap 优先;否则源用户名必须存在于
// 目标成员集合(同名映射)。未命中省略并记 degraded。
func (e *metaSync) mapAssignees(ctx context.Context, src []string) []string {
	if len(src) == 0 {
		return nil
	}
	out := make([]string, 0, len(src))
	seen := make(map[string]bool, len(src))
	for _, raw := range src {
		username := strings.TrimSpace(raw)
		if username == "" {
			continue
		}
		target := strings.TrimSpace(e.members[username])
		if target == "" {
			// 仅在同名兜底需要时才拉取目标成员集(MemberMap 已覆盖时零额外调用)。
			e.loadTargetMembers(ctx)
			actual, ok := e.lookupTargetMember(username)
			if !ok {
				reason := "not a target member"
				if e.targetMembers == nil {
					reason = "target member set unavailable"
				}
				e.noteDegraded("issue assignee %q skipped (%s)", username, reason)
				continue
			}
			target = actual
		}
		if !seen[target] {
			seen[target] = true
			out = append(out, target)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// --- Label / Milestone ensure ---

func (e *metaSync) ensureLabel(ctx context.Context, name, color, desc string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	if err := e.requireMeta(); err != nil {
		return err
	}
	m, err := e.beginMapping(ctx, model.MigrationObjectLabel, name)
	if err != nil {
		return err
	}
	labels, err := e.targetLabels(ctx)
	if err != nil {
		return err
	}
	targetName := name
	if m.TargetNumber != "" {
		targetName = m.TargetNumber
	}
	cur, ok := labels[targetName]
	if !ok && targetName != name {
		if alt, has := labels[name]; has {
			cur, ok = alt, true
			targetName = name
		}
	}
	src := &sdkmodel.Label{Name: name, Color: color, Description: desc}
	if ok && cur != nil {
		opts := sdkprov.UpdateLabelOptions{}
		changed := false
		if cur.Color != color {
			c := color
			opts.Color = &c
			changed = true
		}
		if cur.Description != desc {
			d := desc
			opts.Description = &d
			changed = true
		}
		if changed {
			owner, repo := e.tgtOwnerRepo()
			updated, uerr := e.meta.UpdateLabel(ctx, e.tgtPlat, owner, repo, targetName, opts)
			if uerr != nil {
				e.markMappingFailed(ctx, m, uerr)
				return errors.Wrapf(uerr, "update label %s", name)
			}
			if updated != nil {
				labels[targetName] = updated
			} else {
				applied := *cur
				applied.Color = color
				applied.Description = desc
				labels[targetName] = &applied
			}
		}
		m.TargetNumber = targetName
		m.SourceUpdatedAt = time.Time{}
		return e.saveConverged(ctx, m, migration.LabelFingerprint(src))
	}
	owner, repo := e.tgtOwnerRepo()
	created, cerr := e.meta.CreateLabel(ctx, e.tgtPlat, owner, repo, sdkprov.CreateLabelOptions{
		Name: name, Color: color, Description: desc,
	})
	if cerr != nil {
		e.markMappingFailed(ctx, m, cerr)
		return errors.Wrapf(cerr, "create label %s", name)
	}
	if created != nil && created.Name != "" {
		targetName = created.Name
	}
	if created == nil {
		created = src
	}
	labels[targetName] = created
	m.TargetNumber = targetName
	m.SourceUpdatedAt = time.Time{}
	return e.saveConverged(ctx, m, migration.LabelFingerprint(src))
}

func findTargetMilestone(list map[string]sdkmodel.Milestone, number, title string) (sdkmodel.Milestone, bool) {
	if number != "" {
		if m, ok := list[number]; ok {
			return m, true
		}
	}
	if title != "" {
		keys := make([]string, 0, len(list))
		for k := range list {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if list[k].Title == title {
				return list[k], true
			}
		}
	}
	return sdkmodel.Milestone{}, false
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func (e *metaSync) ensureMilestone(ctx context.Context, src sdkmodel.Milestone, targetNumber string) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	key := strings.TrimSpace(src.Title)
	if key == "" {
		return errors.New("source milestone title is empty")
	}
	src.Title = key
	if src.State == "" {
		src.State = sdkmodel.MilestoneStateOpen
	}
	m, err := e.beginMapping(ctx, model.MigrationObjectMilestone, key)
	if err != nil {
		return err
	}
	list, err := e.targetMilestones(ctx)
	if err != nil {
		return err
	}
	lookupNumber := targetNumber
	if lookupNumber == "" {
		lookupNumber = m.TargetNumber
	}
	if cur, ok := findTargetMilestone(list, lookupNumber, src.Title); ok {
		opts := sdkprov.UpdateMilestoneOptions{}
		changed := false
		if cur.Title != src.Title {
			t := src.Title
			opts.Title = &t
			changed = true
		}
		if cur.Description != src.Description {
			d := src.Description
			opts.Description = &d
			changed = true
		}
		if cur.State != src.State {
			opts.State = src.State
			changed = true
		}
		if src.DueOn != nil && !sameTime(cur.DueOn, src.DueOn) {
			t := *src.DueOn
			opts.DueOn = &t
			changed = true
		}
		if src.DueOn == nil && cur.DueOn != nil {
			e.noteDegraded("milestone %q due date cannot be cleared on target", key)
		}
		if changed {
			owner, repo := e.tgtOwnerRepo()
			updated, uerr := e.meta.UpdateMilestone(ctx, e.tgtPlat, owner, repo, cur.Number, opts)
			if uerr != nil {
				e.markMappingFailed(ctx, m, uerr)
				return errors.Wrapf(uerr, "update milestone %s", key)
			}
			if updated != nil {
				if updated.Number == "" {
					updated.Number = cur.Number
				}
				list[updated.Number] = *updated
			} else {
				applied := cur
				if opts.Title != nil {
					applied.Title = *opts.Title
				}
				if opts.Description != nil {
					applied.Description = *opts.Description
				}
				if opts.State != "" {
					applied.State = opts.State
				}
				if opts.DueOn != nil {
					t := *opts.DueOn
					applied.DueOn = &t
				}
				list[applied.Number] = applied
			}
		}
		m.TargetNumber = cur.Number
		m.SourceUpdatedAt = time.Time{}
		return e.saveConverged(ctx, m, migration.MilestoneFingerprint(&src))
	}
	owner, repo := e.tgtOwnerRepo()
	created, cerr := e.meta.CreateMilestone(ctx, e.tgtPlat, owner, repo, sdkprov.CreateMilestoneOptions{
		Title: src.Title, Description: src.Description, DueOn: src.DueOn,
	})
	if cerr != nil {
		e.markMappingFailed(ctx, m, cerr)
		return errors.Wrapf(cerr, "create milestone %s", key)
	}
	if created == nil || strings.TrimSpace(created.Number) == "" {
		err := errors.Newf("created milestone %q has no number", key)
		e.markMappingFailed(ctx, m, err)
		return err
	}
	list[created.Number] = *created
	m.TargetNumber = created.Number
	fp := migration.MilestoneFingerprint(&src)
	if err := e.saveConverged(ctx, m, fp); err != nil {
		return err
	}
	if created.State != src.State {
		opts := sdkprov.UpdateMilestoneOptions{State: src.State}
		updated, uerr := e.meta.UpdateMilestone(ctx, e.tgtPlat, owner, repo, created.Number, opts)
		if uerr != nil {
			e.markMappingFailed(ctx, m, uerr)
			return errors.Wrapf(uerr, "converge milestone %s state", key)
		}
		if updated != nil {
			if updated.Number == "" {
				updated.Number = created.Number
			}
			list[updated.Number] = *updated
		} else {
			applied := *created
			applied.State = src.State
			list[applied.Number] = applied
		}
	}
	return nil
}

// --- Issue ensure ---

func sortedUniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func sameStringSet(a, b []string) bool {
	sa, sb := sortedUniqueStrings(a), sortedUniqueStrings(b)
	if len(sa) != len(sb) {
		return false
	}
	for i := range sa {
		if sa[i] != sb[i] {
			return false
		}
	}
	return true
}

func milestoneNumberValue(ref *sdkmodel.MilestoneRef) string {
	if ref == nil {
		return ""
	}
	return strings.TrimSpace(ref.Number)
}

func (e *metaSync) ensureIssueLabels(ctx context.Context, labels []string) error {
	if len(labels) == 0 {
		return nil
	}
	catalog, err := e.ensureSourceLabels(ctx)
	if err != nil {
		return err
	}
	for _, name := range labels {
		color, desc := "", ""
		if l, ok := catalog[name]; ok && l != nil {
			color, desc = l.Color, l.Description
		}
		if err := e.ensureLabel(ctx, name, color, desc); err != nil {
			return err
		}
	}
	return nil
}

func (e *metaSync) resolveIssueMilestone(ctx context.Context, ref *sdkmodel.MilestoneRef) (string, error) {
	if ref == nil {
		return "", nil
	}
	title := strings.TrimSpace(ref.Title)
	catalog, err := e.ensureSourceMilestones(ctx)
	if err != nil {
		return "", err
	}
	var srcMs sdkmodel.Milestone
	found := false
	if title != "" {
		srcMs, found = catalog.byTitle[title]
	}
	if !found && ref.Number != "" {
		if m, ok := catalog.byNumber[ref.Number]; ok {
			srcMs, found = m, true
			if title == "" {
				title = m.Title
			}
		}
	}
	if !found {
		if title == "" {
			e.noteDegraded("issue milestone reference %q unresolved on target, skipped", ref.Number)
			return "", nil
		}
		srcMs = sdkmodel.Milestone{Title: title}
	}
	key := strings.TrimSpace(srcMs.Title)
	if key == "" {
		e.noteDegraded("issue milestone reference %q has no title, skipped", ref.Number)
		return "", nil
	}
	targetNumber, err := e.mappingTargetNumber(ctx, model.MigrationObjectMilestone, key)
	if err != nil {
		return "", err
	}
	if targetNumber == "" {
		e.noteDegraded("issue milestone %q has no target mapping, skipped", key)
		return "", nil
	}
	return targetNumber, nil
}

func (e *metaSync) buildDesiredIssue(ctx context.Context, src *sdkmodel.Issue) (*sdkmodel.Issue, error) {
	if src == nil {
		return nil, errors.New("source issue is nil")
	}
	if strings.TrimSpace(src.Number) == "" {
		return nil, errors.New("source issue number is empty")
	}
	labels := append([]string(nil), src.Labels...)
	if err := e.ensureIssueLabels(ctx, labels); err != nil {
		return nil, err
	}
	milestoneNumber, err := e.resolveIssueMilestone(ctx, src.Milestone)
	if err != nil {
		return nil, err
	}
	assignees := e.mapAssignees(ctx, src.Assignees)
	state := src.State
	if state != sdkmodel.IssueStateClosed {
		state = sdkmodel.IssueStateOpen
	}
	desired := &sdkmodel.Issue{
		Number: src.Number, Title: src.Title, Body: src.Body, State: state,
		Labels: labels, Assignees: assignees,
	}
	if milestoneNumber != "" {
		title := ""
		if src.Milestone != nil {
			title = src.Milestone.Title
		}
		desired.Milestone = &sdkmodel.MilestoneRef{Number: milestoneNumber, Title: title}
	}
	return desired, nil
}

// ensureIssue 幂等创建/收敛源 Issue,返回目标 Issue 编号。
func (e *metaSync) ensureIssue(ctx context.Context, src *sdkmodel.Issue) (string, error) {
	if err := e.requireMeta(); err != nil {
		return "", err
	}
	desired, err := e.buildDesiredIssue(ctx, src)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(src.Number)
	existing, err := e.findMapping(ctx, model.MigrationObjectIssue, key)
	if err != nil {
		return "", err
	}
	// 断点/模糊失败续迁:映射已存在但目标编号为空(pending,或上次 CreateIssue
	// 返回错误但平台侧其实已创建导致 failed)时,先收养目标侧同内容对象,绝不重复创建。
	adoptable := existing != nil && existing.TargetNumber == "" &&
		(existing.Status == model.MigrationMappingPending || existing.Status == model.MigrationMappingFailed)
	if existing != nil && existing.TargetNumber != "" {
		targetNumber, cerr := e.convergeIssue(ctx, existing, desired)
		if cerr != nil {
			e.markMappingFailed(ctx, existing, cerr)
			return "", cerr
		}
		existing.SourceUpdatedAt = src.UpdatedAt
		if serr := e.saveConverged(ctx, existing, migration.IssueFingerprint(src)); serr != nil {
			return "", serr
		}
		return targetNumber, nil
	}
	m, err := e.beginMapping(ctx, model.MigrationObjectIssue, key)
	if err != nil {
		return "", err
	}
	if adoptable && m.TargetNumber == "" {
		tgt, ferr := e.findTargetIssueCandidate(ctx, desired)
		if ferr != nil {
			return "", ferr
		}
		if tgt != nil && strings.TrimSpace(tgt.Number) != "" {
			m.TargetNumber = tgt.Number
			// 先持久化采纳的目标编号:后续收敛失败时 markMappingFailed 仍保留
			// target_number,重试走收敛分支而不是再次创建。
			if serr := e.persistMapping(ctx, m); serr != nil {
				return "", serr
			}
			targetNumber, cerr := e.convergeIssue(ctx, m, desired)
			if cerr != nil {
				e.markMappingFailed(ctx, m, cerr)
				return "", cerr
			}
			m.SourceUpdatedAt = src.UpdatedAt
			if serr := e.saveConverged(ctx, m, migration.IssueFingerprint(src)); serr != nil {
				return "", serr
			}
			return targetNumber, nil
		}
	}
	if m.TargetNumber != "" {
		targetNumber, cerr := e.convergeIssue(ctx, m, desired)
		if cerr != nil {
			e.markMappingFailed(ctx, m, cerr)
			return "", cerr
		}
		m.SourceUpdatedAt = src.UpdatedAt
		if serr := e.saveConverged(ctx, m, migration.IssueFingerprint(src)); serr != nil {
			return "", serr
		}
		return targetNumber, nil
	}
	owner, repo := e.tgtOwnerRepo()
	created, cerr := e.meta.CreateIssue(ctx, e.tgtPlat, owner, repo, sdkprov.CreateIssueOptions{
		Owner: owner, Repo: repo,
		Title: desired.Title, Body: desired.Body,
		Labels: desired.Labels, Assignees: desired.Assignees,
		Milestone: milestoneNumberValue(desired.Milestone),
	})
	if cerr != nil {
		e.markMappingFailed(ctx, m, cerr)
		return "", errors.Wrapf(cerr, "create issue #%s", key)
	}
	if created == nil || strings.TrimSpace(created.Number) == "" {
		err := errors.Newf("created issue #%s has no target number", key)
		e.markMappingFailed(ctx, m, err)
		return "", err
	}
	m.TargetNumber = created.Number
	m.SourceUpdatedAt = src.UpdatedAt
	fp := migration.IssueFingerprint(src)
	// 先落目标编号:后续状态收敛失败时重跑走收敛路径,不会重复创建。
	if serr := e.saveConverged(ctx, m, fp); serr != nil {
		return "", serr
	}
	if serr := e.convergeIssueState(ctx, created.Number, created, desired.State); serr != nil {
		e.markMappingFailed(ctx, m, serr)
		return "", serr
	}
	return created.Number, nil
}

func (e *metaSync) findTargetIssueCandidate(ctx context.Context, desired *sdkmodel.Issue) (*sdkmodel.Issue, error) {
	owner, repo := e.tgtOwnerRepo()
	list, err := e.meta.ListIssues(ctx, e.tgtPlat, owner, repo)
	if err != nil {
		return nil, errors.Wrap(err, "list target issues")
	}
	var match *sdkmodel.Issue
	count := 0
	for _, is := range list {
		if is == nil || is.IsPullRequest {
			continue
		}
		if is.Title == desired.Title && is.Body == desired.Body {
			match = is
			count++
		}
	}
	if count == 1 {
		return match, nil
	}
	return nil, nil
}

func (e *metaSync) convergeIssueState(ctx context.Context, targetNumber string, cur *sdkmodel.Issue, want sdkmodel.IssueState) error {
	if want != sdkmodel.IssueStateClosed {
		want = sdkmodel.IssueStateOpen
	}
	curState := sdkmodel.IssueStateOpen
	if cur != nil && cur.State == sdkmodel.IssueStateClosed {
		curState = sdkmodel.IssueStateClosed
	}
	if curState == want {
		if cur != nil {
			cur.State = want
		}
		return nil
	}
	owner, repo := e.tgtOwnerRepo()
	var (
		updated *sdkmodel.Issue
		err     error
	)
	if want == sdkmodel.IssueStateClosed {
		updated, err = e.meta.CloseIssue(ctx, e.tgtPlat, owner, repo, targetNumber)
		if err != nil {
			return errors.Wrapf(err, "close target issue %s", targetNumber)
		}
	} else {
		updated, err = e.meta.ReopenIssue(ctx, e.tgtPlat, owner, repo, targetNumber)
		if err != nil {
			return errors.Wrapf(err, "reopen target issue %s", targetNumber)
		}
	}
	if cur != nil {
		if updated != nil && updated.State != "" {
			cur.State = updated.State
		} else {
			cur.State = want
		}
	}
	return nil
}

func (e *metaSync) convergeIssue(ctx context.Context, m *model.MigrationMapping, desired *sdkmodel.Issue) (string, error) {
	targetNumber := m.TargetNumber
	owner, repo := e.tgtOwnerRepo()
	cur, err := e.meta.GetIssue(ctx, e.tgtPlat, owner, repo, targetNumber)
	if err != nil {
		return targetNumber, errors.Wrapf(err, "get target issue %s", targetNumber)
	}
	if err := e.convergeIssueState(ctx, targetNumber, cur, desired.State); err != nil {
		return targetNumber, err
	}
	opts := sdkprov.UpdateIssueOptions{}
	changed := false
	if desired.Title != cur.Title {
		opts.Title = desired.Title
		changed = true
	}
	if desired.Body != cur.Body {
		body := desired.Body
		opts.BodyPatch = &body
		changed = true
	}
	if !sameStringSet(desired.Labels, cur.Labels) {
		labels := make([]string, len(desired.Labels))
		copy(labels, desired.Labels)
		opts.LabelsPatch = &labels
		changed = true
	}
	if !sameStringSet(desired.Assignees, cur.Assignees) {
		assignees := make([]string, len(desired.Assignees))
		copy(assignees, desired.Assignees)
		opts.AssigneesPatch = &assignees
		changed = true
	}
	desMs := milestoneNumberValue(desired.Milestone)
	curMs := milestoneNumberValue(cur.Milestone)
	if desMs != curMs {
		ms := desMs
		opts.MilestonePatch = &ms
		changed = true
	}
	if changed {
		if _, uerr := e.meta.UpdateIssue(ctx, e.tgtPlat, owner, repo, targetNumber, opts); uerr != nil {
			return targetNumber, errors.Wrapf(uerr, "update target issue %s", targetNumber)
		}
	}
	return targetNumber, nil
}

// --- Issue comment ensure ---

func (e *metaSync) ensureIssueComment(ctx context.Context, targetIssueNumber string, c *sdkmodel.IssueComment) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	if c == nil || c.System {
		return nil
	}
	key := strconv.FormatInt(c.ID, 10)
	if c.ID == 0 {
		return errors.New("source issue comment id is empty")
	}
	owner, repo := e.tgtOwnerRepo()
	existing, err := e.findMapping(ctx, model.MigrationObjectIssueComment, key)
	if err != nil {
		return err
	}
	// 断点/模糊失败续迁:映射已存在但目标编号为空(pending 或 CreateIssueComment
	// 返回错误但平台侧已创建导致 failed)时,先收养目标侧同正文评论,绝不重复创建。
	adoptable := existing != nil && existing.TargetNumber == "" &&
		(existing.Status == model.MigrationMappingPending || existing.Status == model.MigrationMappingFailed)
	if existing != nil && existing.TargetNumber != "" {
		handled, cerr := e.convergeIssueComment(ctx, existing, targetIssueNumber, c)
		if cerr != nil {
			e.markMappingFailed(ctx, existing, cerr)
			return cerr
		}
		if handled {
			return nil
		}
		// 目标评论已不存在:清空编号重置 pending 后重建。
		existing.TargetNumber = ""
		existing.Status = model.MigrationMappingPending
		existing.LastError = ""
		existing.MigratedAt = nil
		if serr := e.persistMapping(ctx, existing); serr != nil {
			return serr
		}
	}
	m, err := e.beginMapping(ctx, model.MigrationObjectIssueComment, key)
	if err != nil {
		return err
	}
	if adoptable && m.TargetNumber == "" {
		comments, lerr := e.meta.ListIssueComments(ctx, e.tgtPlat, owner, repo, targetIssueNumber)
		if lerr != nil {
			return errors.Wrap(lerr, "list target issue comments")
		}
		if match := findTargetCommentCandidate(comments, c); match != nil && match.ID != 0 {
			m.TargetNumber = strconv.FormatInt(match.ID, 10)
			m.SourceUpdatedAt = c.UpdatedAt
			return e.saveConverged(ctx, m, migration.IssueCommentFingerprint(c))
		}
	}
	if m.TargetNumber != "" {
		handled, cerr := e.convergeIssueComment(ctx, m, targetIssueNumber, c)
		if cerr != nil {
			e.markMappingFailed(ctx, m, cerr)
			return cerr
		}
		if handled {
			return nil
		}
	}
	created, cerr := e.meta.CreateIssueComment(ctx, e.tgtPlat, owner, repo, targetIssueNumber, c.Body)
	if cerr != nil {
		e.markMappingFailed(ctx, m, cerr)
		return errors.Wrapf(cerr, "create issue comment %s", key)
	}
	if created == nil || created.ID == 0 {
		err := errors.Newf("created issue comment %s has no target id", key)
		e.markMappingFailed(ctx, m, err)
		return err
	}
	m.TargetNumber = strconv.FormatInt(created.ID, 10)
	m.SourceUpdatedAt = c.UpdatedAt
	return e.saveConverged(ctx, m, migration.IssueCommentFingerprint(c))
}

// findTargetCommentCandidate 在目标评论中查找源评论的收养候选:
// 先按正文唯一匹配;同正文多条时再用作者用户名消歧。System 评论不参与。
func findTargetCommentCandidate(comments []*sdkmodel.IssueComment, src *sdkmodel.IssueComment) *sdkmodel.IssueComment {
	var matches []*sdkmodel.IssueComment
	for _, tc := range comments {
		if tc == nil || tc.System {
			continue
		}
		if tc.Body == src.Body {
			matches = append(matches, tc)
		}
	}
	if len(matches) == 1 {
		return matches[0]
	}
	if len(matches) > 1 && src.Author != nil && strings.TrimSpace(src.Author.Username) != "" {
		srcAuthor := strings.TrimSpace(src.Author.Username)
		var byAuthor []*sdkmodel.IssueComment
		for _, tc := range matches {
			if tc.Author != nil && strings.EqualFold(strings.TrimSpace(tc.Author.Username), srcAuthor) {
				byAuthor = append(byAuthor, tc)
			}
		}
		if len(byAuthor) == 1 {
			return byAuthor[0]
		}
	}
	return nil
}

// convergeIssueComment 收敛已映射评论。返回 handled=false 表示目标评论不存在(调用方重建)。
func (e *metaSync) convergeIssueComment(ctx context.Context, m *model.MigrationMapping, targetIssueNumber string, c *sdkmodel.IssueComment) (bool, error) {
	targetID, err := strconv.ParseInt(m.TargetNumber, 10, 64)
	if err != nil {
		return true, errors.Newf("invalid target comment id %q", m.TargetNumber)
	}
	owner, repo := e.tgtOwnerRepo()
	comments, err := e.meta.ListIssueComments(ctx, e.tgtPlat, owner, repo, targetIssueNumber)
	if err != nil {
		return true, errors.Wrap(err, "list target issue comments")
	}
	var target *sdkmodel.IssueComment
	for _, tc := range comments {
		if tc != nil && tc.ID == targetID {
			target = tc
			break
		}
	}
	if target == nil {
		return false, nil
	}
	if target.Body != c.Body {
		if _, uerr := e.meta.UpdateIssueComment(ctx, e.tgtPlat, owner, repo, targetIssueNumber, targetID, c.Body); uerr != nil {
			return true, errors.Wrapf(uerr, "update issue comment %d", targetID)
		}
	}
	m.SourceUpdatedAt = c.UpdatedAt
	if serr := e.saveConverged(ctx, m, migration.IssueCommentFingerprint(c)); serr != nil {
		return true, serr
	}
	return true, nil
}

// --- 种子入口(按对象类别) ---

func (e *metaSync) seedLabels(ctx context.Context) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	owner, repo := e.srcOwnerRepo()
	labels, err := e.meta.ListLabels(ctx, e.srcPlat, owner, repo)
	if err != nil {
		return errors.Wrap(err, "list source labels")
	}
	sorted := make([]*sdkmodel.Label, 0, len(labels))
	for _, l := range labels {
		if l != nil && strings.TrimSpace(l.Name) != "" {
			sorted = append(sorted, l)
		}
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	for _, l := range sorted {
		if err := e.ensureLabel(ctx, l.Name, l.Color, l.Description); err != nil {
			return err
		}
	}
	return nil
}

func (e *metaSync) seedMilestones(ctx context.Context) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	owner, repo := e.srcOwnerRepo()
	list, err := e.meta.ListMilestones(ctx, e.srcPlat, owner, repo)
	if err != nil {
		return errors.Wrap(err, "list source milestones")
	}
	sorted := make([]sdkmodel.Milestone, 0, len(list))
	for _, m := range list {
		if strings.TrimSpace(m.Title) != "" {
			sorted = append(sorted, m)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Title != sorted[j].Title {
			return sorted[i].Title < sorted[j].Title
		}
		return sorted[i].Number < sorted[j].Number
	})
	for _, m := range sorted {
		if err := e.ensureMilestone(ctx, m, ""); err != nil {
			return err
		}
	}
	return nil
}

func metaIIDLess(a, b string) bool {
	ai, aErr := strconv.ParseInt(strings.TrimSpace(a), 10, 64)
	bi, bErr := strconv.ParseInt(strings.TrimSpace(b), 10, 64)
	if aErr == nil && bErr == nil {
		if ai != bi {
			return ai < bi
		}
		return a < b
	}
	if aErr == nil {
		return true
	}
	if bErr == nil {
		return false
	}
	return a < b
}

func (e *metaSync) seedIssuesAndComments(ctx context.Context, includeComments bool) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	owner, repo := e.srcOwnerRepo()
	issues, err := e.meta.ListIssues(ctx, e.srcPlat, owner, repo)
	if err != nil {
		return errors.Wrap(err, "list source issues")
	}
	filtered := make([]*sdkmodel.Issue, 0, len(issues))
	for _, is := range issues {
		if is == nil || is.IsPullRequest || strings.TrimSpace(is.Number) == "" {
			continue
		}
		filtered = append(filtered, is)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		return metaIIDLess(filtered[i].Number, filtered[j].Number)
	})
	for _, is := range filtered {
		targetNumber, err := e.ensureIssue(ctx, is)
		if err != nil {
			return err
		}
		if !includeComments {
			continue
		}
		comments, lerr := e.meta.ListIssueComments(ctx, e.srcPlat, owner, repo, is.Number)
		if lerr != nil {
			return errors.Wrapf(lerr, "list source comments for issue #%s", is.Number)
		}
		sorted := make([]*sdkmodel.IssueComment, 0, len(comments))
		for _, c := range comments {
			if c != nil && !c.System {
				sorted = append(sorted, c)
			}
		}
		sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
		for _, c := range sorted {
			if err := e.ensureIssueComment(ctx, targetNumber, c); err != nil {
				return err
			}
		}
	}
	return nil
}
