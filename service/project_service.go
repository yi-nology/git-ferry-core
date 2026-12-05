package service

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	"gorm.io/gorm"
)

var projectKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)

// ProjectService 项目/用户组/项目授权管理（E2）。
type ProjectService struct {
	db       *gorm.DB
	projects *repository.ProjectRepository
	groups   *repository.GroupRepository
	bindings *repository.RoleBindingRepository
	users    *repository.UserRepository
}

func NewProjectService(db *gorm.DB) *ProjectService {
	return &ProjectService{
		db:       db,
		projects: repository.NewProjectRepository(db),
		groups:   repository.NewGroupRepository(db),
		bindings: repository.NewRoleBindingRepository(db),
		users:    repository.NewUserRepository(db),
	}
}

type CreateProjectInput struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type UpdateProjectInput struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Status      *string `json:"status"`
}

func (s *ProjectService) ListProjects(ctx context.Context) ([]*model.Project, error) {
	return s.projects.List(ctx)
}

// GetProject 按 ID 取项目；不存在返回 repository.ErrNotFound。
func (s *ProjectService) GetProject(ctx context.Context, id uint) (*model.Project, error) {
	return s.projects.GetByID(ctx, id)
}

func (s *ProjectService) CreateProject(ctx context.Context, in CreateProjectInput, actor uint) (*model.Project, error) {
	key := strings.ToLower(strings.TrimSpace(in.Key))
	if !projectKeyPattern.MatchString(key) {
		return nil, errors.New("project key must be [a-z0-9][a-z0-9-]{1,62}")
	}
	if key == model.DefaultProjectKey {
		return nil, errors.New("project key is reserved")
	}
	if _, err := s.projects.GetByKey(ctx, key); err == nil {
		return nil, errors.New("project key already exists")
	} else if !errors.Is(err, repository.ErrNotFound) {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = key
	}
	p := &model.Project{
		Key: key, Name: name, Description: strings.TrimSpace(in.Description),
		Status: model.ProjectStatusActive, CreatedBy: actor,
	}
	if err := s.projects.Create(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *ProjectService) UpdateProject(ctx context.Context, id uint, in UpdateProjectInput) (*model.Project, error) {
	p, err := s.projects.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Name != nil {
		if name := strings.TrimSpace(*in.Name); name != "" {
			p.Name = name
		}
	}
	if in.Description != nil {
		p.Description = strings.TrimSpace(*in.Description)
	}
	if in.Status != nil {
		status := strings.TrimSpace(*in.Status)
		if status != model.ProjectStatusActive && status != model.ProjectStatusArchived {
			return nil, errors.New("invalid project status")
		}
		if id == model.DefaultProjectID && status == model.ProjectStatusArchived {
			return nil, errors.New("default project cannot be archived")
		}
		p.Status = status
	}
	if err := s.projects.Update(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// ===== 用户组 =====

type GroupInput struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (s *ProjectService) ListGroups(ctx context.Context) ([]*model.Group, error) {
	return s.groups.List(ctx)
}

func (s *ProjectService) CreateGroup(ctx context.Context, in GroupInput, actor uint) (*model.Group, error) {
	key := strings.ToLower(strings.TrimSpace(in.Key))
	if !projectKeyPattern.MatchString(key) {
		return nil, errors.New("group key must be [a-z0-9][a-z0-9-]{1,62}")
	}
	if _, err := s.groups.GetByKey(ctx, key); err == nil {
		return nil, errors.New("group key already exists")
	} else if !errors.Is(err, repository.ErrNotFound) {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = key
	}
	g := &model.Group{
		Key: key, Name: name, Description: strings.TrimSpace(in.Description), CreatedBy: actor,
	}
	if err := s.groups.Create(ctx, g); err != nil {
		return nil, err
	}
	return g, nil
}

func (s *ProjectService) UpdateGroup(ctx context.Context, id uint, in GroupInput) (*model.Group, error) {
	g, err := s.groups.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Name) != "" {
		g.Name = strings.TrimSpace(in.Name)
	}
	g.Description = strings.TrimSpace(in.Description)
	if err := s.groups.Update(ctx, g); err != nil {
		return nil, err
	}
	return g, nil
}

func (s *ProjectService) DeleteGroup(ctx context.Context, id uint) error {
	return s.groups.Delete(ctx, id)
}

func (s *ProjectService) ListGroupMembers(ctx context.Context, groupID uint) ([]*model.User, error) {
	ids, err := s.groups.ListMembers(ctx, groupID)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	var users []*model.User
	err = s.db.WithContext(ctx).Where("id IN ?", ids).Order("id ASC").Find(&users).Error
	return users, err
}

func (s *ProjectService) AddGroupMember(ctx context.Context, groupID, userID uint) error {
	if _, err := s.groups.GetByID(ctx, groupID); err != nil {
		return err
	}
	if _, err := s.users.GetByID(ctx, userID); err != nil {
		return err
	}
	return s.groups.AddMember(ctx, groupID, userID)
}

func (s *ProjectService) RemoveGroupMember(ctx context.Context, groupID, userID uint) error {
	return s.groups.RemoveMember(ctx, groupID, userID)
}

// ===== 项目授权 =====

func (s *ProjectService) ListGrants(ctx context.Context, projectID uint) ([]*model.RoleBinding, error) {
	if projectID == 0 {
		return nil, errors.New("project_id is required")
	}
	return s.bindings.ListByProject(ctx, projectID)
}

// SetGrant 授予用户/用户组在某项目的角色（projectID 必须 >0）。
func (s *ProjectService) SetGrant(ctx context.Context, subjectType string, subjectID, projectID uint, role string, actor uint) (*model.RoleBinding, error) {
	if subjectType != "user" && subjectType != "group" {
		return nil, errors.New("subject_type must be user or group")
	}
	if projectID == 0 {
		return nil, errors.New("project grants require project_id > 0")
	}
	if model.RoleRank(role) == 0 {
		return nil, errors.New("invalid role")
	}
	if _, err := s.projects.GetByID(ctx, projectID); err != nil {
		return nil, err
	}
	if subjectType == "user" {
		if _, err := s.users.GetByID(ctx, subjectID); err != nil {
			return nil, err
		}
	} else if _, err := s.groups.GetByID(ctx, subjectID); err != nil {
		return nil, err
	}
	b := &model.RoleBinding{
		SubjectType: subjectType, SubjectID: subjectID,
		ProjectID: projectID, Role: role, CreatedBy: actor,
	}
	if err := s.bindings.Upsert(ctx, b); err != nil {
		return nil, err
	}
	return b, nil
}

func (s *ProjectService) DeleteGrant(ctx context.Context, id uint) error {
	ok, err := s.bindings.Delete(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return repository.ErrNotFound
	}
	return nil
}
