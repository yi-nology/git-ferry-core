package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigrationPolicyDefaultsAndParse(t *testing.T) {
	p, err := ParseMigrationPolicy("")
	require.NoError(t, err)
	require.Equal(t, "api_replay", p.SeedStrategy)
	require.True(t, p.PropagateDeletes)
	require.Equal(t, 300, p.SweepIntervalSec)
	require.Equal(t, "allow", p.ForcePushPolicy)

	raw, err := p.Marshal()
	require.NoError(t, err)
	got, err := ParseMigrationPolicy(raw)
	require.NoError(t, err)
	require.Equal(t, p, got)

	_, err = ParseMigrationPolicy("{not-json")
	require.Error(t, err)
}
