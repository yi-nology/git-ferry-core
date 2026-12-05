package repository

import (
	"context"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
)

// newIdentityDB 构造身份相关的最小 in-memory 库。
func newIdentityDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.RoleBinding{}))
	return db
}

func TestUserRepositoryCRUD(t *testing.T) {
	db := newIdentityDB(t)
	repo := NewUserRepository(db)
	ctx := context.Background()

	u := &model.User{Username: "alice", DisplayName: "Alice", Source: model.UserSourceLocal, Status: model.UserStatusActive}
	require.NoError(t, repo.Create(ctx, u))
	require.NotZero(t, u.ID)

	got, err := repo.GetByUsername(ctx, "alice")
	require.NoError(t, err)
	require.Equal(t, u.ID, got.ID)

	_, err = repo.GetByUsername(ctx, "nobody")
	require.ErrorIs(t, err, ErrNotFound)

	n, err := repo.Count(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

func TestRoleBindingUpsertAndActiveAdmins(t *testing.T) {
	db := newIdentityDB(t)
	users := NewUserRepository(db)
	rb := NewRoleBindingRepository(db)
	ctx := context.Background()

	u := &model.User{Username: "admin", Source: model.UserSourceBootstrap, Status: model.UserStatusActive}
	require.NoError(t, users.Create(ctx, u))
	require.NoError(t, rb.Upsert(ctx, &model.RoleBinding{SubjectType: "user", SubjectID: u.ID, Role: model.RoleAdmin}))

	n, err := rb.CountActiveAdmins(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)

	// 二次 upsert 不新增行。
	require.NoError(t, rb.Upsert(ctx, &model.RoleBinding{SubjectType: "user", SubjectID: u.ID, Role: model.RoleOperator}))
	got, err := rb.GetGlobal(ctx, u.ID)
	require.NoError(t, err)
	require.Equal(t, model.RoleOperator, got.Role)

	n, err = rb.CountActiveAdmins(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 0, n)
}
