package service

import (
	"context"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/git-ferry-core/model"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
	sdkprov "github.com/yi-nology/go-git-platform/provider"
	sdkrt "github.com/yi-nology/go-git-platform/runtime"
)

// migrationMetadata 搬迁元数据双写的平台适配最小面(M2 Task3-6 共用)。
// 方法签名在 SDK 能力接口基础上统一增加平台参数与仓库坐标,便于测试注入 fake。
type migrationMetadata interface {
	// Labels
	ListLabels(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.Label, error)
	CreateLabel(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateLabelOptions) (*sdkmodel.Label, error)
	UpdateLabel(ctx context.Context, p *model.Platform, owner, repo, name string, opts sdkprov.UpdateLabelOptions) (*sdkmodel.Label, error)
	DeleteLabel(ctx context.Context, p *model.Platform, owner, repo, name string) error

	// Milestones
	ListMilestones(ctx context.Context, p *model.Platform, owner, repo string) ([]sdkmodel.Milestone, error)
	CreateMilestone(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateMilestoneOptions) (*sdkmodel.Milestone, error)
	UpdateMilestone(ctx context.Context, p *model.Platform, owner, repo, number string, opts sdkprov.UpdateMilestoneOptions) (*sdkmodel.Milestone, error)
	DeleteMilestone(ctx context.Context, p *model.Platform, owner, repo, number string) error

	// Issues
	ListIssues(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.Issue, error)
	GetIssue(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.Issue, error)
	CreateIssue(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateIssueOptions) (*sdkmodel.Issue, error)
	UpdateIssue(ctx context.Context, p *model.Platform, owner, repo, number string, opts sdkprov.UpdateIssueOptions) (*sdkmodel.Issue, error)
	CloseIssue(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.Issue, error)
	ReopenIssue(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.Issue, error)
	ListIssueComments(ctx context.Context, p *model.Platform, owner, repo, number string) ([]*sdkmodel.IssueComment, error)
	CreateIssueComment(ctx context.Context, p *model.Platform, owner, repo, number, body string) (*sdkmodel.IssueComment, error)
	UpdateIssueComment(ctx context.Context, p *model.Platform, owner, repo, number string, commentID int64, body string) (*sdkmodel.IssueComment, error)
	DeleteIssueComment(ctx context.Context, p *model.Platform, owner, repo, number string, commentID int64) error

	// Change requests
	ListCRs(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.ChangeRequest, error)
	GetCR(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.ChangeRequest, error)
	CreateCR(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateCROptions) (*sdkmodel.ChangeRequest, error)
	UpdateCR(ctx context.Context, p *model.Platform, owner, repo, number string, opts sdkprov.UpdateCROptions) (*sdkmodel.ChangeRequest, error)
	UpdateCRLabels(ctx context.Context, p *model.Platform, owner, repo, number string, labels []string) error
	CloseCR(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.ChangeRequest, error)
	ReopenCR(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.ChangeRequest, error)
	ListCRNotes(ctx context.Context, p *model.Platform, owner, repo, number string) ([]*sdkmodel.IssueComment, error)
	CreateCRNote(ctx context.Context, p *model.Platform, owner, repo, number, body string) (string, error)
	UpdateCRNote(ctx context.Context, p *model.Platform, owner, repo, number, noteID, body string) (*sdkmodel.IssueComment, error)
	DeleteCRNote(ctx context.Context, p *model.Platform, owner, repo, number, noteID string) error

	// Releases
	ListReleases(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.ReleaseInfo, error)
	GetReleaseByTag(ctx context.Context, p *model.Platform, owner, repo, tag string) (*sdkmodel.ReleaseInfo, error)
	CreateRelease(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateReleaseOptions) (*sdkmodel.ReleaseInfo, error)
	UpdateRelease(ctx context.Context, p *model.Platform, owner, repo, tag string, opts sdkprov.UpdateReleaseOptions) (*sdkmodel.ReleaseInfo, error)
	DeleteRelease(ctx context.Context, p *model.Platform, owner, repo, tag string) error

	// Repository settings
	GetRepo(ctx context.Context, p *model.Platform, owner, repo string) (*sdkmodel.PlatformRepo, error)
	UpdateRepo(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.UpdateRepoOptions) (*sdkmodel.PlatformRepo, error)

	// Branch protections
	ListBranchProtections(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.BranchProtection, error)
	CreateBranchProtection(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateBranchProtectionOptions) (*sdkmodel.BranchProtection, error)
	UpdateBranchProtection(ctx context.Context, p *model.Platform, owner, repo, branch string, opts sdkprov.UpdateBranchProtectionOptions) (*sdkmodel.BranchProtection, error)
	DeleteBranchProtection(ctx context.Context, p *model.Platform, owner, repo, branch string) error

	// Collaborators
	ListCollaborators(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.Collaborator, error)
	AddCollaborator(ctx context.Context, p *model.Platform, owner, repo, username string, opts sdkprov.AddCollaboratorOptions) error
	RemoveCollaborator(ctx context.Context, p *model.Platform, owner, repo, username string) error
}

// sdkMigrationMetadata 生产实现:按平台取 SDK provider,再按能力接口类型断言分发。
type sdkMigrationMetadata struct {
	svc *Service
}

var _ migrationMetadata = (*sdkMigrationMetadata)(nil)

func (m *sdkMigrationMetadata) prov(p *model.Platform) (sdkprov.Provider, error) {
	return m.svc.ProviderForPlatform(p, "")
}

func (m *sdkMigrationMetadata) labelManager(p *model.Platform) (sdkprov.LabelManager, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	lm, ok := prov.(sdkprov.LabelManager)
	if !ok {
		return nil, errors.Newf("platform %s does not support labels", p.Type)
	}
	return lm, nil
}

func (m *sdkMigrationMetadata) milestoneManager(p *model.Platform) (sdkprov.MilestoneManager, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	mm, ok := prov.(sdkprov.MilestoneManager)
	if !ok {
		return nil, errors.Newf("platform %s does not support milestones", p.Type)
	}
	return mm, nil
}

func (m *sdkMigrationMetadata) issueManager(p *model.Platform) (sdkprov.IssueManager, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	im, ok := prov.(sdkprov.IssueManager)
	if !ok {
		return nil, errors.Newf("platform %s does not support issues", p.Type)
	}
	return im, nil
}

func (m *sdkMigrationMetadata) crManager(p *model.Platform) (sdkprov.ChangeRequestManager, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	cm, ok := prov.(sdkprov.ChangeRequestManager)
	if !ok {
		return nil, errors.Newf("platform %s does not support change requests", p.Type)
	}
	return cm, nil
}

func (m *sdkMigrationMetadata) diffManager(p *model.Platform) (sdkprov.DiffManager, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	dm, ok := prov.(sdkprov.DiffManager)
	if !ok {
		return nil, errors.Newf("platform %s does not support change request notes", p.Type)
	}
	return dm, nil
}

func (m *sdkMigrationMetadata) releaseManager(p *model.Platform) (sdkprov.ReleaseManager, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	rm, ok := prov.(sdkprov.ReleaseManager)
	if !ok {
		return nil, errors.Newf("platform %s does not support releases", p.Type)
	}
	return rm, nil
}

func (m *sdkMigrationMetadata) branchProtectionManager(p *model.Platform) (sdkprov.BranchProtectionManager, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	bp, ok := prov.(sdkprov.BranchProtectionManager)
	if !ok {
		return nil, errors.Newf("platform %s does not support branch protection", p.Type)
	}
	return bp, nil
}

func (m *sdkMigrationMetadata) collaboratorManager(p *model.Platform) (sdkprov.CollaboratorManager, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	cm, ok := prov.(sdkprov.CollaboratorManager)
	if !ok {
		return nil, errors.Newf("platform %s does not support collaborators", p.Type)
	}
	return cm, nil
}

func (m *sdkMigrationMetadata) ListLabels(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.Label, error) {
	lm, err := m.labelManager(p)
	if err != nil {
		return nil, err
	}
	return lm.ListLabels(ctx, owner, repo, sdkprov.ListLabelsOptions{})
}

func (m *sdkMigrationMetadata) CreateLabel(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateLabelOptions) (*sdkmodel.Label, error) {
	lm, err := m.labelManager(p)
	if err != nil {
		return nil, err
	}
	return lm.CreateLabel(ctx, owner, repo, opts)
}

func (m *sdkMigrationMetadata) UpdateLabel(ctx context.Context, p *model.Platform, owner, repo, name string, opts sdkprov.UpdateLabelOptions) (*sdkmodel.Label, error) {
	lm, err := m.labelManager(p)
	if err != nil {
		return nil, err
	}
	return lm.UpdateLabel(ctx, owner, repo, name, opts)
}

func (m *sdkMigrationMetadata) DeleteLabel(ctx context.Context, p *model.Platform, owner, repo, name string) error {
	lm, err := m.labelManager(p)
	if err != nil {
		return err
	}
	return lm.DeleteLabel(ctx, owner, repo, name)
}

func (m *sdkMigrationMetadata) ListMilestones(ctx context.Context, p *model.Platform, owner, repo string) ([]sdkmodel.Milestone, error) {
	mm, err := m.milestoneManager(p)
	if err != nil {
		return nil, err
	}
	return mm.ListMilestones(ctx, owner, repo, sdkprov.ListMilestonesOptions{})
}

func (m *sdkMigrationMetadata) CreateMilestone(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateMilestoneOptions) (*sdkmodel.Milestone, error) {
	mm, err := m.milestoneManager(p)
	if err != nil {
		return nil, err
	}
	return mm.CreateMilestone(ctx, owner, repo, opts)
}

func (m *sdkMigrationMetadata) UpdateMilestone(ctx context.Context, p *model.Platform, owner, repo, number string, opts sdkprov.UpdateMilestoneOptions) (*sdkmodel.Milestone, error) {
	mm, err := m.milestoneManager(p)
	if err != nil {
		return nil, err
	}
	return mm.UpdateMilestone(ctx, owner, repo, number, opts)
}

func (m *sdkMigrationMetadata) DeleteMilestone(ctx context.Context, p *model.Platform, owner, repo, number string) error {
	mm, err := m.milestoneManager(p)
	if err != nil {
		return err
	}
	return mm.DeleteMilestone(ctx, owner, repo, number)
}

func (m *sdkMigrationMetadata) ListIssues(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.Issue, error) {
	im, err := m.issueManager(p)
	if err != nil {
		return nil, err
	}
	var all []*sdkmodel.Issue
	for page := 1; page <= sdkrt.DefaultIterMaxPages; page++ {
		batch, _, lerr := im.ListIssues(ctx, sdkprov.ListIssuesOptions{
			Owner: owner, Repo: repo, Page: page, PerPage: sdkprov.MaxPerPage,
		})
		if lerr != nil {
			return nil, lerr
		}
		all = append(all, batch...)
		if len(batch) < sdkprov.MaxPerPage {
			return all, nil
		}
	}
	return nil, errors.Wrapf(sdkrt.ErrPageBudgetExceeded, "list issues %s/%s", owner, repo)
}

func (m *sdkMigrationMetadata) GetIssue(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.Issue, error) {
	im, err := m.issueManager(p)
	if err != nil {
		return nil, err
	}
	return im.GetIssue(ctx, owner, repo, number)
}

func (m *sdkMigrationMetadata) CreateIssue(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateIssueOptions) (*sdkmodel.Issue, error) {
	im, err := m.issueManager(p)
	if err != nil {
		return nil, err
	}
	opts.Owner = owner
	opts.Repo = repo
	return im.CreateIssue(ctx, opts)
}

func (m *sdkMigrationMetadata) UpdateIssue(ctx context.Context, p *model.Platform, owner, repo, number string, opts sdkprov.UpdateIssueOptions) (*sdkmodel.Issue, error) {
	im, err := m.issueManager(p)
	if err != nil {
		return nil, err
	}
	return im.UpdateIssue(ctx, owner, repo, number, opts)
}

func (m *sdkMigrationMetadata) CloseIssue(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.Issue, error) {
	im, err := m.issueManager(p)
	if err != nil {
		return nil, err
	}
	return im.CloseIssue(ctx, owner, repo, number)
}

func (m *sdkMigrationMetadata) ReopenIssue(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.Issue, error) {
	im, err := m.issueManager(p)
	if err != nil {
		return nil, err
	}
	return im.ReopenIssue(ctx, owner, repo, number)
}

func (m *sdkMigrationMetadata) ListIssueComments(ctx context.Context, p *model.Platform, owner, repo, number string) ([]*sdkmodel.IssueComment, error) {
	im, err := m.issueManager(p)
	if err != nil {
		return nil, err
	}
	return im.ListIssueComments(ctx, owner, repo, number)
}

func (m *sdkMigrationMetadata) CreateIssueComment(ctx context.Context, p *model.Platform, owner, repo, number, body string) (*sdkmodel.IssueComment, error) {
	im, err := m.issueManager(p)
	if err != nil {
		return nil, err
	}
	return im.CreateIssueComment(ctx, owner, repo, number, body)
}

func (m *sdkMigrationMetadata) UpdateIssueComment(ctx context.Context, p *model.Platform, owner, repo, number string, commentID int64, body string) (*sdkmodel.IssueComment, error) {
	im, err := m.issueManager(p)
	if err != nil {
		return nil, err
	}
	return im.UpdateIssueComment(ctx, owner, repo, number, commentID, body)
}

func (m *sdkMigrationMetadata) DeleteIssueComment(ctx context.Context, p *model.Platform, owner, repo, number string, commentID int64) error {
	im, err := m.issueManager(p)
	if err != nil {
		return err
	}
	return im.DeleteIssueComment(ctx, owner, repo, number, commentID)
}

func (m *sdkMigrationMetadata) ListCRs(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.ChangeRequest, error) {
	cm, err := m.crManager(p)
	if err != nil {
		return nil, err
	}
	var all []*sdkmodel.ChangeRequest
	for page := 1; page <= sdkrt.DefaultIterMaxPages; page++ {
		batch, _, lerr := cm.ListCRs(ctx, sdkprov.ListCROptions{
			Owner: owner, Repo: repo, Page: page, PerPage: sdkprov.MaxPerPage,
		})
		if lerr != nil {
			return nil, lerr
		}
		all = append(all, batch...)
		if len(batch) < sdkprov.MaxPerPage {
			return all, nil
		}
	}
	return nil, errors.Wrapf(sdkrt.ErrPageBudgetExceeded, "list change requests %s/%s", owner, repo)
}

func (m *sdkMigrationMetadata) GetCR(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.ChangeRequest, error) {
	cm, err := m.crManager(p)
	if err != nil {
		return nil, err
	}
	return cm.GetCR(ctx, owner, repo, number)
}

func (m *sdkMigrationMetadata) CreateCR(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateCROptions) (*sdkmodel.ChangeRequest, error) {
	cm, err := m.crManager(p)
	if err != nil {
		return nil, err
	}
	opts.Owner = owner
	opts.Repo = repo
	return cm.CreateCR(ctx, opts)
}

func (m *sdkMigrationMetadata) UpdateCR(ctx context.Context, p *model.Platform, owner, repo, number string, opts sdkprov.UpdateCROptions) (*sdkmodel.ChangeRequest, error) {
	cm, err := m.crManager(p)
	if err != nil {
		return nil, err
	}
	return cm.UpdateCR(ctx, owner, repo, number, opts)
}

func (m *sdkMigrationMetadata) UpdateCRLabels(ctx context.Context, p *model.Platform, owner, repo, number string, labels []string) error {
	cm, err := m.crManager(p)
	if err != nil {
		return err
	}
	return cm.UpdateCRLabels(ctx, owner, repo, number, labels)
}

func (m *sdkMigrationMetadata) CloseCR(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.ChangeRequest, error) {
	cm, err := m.crManager(p)
	if err != nil {
		return nil, err
	}
	return cm.CloseCR(ctx, owner, repo, number)
}

func (m *sdkMigrationMetadata) ReopenCR(ctx context.Context, p *model.Platform, owner, repo, number string) (*sdkmodel.ChangeRequest, error) {
	cm, err := m.crManager(p)
	if err != nil {
		return nil, err
	}
	return cm.ReopenCR(ctx, owner, repo, number)
}

func (m *sdkMigrationMetadata) ListCRNotes(ctx context.Context, p *model.Platform, owner, repo, number string) ([]*sdkmodel.IssueComment, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	if nm, ok := prov.(sdkprov.NoteManager); ok {
		return nm.ListNotes(ctx, owner, repo, number)
	}
	cm, ok := prov.(sdkprov.ChangeRequestManager)
	if !ok {
		return nil, errors.Newf("platform %s does not support change request notes", p.Type)
	}
	comments, err := cm.ListCRComments(ctx, owner, repo, number)
	if err != nil {
		return nil, err
	}
	out := make([]*sdkmodel.IssueComment, 0, len(comments))
	for _, c := range comments {
		if c == nil {
			continue
		}
		out = append(out, &sdkmodel.IssueComment{
			ID: c.ID, Body: c.Body, Author: c.Author,
			CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
		})
	}
	return out, nil
}

func (m *sdkMigrationMetadata) CreateCRNote(ctx context.Context, p *model.Platform, owner, repo, number, body string) (string, error) {
	dm, err := m.diffManager(p)
	if err != nil {
		return "", err
	}
	return dm.CreateNote(ctx, owner, repo, number, body)
}

func (m *sdkMigrationMetadata) UpdateCRNote(ctx context.Context, p *model.Platform, owner, repo, number, noteID, body string) (*sdkmodel.IssueComment, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	nm, ok := prov.(sdkprov.NoteManager)
	if !ok {
		return nil, errors.Newf("platform %s does not support change request note updates", p.Type)
	}
	return nm.UpdateNote(ctx, owner, repo, number, noteID, body)
}

func (m *sdkMigrationMetadata) DeleteCRNote(ctx context.Context, p *model.Platform, owner, repo, number, noteID string) error {
	dm, err := m.diffManager(p)
	if err != nil {
		return err
	}
	return dm.DeleteNote(ctx, owner, repo, number, noteID)
}

func (m *sdkMigrationMetadata) ListReleases(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.ReleaseInfo, error) {
	rm, err := m.releaseManager(p)
	if err != nil {
		return nil, err
	}
	return rm.ListReleases(ctx, owner, repo)
}

func (m *sdkMigrationMetadata) GetReleaseByTag(ctx context.Context, p *model.Platform, owner, repo, tag string) (*sdkmodel.ReleaseInfo, error) {
	rm, err := m.releaseManager(p)
	if err != nil {
		return nil, err
	}
	return rm.GetReleaseByTag(ctx, owner, repo, tag)
}

func (m *sdkMigrationMetadata) CreateRelease(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateReleaseOptions) (*sdkmodel.ReleaseInfo, error) {
	rm, err := m.releaseManager(p)
	if err != nil {
		return nil, err
	}
	return rm.CreateRelease(ctx, owner, repo, opts)
}

func (m *sdkMigrationMetadata) UpdateRelease(ctx context.Context, p *model.Platform, owner, repo, tag string, opts sdkprov.UpdateReleaseOptions) (*sdkmodel.ReleaseInfo, error) {
	rm, err := m.releaseManager(p)
	if err != nil {
		return nil, err
	}
	return rm.UpdateRelease(ctx, owner, repo, tag, opts)
}

func (m *sdkMigrationMetadata) DeleteRelease(ctx context.Context, p *model.Platform, owner, repo, tag string) error {
	rm, err := m.releaseManager(p)
	if err != nil {
		return err
	}
	return rm.DeleteRelease(ctx, owner, repo, tag)
}

func (m *sdkMigrationMetadata) GetRepo(ctx context.Context, p *model.Platform, owner, repo string) (*sdkmodel.PlatformRepo, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	return prov.GetRepo(ctx, owner, repo)
}

func (m *sdkMigrationMetadata) UpdateRepo(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.UpdateRepoOptions) (*sdkmodel.PlatformRepo, error) {
	prov, err := m.prov(p)
	if err != nil {
		return nil, err
	}
	return prov.UpdateRepo(ctx, owner, repo, opts)
}

func (m *sdkMigrationMetadata) ListBranchProtections(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.BranchProtection, error) {
	bp, err := m.branchProtectionManager(p)
	if err != nil {
		return nil, err
	}
	return bp.ListBranchProtections(ctx, owner, repo)
}

func (m *sdkMigrationMetadata) CreateBranchProtection(ctx context.Context, p *model.Platform, owner, repo string, opts sdkprov.CreateBranchProtectionOptions) (*sdkmodel.BranchProtection, error) {
	bp, err := m.branchProtectionManager(p)
	if err != nil {
		return nil, err
	}
	return bp.CreateBranchProtection(ctx, owner, repo, opts)
}

func (m *sdkMigrationMetadata) UpdateBranchProtection(ctx context.Context, p *model.Platform, owner, repo, branch string, opts sdkprov.UpdateBranchProtectionOptions) (*sdkmodel.BranchProtection, error) {
	bp, err := m.branchProtectionManager(p)
	if err != nil {
		return nil, err
	}
	return bp.UpdateBranchProtection(ctx, owner, repo, branch, opts)
}

func (m *sdkMigrationMetadata) DeleteBranchProtection(ctx context.Context, p *model.Platform, owner, repo, branch string) error {
	bp, err := m.branchProtectionManager(p)
	if err != nil {
		return err
	}
	return bp.DeleteBranchProtection(ctx, owner, repo, branch)
}

func (m *sdkMigrationMetadata) ListCollaborators(ctx context.Context, p *model.Platform, owner, repo string) ([]*sdkmodel.Collaborator, error) {
	cm, err := m.collaboratorManager(p)
	if err != nil {
		return nil, err
	}
	return cm.ListCollaborators(ctx, owner, repo)
}

func (m *sdkMigrationMetadata) AddCollaborator(ctx context.Context, p *model.Platform, owner, repo, username string, opts sdkprov.AddCollaboratorOptions) error {
	cm, err := m.collaboratorManager(p)
	if err != nil {
		return err
	}
	return cm.AddCollaborator(ctx, owner, repo, username, opts)
}

func (m *sdkMigrationMetadata) RemoveCollaborator(ctx context.Context, p *model.Platform, owner, repo, username string) error {
	cm, err := m.collaboratorManager(p)
	if err != nil {
		return err
	}
	return cm.RemoveCollaborator(ctx, owner, repo, username)
}
