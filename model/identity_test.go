package model

import "testing"

func TestRoleRankAndClamp(t *testing.T) {
	if RoleRank(RoleAdmin) != 3 || RoleRank(RoleOperator) != 2 || RoleRank(RoleReadonly) != 1 || RoleRank("nope") != 0 {
		t.Fatalf("unexpected ranks: %d %d %d %d",
			RoleRank(RoleAdmin), RoleRank(RoleOperator), RoleRank(RoleReadonly), RoleRank("nope"))
	}
	if got := ClampRole(RoleAdmin, RoleReadonly); got != RoleReadonly {
		t.Fatalf("admin must clamp to readonly, got %s", got)
	}
	if got := ClampRole("nope", RoleOperator); got != RoleReadonly {
		t.Fatalf("invalid role must fall back readonly, got %s", got)
	}
	if got := ClampRole(RoleOperator, RoleAdmin); got != RoleOperator {
		t.Fatalf("operator under admin must stay operator, got %s", got)
	}
}
