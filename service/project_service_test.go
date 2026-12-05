package service

import (
	"context"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	"gorm.io/gorm"
)

func newProjectTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.RoleBinding{}, &model.AuthSession{}, &model.APIKey{},
		&model.Project{}, &model.Group{}, &model.GroupMember{},
	))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	// 迁移在真实库保证 default 项目存在；测试里显式建同一行。
	require.NoError(t, db.Create(&model.Project{
		ID: model.DefaultProjectID, Key: model.DefaultProjectKey, Name: "Default",
		Status: model.ProjectStatusActive,
	}).Error)
	return db
}

func TestProjectServiceGuards(t *testing.T) {
	db := newProjectTestDB(t)
	svc := NewProjectService(db)
	ctx := context.Background()

	p, err := svc.CreateProject(ctx, CreateProjectInput{Key: "team-a", Name: "Team A"}, 0)
	require.NoError(t, err)
	require.Equal(t, model.ProjectStatusActive, p.Status)

	_, err = svc.CreateProject(ctx, CreateProjectInput{Key: "team-a"}, 0)
	require.Error(t, err, "项目 key 必须唯一")

	_, err = svc.CreateProject(ctx, CreateProjectInput{Key: model.DefaultProjectKey}, 0)
	require.Error(t, err, "default 是保留 key")

	_, err = svc.CreateProject(ctx, CreateProjectInput{Key: "Bad Key"}, 0)
	require.Error(t, err, "非法 key 必须拒绝")

	archived := model.ProjectStatusArchived
	_, err = svc.UpdateProject(ctx, model.DefaultProjectID, UpdateProjectInput{Status: &archived})
	require.Error(t, err, "默认项目不可归档")

	bad := "deleted"
	_, err = svc.UpdateProject(ctx, p.ID, UpdateProjectInput{Status: &bad})
	require.Error(t, err, "非法状态必须拒绝")
}

func TestEffectiveAccessAggregatesDirectAndGroupGrants(t *testing.T) {
	db := newProjectTestDB(t)
	ctx := context.Background()
	auth := NewAuthService(db)
	projects := NewProjectService(db)

	alice, err := auth.CreateUser(ctx, CreateUserInput{
		Username: "alice", Password: "alice-password-1", Role: model.RoleReadonly,
	})
	require.NoError(t, err)
	bob, err := auth.CreateUser(ctx, CreateUserInput{
		Username: "bob", Password: "bob-password-1", Role: model.RoleReadonly,
	})
	require.NoError(t, err)

	teamA, err := projects.CreateProject(ctx, CreateProjectInput{Key: "team-a"}, alice.ID)
	require.NoError(t, err)
	teamB, err := projects.CreateProject(ctx, CreateProjectInput{Key: "team-b"}, alice.ID)
	require.NoError(t, err)
	g, err := projects.CreateGroup(ctx, GroupInput{Key: "team-a-devs"}, alice.ID)
	require.NoError(t, err)
	require.NoError(t, projects.AddGroupMember(ctx, g.ID, alice.ID))

	// 用户直授 A=operator；组授 A=admin（取最高）、B=readonly。
	_, err = projects.SetGrant(ctx, "user", alice.ID, teamA.ID, model.RoleOperator, alice.ID)
	require.NoError(t, err)
	_, err = projects.SetGrant(ctx, "group", g.ID, teamA.ID, model.RoleAdmin, alice.ID)
	require.NoError(t, err)
	_, err = projects.SetGrant(ctx, "group", g.ID, teamB.ID, model.RoleReadonly, alice.ID)
	require.NoError(t, err)

	global, projectRoles, err := auth.EffectiveAccess(ctx, alice.ID)
	require.NoError(t, err)
	require.Equal(t, model.RoleReadonly, global)
	require.Equal(t, model.RoleAdmin, projectRoles[teamA.ID], "同项目多来源取最高")
	require.Equal(t, model.RoleReadonly, projectRoles[teamB.ID])

	global, projectRoles, err = auth.EffectiveAccess(ctx, bob.ID)
	require.NoError(t, err)
	require.Equal(t, model.RoleReadonly, global)
	require.Empty(t, projectRoles, "无项目授权时不得凭空获得项目角色")

	// 全局绑定仍然生效，且不受项目绑定影响。
	require.NoError(t, auth.SetUserRole(ctx, alice.ID, model.RoleOperator, 0))
	global, _, err = auth.EffectiveAccess(ctx, alice.ID)
	require.NoError(t, err)
	require.Equal(t, model.RoleOperator, global)
}

func TestProjectGrantValidation(t *testing.T) {
	db := newProjectTestDB(t)
	ctx := context.Background()
	auth := NewAuthService(db)
	projects := NewProjectService(db)

	u, err := auth.CreateUser(ctx, CreateUserInput{
		Username: "carol", Password: "carol-password-1", Role: model.RoleReadonly,
	})
	require.NoError(t, err)

	_, err = projects.SetGrant(ctx, "user", u.ID, 0, model.RoleOperator, 0)
	require.Error(t, err, "项目授权必须带 project_id")

	_, err = projects.SetGrant(ctx, "robot", u.ID, model.DefaultProjectID, model.RoleOperator, 0)
	require.Error(t, err, "主体类型只允许 user/group")

	_, err = projects.SetGrant(ctx, "user", u.ID, model.DefaultProjectID, "owner", 0)
	require.Error(t, err, "未知角色必须拒绝")

	_, err = projects.SetGrant(ctx, "user", 9999, model.DefaultProjectID, model.RoleOperator, 0)
	require.Error(t, err, "不存在的用户必须拒绝")
}

// 创建任务不传 project_id 时归入默认项目；列表按项目过滤不能串项目。
func TestTaskProjectScope(t *testing.T) {
	db := newProjectTestDB(t)
	ctx := context.Background()
	require.NoError(t, db.AutoMigrate(&model.SyncTask{}))
	tasks := NewTaskService(
		repository.NewSyncTaskRepository(db), nil, nil, nil,
	)

	t1, err := tasks.CreateTask(ctx, &model.CreateTaskRequest{
		Name: "default-task", SourceRepoKey: "a", TargetRepoKey: "b",
	})
	require.NoError(t, err)
	require.Equal(t, model.DefaultProjectID, t1.ProjectID)

	t2, err := tasks.CreateTask(ctx, &model.CreateTaskRequest{
		ProjectID: 2, Name: "team-task", SourceRepoKey: "a", TargetRepoKey: "b",
	})
	require.NoError(t, err)
	require.Equal(t, uint(2), t2.ProjectID)

	list, total, err := tasks.ListTasksFiltered(ctx, "", "", "", model.DefaultProjectID, 0, 50)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, list, 1)
	require.Equal(t, "default-task", list[0].Name)

	list, total, err = tasks.ListTasksFiltered(ctx, "", "", "", 2, 0, 50)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, list, 1)
	require.Equal(t, "team-task", list[0].Name)

	_, total, err = tasks.ListTasksFiltered(ctx, "", "", "", 0, 0, 50)
	require.NoError(t, err)
	require.Equal(t, int64(2), total, "project_id=0 表示不过滤")
}

// 仓库列表的项目过滤同样不能串项目。
func TestRepoProjectScope(t *testing.T) {
	t.Setenv("ENCRYPTION_KEY", "0123456789abcdef0123456789abcdef")
	db := newProjectTestDB(t)
	ctx := context.Background()
	require.NoError(t, db.AutoMigrate(&model.Repo{}))
	repos, err := repository.NewRepoRepository(db)
	require.NoError(t, err)

	require.NoError(t, repos.Create(&model.Repo{
		Key: "a/one", Name: "one", Platform: "github", ProjectID: model.DefaultProjectID,
	}))
	require.NoError(t, repos.Create(&model.Repo{
		Key: "a/two", Name: "two", Platform: "github", ProjectID: 2,
	}))

	list, total, err := repos.ListWithFilter(ctx, repository.DefaultPagination(0, 50),
		&repository.RepoFilter{ProjectID: 2})
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, list, 1)
	require.Equal(t, "a/two", list[0].Key)

	_, total, err = repos.ListWithFilter(ctx, repository.DefaultPagination(0, 50),
		&repository.RepoFilter{})
	require.NoError(t, err)
	require.Equal(t, int64(2), total, "未指定项目时保持全量视图")
}

// MoveResource：资源只能从源项目搬出；目标必须存在且未归档。
func TestMoveResource(t *testing.T) {
	db := newProjectTestDB(t)
	ctx := context.Background()
	require.NoError(t, db.AutoMigrate(&model.SyncTask{}, &model.Repo{}))
	svc := NewProjectService(db)

	src, err := svc.CreateProject(ctx, CreateProjectInput{Key: "move-src"}, 0)
	require.NoError(t, err)
	dst, err := svc.CreateProject(ctx, CreateProjectInput{Key: "move-dst"}, 0)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.SyncTask{
		Key: "move-task", Name: "move", ProjectID: src.ID, WebhookToken: "wt-move-1",
	}).Error)
	require.NoError(t, db.Create(&model.Repo{
		Key: "move/repo", Name: "move", Platform: "github", ProjectID: src.ID,
	}).Error)

	require.NoError(t, svc.MoveResource(ctx, "task", "move-task", src.ID, dst.ID))
	var task model.SyncTask
	require.NoError(t, db.Where("`key` = ?", "move-task").First(&task).Error)
	require.Equal(t, dst.ID, task.ProjectID)

	require.NoError(t, svc.MoveResource(ctx, "repo", "move/repo", src.ID, dst.ID))

	// 源项目不匹配：不能靠猜 key 把别人的资源搬走。
	require.ErrorIs(t, svc.MoveResource(ctx, "task", "move-task", src.ID, dst.ID), repository.ErrNotFound)

	// 目标归档：拒绝作为搬迁目标。
	archived := model.ProjectStatusArchived
	_, err = svc.UpdateProject(ctx, dst.ID, UpdateProjectInput{Status: &archived})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.SyncTask{
		Key: "move-task-2", Name: "move2", ProjectID: src.ID, WebhookToken: "wt-move-2",
	}).Error)
	err = svc.MoveResource(ctx, "task", "move-task-2", src.ID, dst.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "archived")
}
