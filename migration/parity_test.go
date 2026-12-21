package migration

import (
	"testing"
)

func TestCompareRefs(t *testing.T) {
	src := RefSnapshot{
		DefaultBranch: "main",
		Branches:      map[string]string{"main": "aaa", "dev": "bbb"},
		Tags:          map[string]string{"v1.0.0": "ccc"},
	}
	checks := CompareRefs(src, src)
	rep := BuildParityReport(checks)
	if !rep.Passed || len(rep.Blocking) != 0 {
		t.Fatalf("identical refs must pass: %+v", rep)
	}

	tgt := RefSnapshot{
		DefaultBranch: "master",
		Branches:      map[string]string{"main": "zzz", "extra": "ddd"},
		Tags:          map[string]string{"v1.0.0": "eee"},
	}
	rep = BuildParityReport(CompareRefs(src, tgt))
	if rep.Passed {
		t.Fatal("divergent refs must fail")
	}
	// 期望堵住:default_branch、branch:main、branch:dev(缺)、branch:extra、tag:v1.0.0
	if len(rep.Blocking) != 5 {
		t.Fatalf("blocking = %d (%v), want 5", len(rep.Blocking), rep.Blocking)
	}
}

func TestBuildParityReport_Unsupported(t *testing.T) {
	rep := BuildParityReport([]Check{
		{Category: "unsupported", Key: "draft/1", Status: CheckWarn, Detail: "draft not mirrored"},
		{Category: "unsupported", Key: "wiki/refs", Status: CheckSkip, Detail: "not compared"},
		{Category: "label", Key: "bug", Status: CheckWarn, Detail: "target only"},
	})
	if !rep.Passed {
		t.Fatal("warn/skip only report must pass")
	}
	if len(rep.Unsupported) != 2 {
		t.Fatalf("unsupported = %v, want 2", rep.Unsupported)
	}
	if len(rep.Warnings) != 2 {
		t.Fatalf("warnings = %v, want 2", rep.Warnings)
	}
	if rep.Blocking != nil {
		t.Fatalf("blocking = %v, want nil", rep.Blocking)
	}
}

func TestMergeParityReports(t *testing.T) {
	a := BuildParityReport([]Check{{Category: "refs", Key: "a", Status: CheckWarn, Detail: "warn-a"}})
	b := BuildParityReport([]Check{{Category: "refs", Key: "b", Status: CheckFail, Detail: "boom"}})
	merged := MergeParityReports(a, b)
	if merged.Passed {
		t.Fatal("merged report must be failed when any child fails")
	}
	if len(merged.Warnings) != 1 || len(merged.Blocking) != 1 {
		t.Fatalf("merged warnings=%v blocking=%v", merged.Warnings, merged.Blocking)
	}
}
