package migration

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	sdkmodel "github.com/yi-nology/go-git-platform/model"
)

func TestMigrationMetadataFingerprints(t *testing.T) {
	label := &sdkmodel.Label{Name: "bug", Color: "ff0000", Description: "Bug"}
	require.Len(t, LabelFingerprint(label), 64)
	require.Equal(t, LabelFingerprint(label), LabelFingerprint(&sdkmodel.Label{Name: "bug", Color: "ff0000", Description: "Bug"}))
	changedColor := *label
	changedColor.Color = "00ff00"
	require.NotEqual(t, LabelFingerprint(label), LabelFingerprint(&changedColor), "color change must change fingerprint")

	due := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	ms := &sdkmodel.Milestone{Number: "1", Title: "v1", Description: "d", State: sdkmodel.MilestoneStateOpen, DueOn: &due}
	require.Len(t, MilestoneFingerprint(ms), 64)
	require.Equal(t, MilestoneFingerprint(ms),
		MilestoneFingerprint(&sdkmodel.Milestone{Number: "99", Title: "v1", Description: "d", State: sdkmodel.MilestoneStateOpen, DueOn: &due}),
		"platform-local milestone number must not affect content fingerprint")
	msClosed := *ms
	msClosed.State = sdkmodel.MilestoneStateClosed
	require.NotEqual(t, MilestoneFingerprint(ms), MilestoneFingerprint(&msClosed))

	issueA := &sdkmodel.Issue{
		Number: "1", Title: "t", Body: "b", State: sdkmodel.IssueStateOpen,
		Labels: []string{"b", "a"}, Assignees: []string{"x", "y"},
		Milestone: &sdkmodel.MilestoneRef{Number: "10", Title: "v1"},
	}
	issueB := &sdkmodel.Issue{
		Number: "2", Title: "t", Body: "b", State: sdkmodel.IssueStateOpen,
		Labels: []string{"a", "b"}, Assignees: []string{"y", "x"},
		Milestone: &sdkmodel.MilestoneRef{Number: "1", Title: "v1"},
	}
	require.Len(t, IssueFingerprint(issueA), 64)
	require.Equal(t, IssueFingerprint(issueA), IssueFingerprint(issueB),
		"labels/assignees order and platform milestone number must not affect fingerprint")
	issueB.Title = "changed"
	require.NotEqual(t, IssueFingerprint(issueA), IssueFingerprint(issueB))

	commentA := &sdkmodel.IssueComment{ID: 1, Body: "same"}
	commentB := &sdkmodel.IssueComment{ID: 2, Body: "same"}
	require.Equal(t, IssueCommentFingerprint(commentA), IssueCommentFingerprint(commentB))
	require.NotEqual(t, IssueCommentFingerprint(commentA), IssueCommentFingerprint(&sdkmodel.IssueComment{ID: 1, Body: "changed"}))
	require.Equal(t, CRCommentFingerprint(commentA), CRCommentFingerprint(commentB))
	require.NotEqual(t, CRCommentFingerprint(commentA), CRCommentFingerprint(&sdkmodel.IssueComment{ID: 1, Body: "changed"}))

	crMerged := &sdkmodel.ChangeRequest{
		Number: "1", Title: "pr", Description: "d", State: sdkmodel.CRStateMerged,
		Labels: []string{"b", "a"}, SourceBranch: "feat", TargetBranch: "main",
	}
	crClosed := &sdkmodel.ChangeRequest{
		Number: "2", Title: "pr", Description: "d", State: sdkmodel.CRStateClosed,
		Labels: []string{"a", "b"}, SourceBranch: "feat", TargetBranch: "main",
	}
	require.Len(t, CRFingerprint(crMerged), 64)
	require.Equal(t, CRFingerprint(crMerged), CRFingerprint(crClosed), "merged normalizes to closed")
	crClosed.SourceBranch = "other"
	require.NotEqual(t, CRFingerprint(crMerged), CRFingerprint(crClosed))

	rel := &sdkmodel.ReleaseInfo{TagName: "v1", Title: "r", Body: "b"}
	require.Equal(t, ReleaseFingerprint(rel), ReleaseFingerprint(&sdkmodel.ReleaseInfo{ID: 9, TagName: "v1", Title: "r", Body: "b"}))
	relPre := *rel
	relPre.Prerelease = true
	require.NotEqual(t, ReleaseFingerprint(rel), ReleaseFingerprint(&relPre))

	enforce := true
	bpA := &sdkmodel.BranchProtection{
		BranchName: "main", RequiredApprovingReviews: 1, RequiredStatusChecks: true,
		Contexts: []string{"b", "a"}, PushWhitelistUsernames: []string{"u2", "u1"},
		RequireCodeOwnerReviews: &enforce,
	}
	bpB := &sdkmodel.BranchProtection{
		BranchName: "main", RequiredApprovingReviews: 1, RequiredStatusChecks: true,
		Contexts: []string{"a", "b"}, PushWhitelistUsernames: []string{"u1", "u2"},
		RequireCodeOwnerReviews: &enforce,
	}
	require.Len(t, BranchProtectionFingerprint(bpA), 64)
	require.Equal(t, BranchProtectionFingerprint(bpA), BranchProtectionFingerprint(bpB),
		"contexts and whitelist order must not affect fingerprint")
	no := false
	bpB.RequireCodeOwnerReviews = &no
	require.NotEqual(t, BranchProtectionFingerprint(bpA), BranchProtectionFingerprint(bpB))
	bpB.RequireCodeOwnerReviews = nil
	require.NotEqual(t, BranchProtectionFingerprint(bpA), BranchProtectionFingerprint(bpB),
		"nil (platform omitted) must differ from explicit true/false")
}

func TestMigrationMetadataNormalizeMemberPermission(t *testing.T) {
	cases := map[string]string{
		"reporter":   "read",
		"guest":      "read",
		"read":       "read",
		"READ":       "read",
		" developer": "write",
		"write":      "write",
		"maintainer": "admin",
		"owner":      "admin",
		"admin":      "admin",
		"Admin":      "admin",
		"custom":     "custom",
		"":           "",
	}
	for in, want := range cases {
		require.Equal(t, want, NormalizeMemberPermission(in), "input %q", in)
	}
}

func TestMigrationMetadataNormalizeCRStateForTarget(t *testing.T) {
	require.Equal(t, sdkmodel.CRStateClosed, NormalizeCRStateForTarget(sdkmodel.CRStateMerged))
	require.Equal(t, sdkmodel.CRStateOpened, NormalizeCRStateForTarget(sdkmodel.CRStateOpened))
	require.Equal(t, sdkmodel.CRStateClosed, NormalizeCRStateForTarget(sdkmodel.CRStateClosed))
	require.Equal(t, sdkmodel.CRState(""), NormalizeCRStateForTarget(sdkmodel.CRState("")))
}

func TestMigrationMetadataIIDEqual(t *testing.T) {
	require.True(t, IIDEqual("7", "7"))
	require.True(t, IIDEqual("07", "7"))
	require.False(t, IIDEqual("7", "8"))
	require.True(t, IIDEqual("IAINVA", "IAINVA"))
	require.False(t, IIDEqual("IAINVA", "IAINVB"))
	require.False(t, IIDEqual("", "1"))
}
