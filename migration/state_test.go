package migration

import (
	"testing"

	"github.com/yi-nology/git-ferry-core/model"
)

func TestCanTransition(t *testing.T) {
	cases := []struct {
		from, to string
		want     bool
	}{
		{model.MigrationPhasePrepare, model.MigrationPhaseDualWrite, true},
		{model.MigrationPhasePrepare, model.MigrationPhaseCompleted, false},
		{model.MigrationPhaseDualWrite, model.MigrationPhaseVerifying, true},
		{model.MigrationPhaseVerifying, model.MigrationPhaseDualWrite, true},
		{model.MigrationPhaseVerifying, model.MigrationPhaseCutover, true},
		{model.MigrationPhaseCutover, model.MigrationPhaseCompleted, true},
		{model.MigrationPhaseCutover, model.MigrationPhaseDualWrite, true},
		{model.MigrationPhaseCutover, model.MigrationPhaseVerifying, true},
		{model.MigrationPhaseDualWrite, model.MigrationPhaseFailed, true},
		{model.MigrationPhasePrepare, model.MigrationPhaseFailed, true},
		{model.MigrationPhaseVerifying, model.MigrationPhaseFailed, true},
		{model.MigrationPhaseCutover, model.MigrationPhaseFailed, true},
		{model.MigrationPhaseFailed, model.MigrationPhaseRolledBack, true},
		{model.MigrationPhaseRolledBack, model.MigrationPhasePrepare, false},
		{model.MigrationPhaseCompleted, model.MigrationPhaseDualWrite, false},
		{model.MigrationPhaseCompleted, model.MigrationPhaseRolledBack, false},
		{model.MigrationPhaseDualWrite, model.MigrationPhaseDualWrite, false},
	}
	for _, tc := range cases {
		if got := CanTransition(tc.from, tc.to); got != tc.want {
			t.Errorf("CanTransition(%s, %s) = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
}
