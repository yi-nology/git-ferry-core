package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/model"
)

func TestAPIKeyLifecycle(t *testing.T) {
	svc, db := newAuthTestService(t)
	ctx := context.Background()
	u, err := svc.CreateUser(ctx, CreateUserInput{Username: "dave", Password: "dave-password-1", Role: model.RoleOperator})
	require.NoError(t, err)

	plain, key, err := svc.CreateAPIKey(ctx, u.ID, "ci", "", nil, u.ID)
	require.NoError(t, err)
	require.NotEmpty(t, plain)
	require.Contains(t, plain, "gf_")
	require.NotEqual(t, plain, key.KeyHash)

	got, role, gotKey, err := svc.VerifyAPIKey(ctx, plain)
	require.NoError(t, err)
	require.Equal(t, u.ID, got.ID)
	require.Equal(t, model.RoleOperator, role)
	require.Equal(t, key.ID, gotKey.ID)

	// role 不能高于 owner。
	_, _, err = svc.CreateAPIKey(ctx, u.ID, "too-high", model.RoleAdmin, nil, u.ID)
	require.Error(t, err)

	// owner 降权 → 旧 key 下一次校验即降权。
	require.NoError(t, svc.SetUserRole(ctx, u.ID, model.RoleReadonly, u.ID))
	_, role, _, err = svc.VerifyAPIKey(ctx, plain)
	require.NoError(t, err)
	require.Equal(t, model.RoleReadonly, role)
	require.NoError(t, svc.SetUserRole(ctx, u.ID, model.RoleOperator, u.ID))

	// 过期 key（创建后改库模拟时间流逝）。
	expiredPlain, expiredKey, err := svc.CreateAPIKey(ctx, u.ID, "expired", "", nil, u.ID)
	require.NoError(t, err)
	past := time.Now().Add(-time.Minute)
	require.NoError(t, db.Model(&model.APIKey{}).Where("id = ?", expiredKey.ID).Update("expires_at", past).Error)
	_, _, _, err = svc.VerifyAPIKey(ctx, expiredPlain)
	require.ErrorIs(t, err, ErrInvalidAPIKey)

	require.NoError(t, svc.RevokeAPIKey(ctx, key.ID, u.ID, false))
	_, _, _, err = svc.VerifyAPIKey(ctx, plain)
	require.ErrorIs(t, err, ErrInvalidAPIKey)
}
