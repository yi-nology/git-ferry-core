package repository

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/model"
)

func TestAuthSessionLifecycle(t *testing.T) {
	db := newIdentityDB(t)
	require.NoError(t, db.AutoMigrate(&model.AuthSession{}))
	repo := NewAuthSessionRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	s := &model.AuthSession{TokenHash: "h1", UserID: 1, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}
	require.NoError(t, repo.Create(ctx, s))

	got, err := repo.GetByTokenHash(ctx, "h1")
	require.NoError(t, err)
	require.Equal(t, s.ID, got.ID)

	ok, err := repo.Revoke(ctx, s.ID)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = repo.Revoke(ctx, s.ID)
	require.NoError(t, err)
	require.False(t, ok, "second revoke is idempotent false")
}

func TestAPIKeyRevokeByUser(t *testing.T) {
	db := newIdentityDB(t)
	require.NoError(t, db.AutoMigrate(&model.APIKey{}))
	repo := NewAPIKeyRepository(db)
	ctx := context.Background()

	k := &model.APIKey{Name: "ci", KeyHash: "kh", Prefix: "gf_abc", UserID: 7}
	require.NoError(t, repo.Create(ctx, k))
	n, err := repo.RevokeByUser(ctx, 7)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	got, err := repo.GetByHash(ctx, "kh")
	require.NoError(t, err)
	require.NotNil(t, got.RevokedAt)
}
