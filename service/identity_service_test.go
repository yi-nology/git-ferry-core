package service

import (
	"context"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
)

func newAuthTestService(t *testing.T) (*AuthService, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.RoleBinding{}, &model.AuthSession{}, &model.APIKey{},
		&model.LoginThrottle{},
	))
	return NewAuthService(db), db
}

func TestBootstrapAdminThenAuthenticate(t *testing.T) {
	svc, _ := newAuthTestService(t)
	ctx := context.Background()

	u, err := svc.BootstrapAdmin(ctx, "admin", "a-strong-password")
	require.NoError(t, err)
	require.Equal(t, model.UserSourceBootstrap, u.Source)
	require.True(t, u.MustChangePassword)

	got, err := svc.Authenticate(ctx, "ADMIN", "a-strong-password")
	require.NoError(t, err)
	require.Equal(t, u.ID, got.ID)

	_, err = svc.Authenticate(ctx, "admin", "wrong")
	require.ErrorIs(t, err, ErrInvalidCredentials)

	_, err = svc.BootstrapAdmin(ctx, "admin2", "a-strong-password")
	require.ErrorIs(t, err, ErrBootstrapDone)
}

func TestCreateUserAndRoleGuards(t *testing.T) {
	svc, _ := newAuthTestService(t)
	ctx := context.Background()
	admin, err := svc.BootstrapAdmin(ctx, "admin", "a-strong-password")
	require.NoError(t, err)

	op, err := svc.CreateUser(ctx, CreateUserInput{
		Username: "alice", DisplayName: "Alice", Password: "alice-password-1", Role: model.RoleOperator,
	})
	require.NoError(t, err)
	role, err := svc.EffectiveRole(ctx, op.ID)
	require.NoError(t, err)
	require.Equal(t, model.RoleOperator, role)

	_, err = svc.CreateUser(ctx, CreateUserInput{Username: "alice", Password: "alice-password-1", Role: model.RoleReadonly})
	require.ErrorIs(t, err, ErrUserExists)

	// 最后一个 admin 不能降权/停用。
	require.ErrorIs(t, svc.SetUserRole(ctx, admin.ID, model.RoleReadonly, admin.ID), ErrLastAdmin)
	require.ErrorIs(t, svc.SetUserStatus(ctx, admin.ID, model.UserStatusDisabled, admin.ID), ErrLastAdmin)

	// 有第二个 admin 后可以降第一个。
	require.NoError(t, svc.SetUserRole(ctx, op.ID, model.RoleAdmin, admin.ID))
	require.NoError(t, svc.SetUserRole(ctx, admin.ID, model.RoleReadonly, op.ID))
}

func TestEnsureExternalUserIdempotent(t *testing.T) {
	svc, _ := newAuthTestService(t)
	ctx := context.Background()

	a, err := svc.EnsureExternalUser(ctx, model.UserSourceOIDC, "https://idp", "sub-1", "Alice", "alice@example.com", model.RoleOperator)
	require.NoError(t, err)
	b, err := svc.EnsureExternalUser(ctx, model.UserSourceOIDC, "https://idp", "sub-1", "Alice", "alice@example.com", model.RoleAdmin)
	require.NoError(t, err)
	require.Equal(t, a.ID, b.ID)
	role, err := svc.EffectiveRole(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, model.RoleOperator, role, "existing binding must not be overwritten by later claim")
}

func TestEnsureExternalUserEmptyIssuer(t *testing.T) {
	svc, _ := newAuthTestService(t)
	ctx := context.Background()
	u, err := svc.EnsureExternalUser(ctx, model.UserSourceOIDC, "", "sub-empty-issuer", "eve", "", model.RoleReadonly)
	require.NoError(t, err)
	u2, err := svc.EnsureExternalUser(ctx, model.UserSourceOIDC, "", "sub-empty-issuer", "eve", "", model.RoleReadonly)
	require.NoError(t, err)
	require.Equal(t, u.ID, u2.ID)
}
