package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/model"
)

func TestSessionLifecycle(t *testing.T) {
	svc, _ := newAuthTestService(t)
	ctx := context.Background()
	u, err := svc.BootstrapAdmin(ctx, "admin", "a-strong-password")
	require.NoError(t, err)

	token, sess, err := svc.CreateSession(ctx, u.ID, "127.0.0.1", "test", 8*time.Hour, 168*time.Hour)
	require.NoError(t, err)
	require.NotEmpty(t, token)
	require.NotEmpty(t, sess.TokenHash)

	got, role, gotSess, err := svc.ValidateSession(ctx, token, 8*time.Hour, 168*time.Hour)
	require.NoError(t, err)
	require.Equal(t, u.ID, got.ID)
	require.Equal(t, model.RoleAdmin, role)
	require.Equal(t, sess.ID, gotSess.ID)

	_, _, _, err = svc.ValidateSession(ctx, "bogus", 8*time.Hour, 168*time.Hour)
	require.ErrorIs(t, err, ErrInvalidSession)

	require.NoError(t, svc.RevokeSession(ctx, sess.ID, u.ID, false))
	_, _, _, err = svc.ValidateSession(ctx, token, 8*time.Hour, 168*time.Hour)
	require.ErrorIs(t, err, ErrInvalidSession)
}

func TestSessionExpiryAndDisable(t *testing.T) {
	svc, db := newAuthTestService(t)
	ctx := context.Background()
	u, err := svc.CreateUser(ctx, CreateUserInput{Username: "bob", Password: "bob-password-1", Role: model.RoleOperator})
	require.NoError(t, err)

	token, _, err := svc.CreateSession(ctx, u.ID, "ip", "ua", time.Hour, time.Hour)
	require.NoError(t, err)

	require.NoError(t, db.Model(&model.User{}).Where("id = ?", u.ID).Update("status", model.UserStatusDisabled).Error)
	_, _, _, err = svc.ValidateSession(ctx, token, time.Hour, time.Hour)
	require.ErrorIs(t, err, ErrInvalidSession)
}

func TestChangeAndResetPassword(t *testing.T) {
	svc, _ := newAuthTestService(t)
	ctx := context.Background()
	u, err := svc.CreateUser(ctx, CreateUserInput{Username: "carol", Password: "carol-password-1"})
	require.NoError(t, err)

	require.NoError(t, svc.ChangePassword(ctx, u.ID, "carol-password-1", "carol-password-2"))
	_, err = svc.Authenticate(ctx, "carol", "carol-password-1")
	require.ErrorIs(t, err, ErrInvalidCredentials)
	_, err = svc.Authenticate(ctx, "carol", "carol-password-2")
	require.NoError(t, err)

	plain, err := svc.ResetPassword(ctx, u.ID, "", true)
	require.NoError(t, err)
	require.NotEmpty(t, plain)
	_, err = svc.Authenticate(ctx, "carol", plain)
	require.NoError(t, err)
}
