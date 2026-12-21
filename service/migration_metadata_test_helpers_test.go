package service

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/git-ferry-core/model"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
	sdkprov "github.com/yi-nology/go-git-platform/provider"
)

// fakeMetaBucket 单个仓库(owner/repo)的内存对象集合。
type fakeMetaBucket struct {
	labels        map[string]*sdkmodel.Label
	milestones    map[string]*sdkmodel.Milestone
	issues        map[string]*sdkmodel.Issue
	issueComments map[string]map[int64]*sdkmodel.IssueComment
	crs           map[string]*sdkmodel.ChangeRequest
	crNotes       map[string]map[string]*sdkmodel.IssueComment
	releases      map[string]*sdkmodel.ReleaseInfo
	repo          *sdkmodel.PlatformRepo
	protections   map[string]*sdkmodel.BranchProtection
	collaborators map[string]*sdkmodel.Collaborator
	nextIssue     int64
	nextMilestone int64
	nextComment   int64
	nextNote      int64
	nextCR        int64
	nextRelease   int64
}

// fakeMigrationMetadata 内存版 migrationMetadata 实现,供元数据引擎/种子测试使用。
// 写方法均计入 writes(重跑幂等断言),所有方法可经 setMethodError 注入错误。
type fakeMigrationMetadata struct {
	buckets     map[string]*fakeMetaBucket
	calls       map[string]int
	writes      map[string]int
	errByMethod map[string]error
	callLog     []string
}

var _ migrationMetadata = (*fakeMigrationMetadata)(nil)

func newFakeMigrationMetadata() *fakeMigrationMetadata {
	return &fakeMigrationMetadata{
		buckets:     map[string]*fakeMetaBucket{},
		calls:       map[string]int{},
		writes:      map[string]int{},
		errByMethod: map[string]error{},
	}
}

func (f *fakeMigrationMetadata) bucket(owner, repo string) *fakeMetaBucket {
	key := owner + "/" + repo
	b := f.buckets[key]
	if b == nil {
		b = &fakeMetaBucket{
			labels:        map[string]*sdkmodel.Label{},
			milestones:    map[string]*sdkmodel.Milestone{},
			issues:        map[string]*sdkmodel.Issue{},
			issueComments: map[string]map[int64]*sdkmodel.IssueComment{},
			crs:           map[string]*sdkmodel.ChangeRequest{},
			crNotes:       map[string]map[string]*sdkmodel.IssueComment{},
			releases:      map[string]*sdkmodel.ReleaseInfo{},
			protections:   map[string]*sdkmodel.BranchProtection{},
			collaborators: map[string]*sdkmodel.Collaborator{},
		}
		f.buckets[key] = b
	}
	return b
}

func (f *fakeMigrationMetadata) startCall(method string) error {
	f.calls[method]++
	f.callLog = append(f.callLog, method)
	if err := f.errByMethod[method]; err != nil {
		return err
	}
	return nil
}

func (f *fakeMigrationMetadata) recordWrite(method string) {
	f.writes[method]++
}

func (f *fakeMigrationMetadata) setMethodError(method string, err error) {
	f.errByMethod[method] = err
}

func (f *fakeMigrationMetadata) clearMethodError(method string) {
	delete(f.errByMethod, method)
}

func (f *fakeMigrationMetadata) writeCount(method string) int { return f.writes[method] }

func (f *fakeMigrationMetadata) totalWrites() int {
	n := 0
	for _, v := range f.writes {
		n += v
	}
	return n
}

func (f *fakeMigrationMetadata) callCount(method string) int { return f.calls[method] }

// resetCounts 重置调用/写计数(不重置内存对象)。
func (f *fakeMigrationMetadata) resetCounts() {
	f.calls = map[string]int{}
	f.writes = map[string]int{}
	f.callLog = nil
}

// ---- clone helpers ----

func fakeCloneLabel(l *sdkmodel.Label) *sdkmodel.Label {
	if l == nil {
		return nil
	}
	c := *l
	return &c
}

func fakeCloneMilestone(m *sdkmodel.Milestone) sdkmodel.Milestone {
	c := *m
	if m.DueOn != nil {
		t := *m.DueOn
		c.DueOn = &t
	}
	return c
}

func fakeCloneIssue(i *sdkmodel.Issue) *sdkmodel.Issue {
	if i == nil {
		return nil
	}
	c := *i
	c.Labels = append([]string(nil), i.Labels...)
	c.Assignees = append([]string(nil), i.Assignees...)
	if i.Milestone != nil {
		m := *i.Milestone
		c.Milestone = &m
	}
	if i.ClosedAt != nil {
		t := *i.ClosedAt
		c.ClosedAt = &t
	}
	if i.Author != nil {
		a := *i.Author
		c.Author = &a
	}
	return &c
}

func fakeCloneIssueComment(c *sdkmodel.IssueComment) *sdkmodel.IssueComment {
	if c == nil {
		return nil
	}
	cc := *c
	if c.Author != nil {
		a := *c.Author
		cc.Author = &a
	}
	return &cc
}

func fakeCloneCR(c *sdkmodel.ChangeRequest) *sdkmodel.ChangeRequest {
	if c == nil {
		return nil
	}
	cc := *c
	cc.Labels = append([]string(nil), c.Labels...)
	cc.Assignees = append([]*sdkmodel.CRUser(nil), c.Assignees...)
	cc.Reviewers = append([]*sdkmodel.CRUser(nil), c.Reviewers...)
	if c.Author != nil {
		a := *c.Author
		cc.Author = &a
	}
	return &cc
}

func fakeCloneRelease(r *sdkmodel.ReleaseInfo) *sdkmodel.ReleaseInfo {
	if r == nil {
		return nil
	}
	c := *r
	return &c
}

func fakeCloneProtection(b *sdkmodel.BranchProtection) *sdkmodel.BranchProtection {
	if b == nil {
		return nil
	}
	c := *b
	c.Contexts = append([]string(nil), b.Contexts...)
	c.PushWhitelistUsernames = append([]string(nil), b.PushWhitelistUsernames...)
	c.PushWhitelistTeams = append([]string(nil), b.PushWhitelistTeams...)
	if b.RequireCodeOwnerReviews != nil {
		v := *b.RequireCodeOwnerReviews
		c.RequireCodeOwnerReviews = &v
	}
	if b.EnforceAdmins != nil {
		v := *b.EnforceAdmins
		c.EnforceAdmins = &v
	}
	return &c
}

func fakeCloneRepo(r *sdkmodel.PlatformRepo) *sdkmodel.PlatformRepo {
	if r == nil {
		return nil
	}
	c := *r
	return &c
}

func fakeCloneCollaborator(c *sdkmodel.Collaborator) *sdkmodel.Collaborator {
	if c == nil {
		return nil
	}
	cc := *c
	return &cc
}

func fakeParsePositiveInt(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// ---- seeding helpers (tests) ----

func (f *fakeMigrationMetadata) seedLabel(owner, repo string, l sdkmodel.Label) *sdkmodel.Label {
	b := f.bucket(owner, repo)
	stored := fakeCloneLabel(&l)
	b.labels[stored.Name] = stored
	return stored
}

func (f *fakeMigrationMetadata) seedMilestone(owner, repo string, m sdkmodel.Milestone) *sdkmodel.Milestone {
	b := f.bucket(owner, repo)
	stored := fakeCloneMilestone(&m)
	if stored.Number == "" {
		b.nextMilestone++
		stored.Number = strconv.FormatInt(b.nextMilestone, 10)
	}
	if n := fakeParsePositiveInt(stored.Number); n > b.nextMilestone {
		b.nextMilestone = n
	}
	if stored.State == "" {
		stored.State = sdkmodel.MilestoneStateOpen
	}
	b.milestones[stored.Number] = &stored
	return &stored
}

func (f *fakeMigrationMetadata) seedIssue(owner, repo string, is sdkmodel.Issue) *sdkmodel.Issue {
	b := f.bucket(owner, repo)
	stored := fakeCloneIssue(&is)
	if stored.Number == "" {
		b.nextIssue++
		stored.Number = strconv.FormatInt(b.nextIssue, 10)
	}
	if n := fakeParsePositiveInt(stored.Number); n > b.nextIssue {
		b.nextIssue = n
	}
	if stored.State == "" {
		stored.State = sdkmodel.IssueStateOpen
	}
	b.issues[stored.Number] = stored
	return stored
}

func (f *fakeMigrationMetadata) seedIssueComment(owner, repo, issueNumber string, c sdkmodel.IssueComment) *sdkmodel.IssueComment {
	b := f.bucket(owner, repo)
	stored := fakeCloneIssueComment(&c)
	if stored.ID == 0 {
		b.nextComment++
		stored.ID = b.nextComment
	}
	if stored.ID > b.nextComment {
		b.nextComment = stored.ID
	}
	cm := b.issueComments[issueNumber]
	if cm == nil {
		cm = map[int64]*sdkmodel.IssueComment{}
		b.issueComments[issueNumber] = cm
	}
	cm[stored.ID] = stored
	return stored
}

func (f *fakeMigrationMetadata) seedRepository(owner, repo string, r sdkmodel.PlatformRepo) *sdkmodel.PlatformRepo {
	b := f.bucket(owner, repo)
	stored := fakeCloneRepo(&r)
	b.repo = stored
	return stored
}

func (f *fakeMigrationMetadata) seedCollaborator(owner, repo, username, permission string) *sdkmodel.Collaborator {
	b := f.bucket(owner, repo)
	c := &sdkmodel.Collaborator{Username: username, Permission: permission}
	b.collaborators[username] = c
	return c
}

func (f *fakeMigrationMetadata) seedCR(owner, repo string, cr sdkmodel.ChangeRequest) *sdkmodel.ChangeRequest {
	b := f.bucket(owner, repo)
	stored := fakeCloneCR(&cr)
	if stored.Number == "" {
		b.nextCR++
		stored.Number = strconv.FormatInt(b.nextCR, 10)
	}
	if n := fakeParsePositiveInt(stored.Number); n > b.nextCR {
		b.nextCR = n
	}
	if stored.State == "" {
		stored.State = sdkmodel.CRStateOpened
	}
	b.crs[stored.Number] = stored
	return stored
}

func (f *fakeMigrationMetadata) seedCRNote(owner, repo, crNumber string, note sdkmodel.IssueComment) *sdkmodel.IssueComment {
	b := f.bucket(owner, repo)
	stored := fakeCloneIssueComment(&note)
	if stored.ID == 0 {
		b.nextNote++
		stored.ID = b.nextNote
	}
	if stored.ID > b.nextNote {
		b.nextNote = stored.ID
	}
	nm := b.crNotes[crNumber]
	if nm == nil {
		nm = map[string]*sdkmodel.IssueComment{}
		b.crNotes[crNumber] = nm
	}
	nm[strconv.FormatInt(stored.ID, 10)] = stored
	return stored
}

func (f *fakeMigrationMetadata) seedRelease(owner, repo string, r sdkmodel.ReleaseInfo) *sdkmodel.ReleaseInfo {
	b := f.bucket(owner, repo)
	stored := fakeCloneRelease(&r)
	b.releases[stored.TagName] = stored
	return stored
}

func (f *fakeMigrationMetadata) seedProtection(owner, repo string, bp sdkmodel.BranchProtection) *sdkmodel.BranchProtection {
	b := f.bucket(owner, repo)
	stored := fakeCloneProtection(&bp)
	b.protections[fakeProtectionKey(stored)] = stored
	return stored
}

// ---- inspection helpers (tests) ----

func (f *fakeMigrationMetadata) storedLabel(owner, repo, name string) *sdkmodel.Label {
	return f.bucket(owner, repo).labels[name]
}

func (f *fakeMigrationMetadata) storedIssue(owner, repo, number string) *sdkmodel.Issue {
	return f.bucket(owner, repo).issues[number]
}

func (f *fakeMigrationMetadata) storedMilestone(owner, repo, number string) *sdkmodel.Milestone {
	return f.bucket(owner, repo).milestones[number]
}

func (f *fakeMigrationMetadata) storedIssueComment(owner, repo, issueNumber string, id int64) *sdkmodel.IssueComment {
	cm := f.bucket(owner, repo).issueComments[issueNumber]
	if cm == nil {
		return nil
	}
	return cm[id]
}

func (f *fakeMigrationMetadata) issueComments(owner, repo, issueNumber string) []*sdkmodel.IssueComment {
	cm := f.bucket(owner, repo).issueComments[issueNumber]
	out := make([]*sdkmodel.IssueComment, 0, len(cm))
	for _, c := range cm {
		out = append(out, fakeCloneIssueComment(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (f *fakeMigrationMetadata) labelCount(owner, repo string) int {
	return len(f.bucket(owner, repo).labels)
}

func (f *fakeMigrationMetadata) milestoneCount(owner, repo string) int {
	return len(f.bucket(owner, repo).milestones)
}

func (f *fakeMigrationMetadata) issueCount(owner, repo string) int {
	return len(f.bucket(owner, repo).issues)
}

func (f *fakeMigrationMetadata) releaseCount(owner, repo string) int {
	return len(f.bucket(owner, repo).releases)
}

func (f *fakeMigrationMetadata) collaborator(owner, repo, username string) *sdkmodel.Collaborator {
	return f.bucket(owner, repo).collaborators[username]
}

func (f *fakeMigrationMetadata) storedCR(owner, repo, number string) *sdkmodel.ChangeRequest {
	return f.bucket(owner, repo).crs[number]
}

func (f *fakeMigrationMetadata) crNotes(owner, repo, crNumber string) []*sdkmodel.IssueComment {
	nm := f.bucket(owner, repo).crNotes[crNumber]
	out := make([]*sdkmodel.IssueComment, 0, len(nm))
	for _, c := range nm {
		out = append(out, fakeCloneIssueComment(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (f *fakeMigrationMetadata) storedRelease(owner, repo, tag string) *sdkmodel.ReleaseInfo {
	return f.bucket(owner, repo).releases[tag]
}

func (f *fakeMigrationMetadata) storedProtection(owner, repo, key string) *sdkmodel.BranchProtection {
	return f.bucket(owner, repo).protections[key]
}

func (f *fakeMigrationMetadata) storedRepo(owner, repo string) *sdkmodel.PlatformRepo {
	return f.bucket(owner, repo).repo
}

// ---- migrationMetadata implementation ----

func (f *fakeMigrationMetadata) ListLabels(_ context.Context, _ *model.Platform, owner, repo string) ([]*sdkmodel.Label, error) {
	if err := f.startCall("ListLabels"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	out := make([]*sdkmodel.Label, 0, len(b.labels))
	for _, l := range b.labels {
		out = append(out, fakeCloneLabel(l))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *fakeMigrationMetadata) CreateLabel(_ context.Context, _ *model.Platform, owner, repo string, opts sdkprov.CreateLabelOptions) (*sdkmodel.Label, error) {
	if err := f.startCall("CreateLabel"); err != nil {
		return nil, err
	}
	f.recordWrite("CreateLabel")
	b := f.bucket(owner, repo)
	if _, ok := b.labels[opts.Name]; ok {
		return nil, errors.Newf("label %s already exists", opts.Name)
	}
	l := &sdkmodel.Label{Name: opts.Name, Color: opts.Color, Description: opts.Description}
	b.labels[l.Name] = l
	return fakeCloneLabel(l), nil
}

func (f *fakeMigrationMetadata) UpdateLabel(_ context.Context, _ *model.Platform, owner, repo, name string, opts sdkprov.UpdateLabelOptions) (*sdkmodel.Label, error) {
	if err := f.startCall("UpdateLabel"); err != nil {
		return nil, err
	}
	f.recordWrite("UpdateLabel")
	b := f.bucket(owner, repo)
	cur, ok := b.labels[name]
	if !ok {
		return nil, errors.Newf("label %s not found", name)
	}
	if opts.NewName != nil && *opts.NewName != "" && *opts.NewName != name {
		newName := *opts.NewName
		if _, exists := b.labels[newName]; exists {
			return nil, errors.Newf("label %s already exists", newName)
		}
		delete(b.labels, name)
		cur.Name = newName
		b.labels[newName] = cur
	}
	if opts.Color != nil {
		cur.Color = *opts.Color
	}
	if opts.Description != nil {
		cur.Description = *opts.Description
	}
	return fakeCloneLabel(cur), nil
}

func (f *fakeMigrationMetadata) DeleteLabel(_ context.Context, _ *model.Platform, owner, repo, name string) error {
	if err := f.startCall("DeleteLabel"); err != nil {
		return err
	}
	f.recordWrite("DeleteLabel")
	b := f.bucket(owner, repo)
	if _, ok := b.labels[name]; !ok {
		return errors.Newf("label %s not found", name)
	}
	delete(b.labels, name)
	return nil
}

func (f *fakeMigrationMetadata) ListMilestones(_ context.Context, _ *model.Platform, owner, repo string) ([]sdkmodel.Milestone, error) {
	if err := f.startCall("ListMilestones"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	out := make([]sdkmodel.Milestone, 0, len(b.milestones))
	for _, m := range b.milestones {
		out = append(out, fakeCloneMilestone(m))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

func (f *fakeMigrationMetadata) CreateMilestone(_ context.Context, _ *model.Platform, owner, repo string, opts sdkprov.CreateMilestoneOptions) (*sdkmodel.Milestone, error) {
	if err := f.startCall("CreateMilestone"); err != nil {
		return nil, err
	}
	f.recordWrite("CreateMilestone")
	b := f.bucket(owner, repo)
	b.nextMilestone++
	num := strconv.FormatInt(b.nextMilestone, 10)
	m := &sdkmodel.Milestone{
		Number: num, Title: opts.Title, Description: opts.Description,
		State: sdkmodel.MilestoneStateOpen, DueOn: opts.DueOn,
	}
	b.milestones[num] = m
	c := fakeCloneMilestone(m)
	return &c, nil
}

func (f *fakeMigrationMetadata) UpdateMilestone(_ context.Context, _ *model.Platform, owner, repo, number string, opts sdkprov.UpdateMilestoneOptions) (*sdkmodel.Milestone, error) {
	if err := f.startCall("UpdateMilestone"); err != nil {
		return nil, err
	}
	f.recordWrite("UpdateMilestone")
	b := f.bucket(owner, repo)
	cur, ok := b.milestones[number]
	if !ok {
		return nil, errors.Newf("milestone %s not found", number)
	}
	if opts.Title != nil {
		cur.Title = *opts.Title
	}
	if opts.Description != nil {
		cur.Description = *opts.Description
	}
	if opts.State != "" {
		cur.State = opts.State
	}
	if opts.DueOn != nil {
		t := *opts.DueOn
		cur.DueOn = &t
	}
	c := fakeCloneMilestone(cur)
	return &c, nil
}

func (f *fakeMigrationMetadata) DeleteMilestone(_ context.Context, _ *model.Platform, owner, repo, number string) error {
	if err := f.startCall("DeleteMilestone"); err != nil {
		return err
	}
	f.recordWrite("DeleteMilestone")
	b := f.bucket(owner, repo)
	if _, ok := b.milestones[number]; !ok {
		return errors.Newf("milestone %s not found", number)
	}
	delete(b.milestones, number)
	return nil
}

func (f *fakeMigrationMetadata) ListIssues(_ context.Context, _ *model.Platform, owner, repo string) ([]*sdkmodel.Issue, error) {
	if err := f.startCall("ListIssues"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	out := make([]*sdkmodel.Issue, 0, len(b.issues))
	for _, is := range b.issues {
		out = append(out, fakeCloneIssue(is))
	}
	sort.Slice(out, func(i, j int) bool {
		ni, nj := fakeParsePositiveInt(out[i].Number), fakeParsePositiveInt(out[j].Number)
		if ni != nj {
			return ni < nj
		}
		return out[i].Number < out[j].Number
	})
	return out, nil
}

func (f *fakeMigrationMetadata) GetIssue(_ context.Context, _ *model.Platform, owner, repo, number string) (*sdkmodel.Issue, error) {
	if err := f.startCall("GetIssue"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	is, ok := b.issues[number]
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "issue %s not found", number)
	}
	return fakeCloneIssue(is), nil
}

func (f *fakeMigrationMetadata) CreateIssue(_ context.Context, _ *model.Platform, owner, repo string, opts sdkprov.CreateIssueOptions) (*sdkmodel.Issue, error) {
	if err := f.startCall("CreateIssue"); err != nil {
		return nil, err
	}
	f.recordWrite("CreateIssue")
	b := f.bucket(owner, repo)
	b.nextIssue++
	num := strconv.FormatInt(b.nextIssue, 10)
	now := time.Now()
	is := &sdkmodel.Issue{
		Number: num, Title: opts.Title, Body: opts.Body, State: sdkmodel.IssueStateOpen,
		Labels: append([]string(nil), opts.Labels...), Assignees: append([]string(nil), opts.Assignees...),
		CreatedAt: now, UpdatedAt: now,
	}
	if opts.Milestone != "" {
		ref := &sdkmodel.MilestoneRef{Number: opts.Milestone}
		if m, ok := b.milestones[opts.Milestone]; ok {
			ref.Title = m.Title
		}
		is.Milestone = ref
	}
	b.issues[num] = is
	return fakeCloneIssue(is), nil
}

func (f *fakeMigrationMetadata) UpdateIssue(_ context.Context, _ *model.Platform, owner, repo, number string, opts sdkprov.UpdateIssueOptions) (*sdkmodel.Issue, error) {
	if err := f.startCall("UpdateIssue"); err != nil {
		return nil, err
	}
	f.recordWrite("UpdateIssue")
	b := f.bucket(owner, repo)
	cur, ok := b.issues[number]
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "issue %s not found", number)
	}
	if opts.Title != "" {
		cur.Title = opts.Title
	}
	if opts.BodyPatch != nil {
		cur.Body = *opts.BodyPatch
	} else if opts.Body != "" {
		cur.Body = opts.Body
	}
	if opts.LabelsPatch != nil {
		cur.Labels = append([]string(nil), (*opts.LabelsPatch)...)
	} else if len(opts.Labels) > 0 {
		cur.Labels = append([]string(nil), opts.Labels...)
	}
	if opts.AssigneesPatch != nil {
		cur.Assignees = append([]string(nil), (*opts.AssigneesPatch)...)
	} else if len(opts.Assignees) > 0 {
		cur.Assignees = append([]string(nil), opts.Assignees...)
	}
	if opts.MilestonePatch != nil {
		if *opts.MilestonePatch == "" {
			cur.Milestone = nil
		} else {
			ref := &sdkmodel.MilestoneRef{Number: *opts.MilestonePatch}
			if m, ok := b.milestones[*opts.MilestonePatch]; ok {
				ref.Title = m.Title
			}
			cur.Milestone = ref
		}
	} else if opts.Milestone != "" {
		ref := &sdkmodel.MilestoneRef{Number: opts.Milestone}
		if m, ok := b.milestones[opts.Milestone]; ok {
			ref.Title = m.Title
		}
		cur.Milestone = ref
	}
	if opts.State != "" {
		cur.State = opts.State
	}
	cur.UpdatedAt = time.Now()
	return fakeCloneIssue(cur), nil
}

func (f *fakeMigrationMetadata) CloseIssue(_ context.Context, _ *model.Platform, owner, repo, number string) (*sdkmodel.Issue, error) {
	if err := f.startCall("CloseIssue"); err != nil {
		return nil, err
	}
	f.recordWrite("CloseIssue")
	b := f.bucket(owner, repo)
	cur, ok := b.issues[number]
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "issue %s not found", number)
	}
	cur.State = sdkmodel.IssueStateClosed
	now := time.Now()
	cur.ClosedAt = &now
	cur.UpdatedAt = now
	return fakeCloneIssue(cur), nil
}

func (f *fakeMigrationMetadata) ReopenIssue(_ context.Context, _ *model.Platform, owner, repo, number string) (*sdkmodel.Issue, error) {
	if err := f.startCall("ReopenIssue"); err != nil {
		return nil, err
	}
	f.recordWrite("ReopenIssue")
	b := f.bucket(owner, repo)
	cur, ok := b.issues[number]
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "issue %s not found", number)
	}
	cur.State = sdkmodel.IssueStateOpen
	cur.ClosedAt = nil
	cur.UpdatedAt = time.Now()
	return fakeCloneIssue(cur), nil
}

func (f *fakeMigrationMetadata) ListIssueComments(_ context.Context, _ *model.Platform, owner, repo, number string) ([]*sdkmodel.IssueComment, error) {
	if err := f.startCall("ListIssueComments"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	cm := b.issueComments[number]
	out := make([]*sdkmodel.IssueComment, 0, len(cm))
	for _, c := range cm {
		out = append(out, fakeCloneIssueComment(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (f *fakeMigrationMetadata) CreateIssueComment(_ context.Context, _ *model.Platform, owner, repo, number, body string) (*sdkmodel.IssueComment, error) {
	if err := f.startCall("CreateIssueComment"); err != nil {
		return nil, err
	}
	f.recordWrite("CreateIssueComment")
	b := f.bucket(owner, repo)
	b.nextComment++
	now := time.Now()
	c := &sdkmodel.IssueComment{ID: b.nextComment, Body: body, CreatedAt: now, UpdatedAt: now}
	cm := b.issueComments[number]
	if cm == nil {
		cm = map[int64]*sdkmodel.IssueComment{}
		b.issueComments[number] = cm
	}
	cm[c.ID] = c
	return fakeCloneIssueComment(c), nil
}

func (f *fakeMigrationMetadata) UpdateIssueComment(_ context.Context, _ *model.Platform, owner, repo, number string, commentID int64, body string) (*sdkmodel.IssueComment, error) {
	if err := f.startCall("UpdateIssueComment"); err != nil {
		return nil, err
	}
	f.recordWrite("UpdateIssueComment")
	b := f.bucket(owner, repo)
	cm := b.issueComments[number]
	cur, ok := cm[commentID]
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "issue comment %d not found", commentID)
	}
	cur.Body = body
	cur.UpdatedAt = time.Now()
	return fakeCloneIssueComment(cur), nil
}

func (f *fakeMigrationMetadata) DeleteIssueComment(_ context.Context, _ *model.Platform, owner, repo, number string, commentID int64) error {
	if err := f.startCall("DeleteIssueComment"); err != nil {
		return err
	}
	f.recordWrite("DeleteIssueComment")
	b := f.bucket(owner, repo)
	cm := b.issueComments[number]
	if _, ok := cm[commentID]; !ok {
		return errors.Wrapf(sdkprov.ErrNotFound, "issue comment %d not found", commentID)
	}
	delete(cm, commentID)
	return nil
}

func (f *fakeMigrationMetadata) ListCRs(_ context.Context, _ *model.Platform, owner, repo string) ([]*sdkmodel.ChangeRequest, error) {
	if err := f.startCall("ListCRs"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	out := make([]*sdkmodel.ChangeRequest, 0, len(b.crs))
	for _, cr := range b.crs {
		out = append(out, fakeCloneCR(cr))
	}
	sort.Slice(out, func(i, j int) bool {
		ni, nj := fakeParsePositiveInt(out[i].Number), fakeParsePositiveInt(out[j].Number)
		if ni != nj {
			return ni < nj
		}
		return out[i].Number < out[j].Number
	})
	return out, nil
}

func (f *fakeMigrationMetadata) GetCR(_ context.Context, _ *model.Platform, owner, repo, number string) (*sdkmodel.ChangeRequest, error) {
	if err := f.startCall("GetCR"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	cr, ok := b.crs[number]
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "change request %s not found", number)
	}
	return fakeCloneCR(cr), nil
}

func (f *fakeMigrationMetadata) CreateCR(_ context.Context, _ *model.Platform, owner, repo string, opts sdkprov.CreateCROptions) (*sdkmodel.ChangeRequest, error) {
	if err := f.startCall("CreateCR"); err != nil {
		return nil, err
	}
	f.recordWrite("CreateCR")
	b := f.bucket(owner, repo)
	b.nextCR++
	num := strconv.FormatInt(b.nextCR, 10)
	now := time.Now()
	cr := &sdkmodel.ChangeRequest{
		ID: b.nextCR, Number: num, Title: opts.Title, Description: opts.Description,
		State: sdkmodel.CRStateOpened, SourceBranch: opts.SourceBranch, TargetBranch: opts.TargetBranch,
		Labels: append([]string(nil), opts.Labels...), CreatedAt: now, UpdatedAt: now,
	}
	b.crs[num] = cr
	return fakeCloneCR(cr), nil
}

func (f *fakeMigrationMetadata) UpdateCR(_ context.Context, _ *model.Platform, owner, repo, number string, opts sdkprov.UpdateCROptions) (*sdkmodel.ChangeRequest, error) {
	if err := f.startCall("UpdateCR"); err != nil {
		return nil, err
	}
	f.recordWrite("UpdateCR")
	b := f.bucket(owner, repo)
	cur, ok := b.crs[number]
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "change request %s not found", number)
	}
	if opts.Title != "" {
		cur.Title = opts.Title
	}
	if opts.DescriptionPatch != nil {
		cur.Description = *opts.DescriptionPatch
	} else if opts.Description != "" {
		cur.Description = opts.Description
	}
	if opts.TargetBranch != "" {
		cur.TargetBranch = opts.TargetBranch
	}
	if opts.AssigneesPatch != nil {
		cur.Assignees = nil
		for _, u := range *opts.AssigneesPatch {
			cur.Assignees = append(cur.Assignees, &sdkmodel.CRUser{Username: u})
		}
	} else if len(opts.Assignees) > 0 {
		cur.Assignees = nil
		for _, u := range opts.Assignees {
			cur.Assignees = append(cur.Assignees, &sdkmodel.CRUser{Username: u})
		}
	}
	cur.UpdatedAt = time.Now()
	return fakeCloneCR(cur), nil
}

func (f *fakeMigrationMetadata) UpdateCRLabels(_ context.Context, _ *model.Platform, owner, repo, number string, labels []string) error {
	if err := f.startCall("UpdateCRLabels"); err != nil {
		return err
	}
	f.recordWrite("UpdateCRLabels")
	b := f.bucket(owner, repo)
	cur, ok := b.crs[number]
	if !ok {
		return errors.Wrapf(sdkprov.ErrNotFound, "change request %s not found", number)
	}
	cur.Labels = append([]string(nil), labels...)
	return nil
}

func (f *fakeMigrationMetadata) CloseCR(_ context.Context, _ *model.Platform, owner, repo, number string) (*sdkmodel.ChangeRequest, error) {
	if err := f.startCall("CloseCR"); err != nil {
		return nil, err
	}
	f.recordWrite("CloseCR")
	b := f.bucket(owner, repo)
	cur, ok := b.crs[number]
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "change request %s not found", number)
	}
	cur.State = sdkmodel.CRStateClosed
	cur.UpdatedAt = time.Now()
	return fakeCloneCR(cur), nil
}

func (f *fakeMigrationMetadata) ReopenCR(_ context.Context, _ *model.Platform, owner, repo, number string) (*sdkmodel.ChangeRequest, error) {
	if err := f.startCall("ReopenCR"); err != nil {
		return nil, err
	}
	f.recordWrite("ReopenCR")
	b := f.bucket(owner, repo)
	cur, ok := b.crs[number]
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "change request %s not found", number)
	}
	cur.State = sdkmodel.CRStateOpened
	cur.UpdatedAt = time.Now()
	return fakeCloneCR(cur), nil
}

func (f *fakeMigrationMetadata) ListCRNotes(_ context.Context, _ *model.Platform, owner, repo, number string) ([]*sdkmodel.IssueComment, error) {
	if err := f.startCall("ListCRNotes"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	nm := b.crNotes[number]
	out := make([]*sdkmodel.IssueComment, 0, len(nm))
	for _, c := range nm {
		out = append(out, fakeCloneIssueComment(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (f *fakeMigrationMetadata) CreateCRNote(_ context.Context, _ *model.Platform, owner, repo, number, body string) (string, error) {
	if err := f.startCall("CreateCRNote"); err != nil {
		return "", err
	}
	f.recordWrite("CreateCRNote")
	b := f.bucket(owner, repo)
	b.nextNote++
	now := time.Now()
	c := &sdkmodel.IssueComment{ID: b.nextNote, Body: body, CreatedAt: now, UpdatedAt: now}
	nm := b.crNotes[number]
	if nm == nil {
		nm = map[string]*sdkmodel.IssueComment{}
		b.crNotes[number] = nm
	}
	nm[strconv.FormatInt(c.ID, 10)] = c
	return strconv.FormatInt(c.ID, 10), nil
}

func (f *fakeMigrationMetadata) UpdateCRNote(_ context.Context, _ *model.Platform, owner, repo, number, noteID, body string) (*sdkmodel.IssueComment, error) {
	if err := f.startCall("UpdateCRNote"); err != nil {
		return nil, err
	}
	f.recordWrite("UpdateCRNote")
	b := f.bucket(owner, repo)
	nm := b.crNotes[number]
	cur, ok := nm[noteID]
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "change request note %s not found", noteID)
	}
	cur.Body = body
	cur.UpdatedAt = time.Now()
	return fakeCloneIssueComment(cur), nil
}

func (f *fakeMigrationMetadata) DeleteCRNote(_ context.Context, _ *model.Platform, owner, repo, number, noteID string) error {
	if err := f.startCall("DeleteCRNote"); err != nil {
		return err
	}
	f.recordWrite("DeleteCRNote")
	b := f.bucket(owner, repo)
	nm := b.crNotes[number]
	if _, ok := nm[noteID]; !ok {
		return errors.Wrapf(sdkprov.ErrNotFound, "change request note %s not found", noteID)
	}
	delete(nm, noteID)
	return nil
}

func (f *fakeMigrationMetadata) ListReleases(_ context.Context, _ *model.Platform, owner, repo string) ([]*sdkmodel.ReleaseInfo, error) {
	if err := f.startCall("ListReleases"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	out := make([]*sdkmodel.ReleaseInfo, 0, len(b.releases))
	for _, r := range b.releases {
		out = append(out, fakeCloneRelease(r))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TagName < out[j].TagName })
	return out, nil
}

func (f *fakeMigrationMetadata) GetReleaseByTag(_ context.Context, _ *model.Platform, owner, repo, tag string) (*sdkmodel.ReleaseInfo, error) {
	if err := f.startCall("GetReleaseByTag"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	r, ok := b.releases[tag]
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "release %s not found", tag)
	}
	return fakeCloneRelease(r), nil
}

func (f *fakeMigrationMetadata) CreateRelease(_ context.Context, _ *model.Platform, owner, repo string, opts sdkprov.CreateReleaseOptions) (*sdkmodel.ReleaseInfo, error) {
	if err := f.startCall("CreateRelease"); err != nil {
		return nil, err
	}
	f.recordWrite("CreateRelease")
	b := f.bucket(owner, repo)
	if _, ok := b.releases[opts.TagName]; ok {
		return nil, errors.Newf("release %s already exists", opts.TagName)
	}
	b.nextRelease++
	now := time.Now()
	r := &sdkmodel.ReleaseInfo{
		ID: b.nextRelease, TagName: opts.TagName, Title: opts.Title, Body: opts.Body,
		Draft: opts.Draft, Prerelease: opts.Prerelease, CreatedAt: now,
	}
	if !opts.Draft {
		r.PublishedAt = now
	}
	b.releases[opts.TagName] = r
	return fakeCloneRelease(r), nil
}

func (f *fakeMigrationMetadata) UpdateRelease(_ context.Context, _ *model.Platform, owner, repo, tag string, opts sdkprov.UpdateReleaseOptions) (*sdkmodel.ReleaseInfo, error) {
	if err := f.startCall("UpdateRelease"); err != nil {
		return nil, err
	}
	f.recordWrite("UpdateRelease")
	b := f.bucket(owner, repo)
	cur, ok := b.releases[tag]
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "release %s not found", tag)
	}
	if opts.Name != nil {
		cur.Title = *opts.Name
	}
	if opts.Body != nil {
		cur.Body = *opts.Body
	}
	if opts.Draft != nil {
		cur.Draft = *opts.Draft
	}
	if opts.Prerelease != nil {
		cur.Prerelease = *opts.Prerelease
	}
	return fakeCloneRelease(cur), nil
}

func (f *fakeMigrationMetadata) DeleteRelease(_ context.Context, _ *model.Platform, owner, repo, tag string) error {
	if err := f.startCall("DeleteRelease"); err != nil {
		return err
	}
	f.recordWrite("DeleteRelease")
	b := f.bucket(owner, repo)
	if _, ok := b.releases[tag]; !ok {
		return errors.Wrapf(sdkprov.ErrNotFound, "release %s not found", tag)
	}
	delete(b.releases, tag)
	return nil
}

func (f *fakeMigrationMetadata) GetRepo(_ context.Context, _ *model.Platform, owner, repo string) (*sdkmodel.PlatformRepo, error) {
	if err := f.startCall("GetRepo"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	if b.repo == nil {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "repo %s/%s not found", owner, repo)
	}
	return fakeCloneRepo(b.repo), nil
}

func (f *fakeMigrationMetadata) UpdateRepo(_ context.Context, _ *model.Platform, owner, repo string, opts sdkprov.UpdateRepoOptions) (*sdkmodel.PlatformRepo, error) {
	if err := f.startCall("UpdateRepo"); err != nil {
		return nil, err
	}
	f.recordWrite("UpdateRepo")
	b := f.bucket(owner, repo)
	if b.repo == nil {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "repo %s/%s not found", owner, repo)
	}
	if opts.Name != "" {
		b.repo.Name = opts.Name
	}
	if opts.Description != "" {
		b.repo.Description = opts.Description
	}
	if opts.DefaultBranch != "" {
		b.repo.DefaultBranch = opts.DefaultBranch
	}
	if opts.Private != nil {
		b.repo.Private = *opts.Private
	}
	return fakeCloneRepo(b.repo), nil
}

func fakeProtectionKey(bp *sdkmodel.BranchProtection) string {
	if bp == nil {
		return ""
	}
	if bp.RuleName != "" {
		return bp.RuleName
	}
	return bp.BranchName
}

func (f *fakeMigrationMetadata) ListBranchProtections(_ context.Context, _ *model.Platform, owner, repo string) ([]*sdkmodel.BranchProtection, error) {
	if err := f.startCall("ListBranchProtections"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	out := make([]*sdkmodel.BranchProtection, 0, len(b.protections))
	for _, bp := range b.protections {
		out = append(out, fakeCloneProtection(bp))
	}
	sort.Slice(out, func(i, j int) bool { return fakeProtectionKey(out[i]) < fakeProtectionKey(out[j]) })
	return out, nil
}

func (f *fakeMigrationMetadata) CreateBranchProtection(_ context.Context, _ *model.Platform, owner, repo string, opts sdkprov.CreateBranchProtectionOptions) (*sdkmodel.BranchProtection, error) {
	if err := f.startCall("CreateBranchProtection"); err != nil {
		return nil, err
	}
	f.recordWrite("CreateBranchProtection")
	b := f.bucket(owner, repo)
	bp := &sdkmodel.BranchProtection{
		BranchName: opts.BranchName, RuleName: opts.RuleName,
		RequiredApprovingReviews: opts.RequiredApprovingReviews,
		RequiredStatusChecks:     opts.RequiredStatusChecks,
		AllowForcePushes:         opts.AllowForcePushes,
		AllowDeletions:           opts.AllowDeletions,
		EnablePush:               opts.EnablePush,
		EnablePushWhitelist:      opts.EnablePushWhitelist,
		PushWhitelistUsernames:   append([]string(nil), opts.PushWhitelistUsernames...),
		PushWhitelistTeams:       append([]string(nil), opts.PushWhitelistTeams...),
		PushWhitelistDeployKeys:  opts.PushWhitelistDeployKeys,
		RequireSignedCommits:     opts.RequireSignedCommits,
		ProtectedFilePatterns:    opts.ProtectedFilePatterns,
		Contexts:                 append([]string(nil), opts.Contexts...),
	}
	if opts.RequireCodeOwnerReviews != nil {
		v := *opts.RequireCodeOwnerReviews
		bp.RequireCodeOwnerReviews = &v
	}
	if opts.EnforceAdmins != nil {
		v := *opts.EnforceAdmins
		bp.EnforceAdmins = &v
	}
	key := fakeProtectionKey(bp)
	if _, ok := b.protections[key]; ok {
		return nil, errors.Newf("branch protection %s already exists", key)
	}
	b.protections[key] = bp
	return fakeCloneProtection(bp), nil
}

func (f *fakeMigrationMetadata) UpdateBranchProtection(_ context.Context, _ *model.Platform, owner, repo, branch string, opts sdkprov.UpdateBranchProtectionOptions) (*sdkmodel.BranchProtection, error) {
	if err := f.startCall("UpdateBranchProtection"); err != nil {
		return nil, err
	}
	f.recordWrite("UpdateBranchProtection")
	b := f.bucket(owner, repo)
	cur, ok := b.protections[branch]
	if !ok {
		for _, bp := range b.protections {
			if bp.BranchName == branch || bp.RuleName == branch {
				cur, ok = bp, true
				break
			}
		}
	}
	if !ok {
		return nil, errors.Wrapf(sdkprov.ErrNotFound, "branch protection %s not found", branch)
	}
	if opts.RequiredApprovingReviews != nil {
		cur.RequiredApprovingReviews = *opts.RequiredApprovingReviews
	}
	if opts.RequiredStatusChecks != nil {
		cur.RequiredStatusChecks = *opts.RequiredStatusChecks
	}
	if opts.AllowForcePushes != nil {
		cur.AllowForcePushes = *opts.AllowForcePushes
	}
	if opts.AllowDeletions != nil {
		cur.AllowDeletions = *opts.AllowDeletions
	}
	if opts.Contexts != nil {
		cur.Contexts = append([]string(nil), (*opts.Contexts)...)
	}
	if opts.RequireCodeOwnerReviews != nil {
		v := *opts.RequireCodeOwnerReviews
		cur.RequireCodeOwnerReviews = &v
	}
	if opts.EnforceAdmins != nil {
		v := *opts.EnforceAdmins
		cur.EnforceAdmins = &v
	}
	if opts.EnablePush != nil {
		cur.EnablePush = *opts.EnablePush
	}
	if opts.EnablePushWhitelist != nil {
		cur.EnablePushWhitelist = *opts.EnablePushWhitelist
	}
	if opts.PushWhitelistUsernames != nil {
		cur.PushWhitelistUsernames = append([]string(nil), opts.PushWhitelistUsernames...)
	}
	if opts.PushWhitelistTeams != nil {
		cur.PushWhitelistTeams = append([]string(nil), opts.PushWhitelistTeams...)
	}
	if opts.PushWhitelistDeployKeys != nil {
		cur.PushWhitelistDeployKeys = *opts.PushWhitelistDeployKeys
	}
	if opts.RequireSignedCommits != nil {
		cur.RequireSignedCommits = *opts.RequireSignedCommits
	}
	if opts.ProtectedFilePatterns != nil {
		cur.ProtectedFilePatterns = *opts.ProtectedFilePatterns
	}
	return fakeCloneProtection(cur), nil
}

func (f *fakeMigrationMetadata) DeleteBranchProtection(_ context.Context, _ *model.Platform, owner, repo, branch string) error {
	if err := f.startCall("DeleteBranchProtection"); err != nil {
		return err
	}
	f.recordWrite("DeleteBranchProtection")
	b := f.bucket(owner, repo)
	if _, ok := b.protections[branch]; ok {
		delete(b.protections, branch)
		return nil
	}
	for k, bp := range b.protections {
		if bp.BranchName == branch || bp.RuleName == branch {
			delete(b.protections, k)
			return nil
		}
	}
	return errors.Wrapf(sdkprov.ErrNotFound, "branch protection %s not found", branch)
}

func (f *fakeMigrationMetadata) ListCollaborators(_ context.Context, _ *model.Platform, owner, repo string) ([]*sdkmodel.Collaborator, error) {
	if err := f.startCall("ListCollaborators"); err != nil {
		return nil, err
	}
	b := f.bucket(owner, repo)
	out := make([]*sdkmodel.Collaborator, 0, len(b.collaborators))
	for _, c := range b.collaborators {
		out = append(out, fakeCloneCollaborator(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out, nil
}

func (f *fakeMigrationMetadata) AddCollaborator(_ context.Context, _ *model.Platform, owner, repo, username string, opts sdkprov.AddCollaboratorOptions) error {
	if err := f.startCall("AddCollaborator"); err != nil {
		return err
	}
	f.recordWrite("AddCollaborator")
	b := f.bucket(owner, repo)
	b.collaborators[username] = &sdkmodel.Collaborator{Username: username, Permission: opts.Permission}
	return nil
}

func (f *fakeMigrationMetadata) RemoveCollaborator(_ context.Context, _ *model.Platform, owner, repo, username string) error {
	if err := f.startCall("RemoveCollaborator"); err != nil {
		return err
	}
	f.recordWrite("RemoveCollaborator")
	b := f.bucket(owner, repo)
	if _, ok := b.collaborators[username]; !ok {
		return errors.Wrapf(sdkprov.ErrNotFound, "collaborator %s not found", username)
	}
	delete(b.collaborators, username)
	return nil
}
