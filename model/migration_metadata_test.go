package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSupportedMigrationMetadataTypes(t *testing.T) {
	want := []string{
		"label",
		"milestone",
		"issue",
		"issue_comment",
		"pull_request",
		"cr_comment",
		"release",
		"wiki_page",
		"protected_branch",
		"member",
		"setting",
	}
	got := SupportedMigrationMetadataTypes()
	require.Equal(t, want, got)
	require.Equal(t, []string{
		MigrationMetadataLabel,
		MigrationMetadataMilestone,
		MigrationMetadataIssue,
		MigrationMetadataIssueComment,
		MigrationMetadataPullRequest,
		MigrationMetadataCRComment,
		MigrationMetadataRelease,
		MigrationMetadataWikiPage,
		MigrationMetadataProtectedBranch,
		MigrationMetadataMember,
		MigrationMetadataSetting,
	}, got)
}

func TestValidateMigrationMetadataTypes(t *testing.T) {
	require.NoError(t, ValidateMigrationMetadataTypes(nil))
	require.NoError(t, ValidateMigrationMetadataTypes([]string{}))
	require.NoError(t, ValidateMigrationMetadataTypes(SupportedMigrationMetadataTypes()))
	require.NoError(t, ValidateMigrationMetadataTypes([]string{
		MigrationMetadataLabel, MigrationMetadataMilestone, MigrationMetadataIssue,
		MigrationMetadataIssueComment, MigrationMetadataPullRequest,
		MigrationMetadataCRComment, MigrationMetadataRelease, MigrationMetadataWikiPage,
		MigrationMetadataProtectedBranch, MigrationMetadataMember, MigrationMetadataSetting,
	}))

	require.Error(t, ValidateMigrationMetadataTypes([]string{"bogus"}))
	require.Error(t, ValidateMigrationMetadataTypes([]string{MigrationMetadataIssue, "bogus"}))

	// 依赖校验:评论类元数据必须带上父对象类型。
	require.Error(t, ValidateMigrationMetadataTypes([]string{MigrationMetadataIssueComment}))
	require.Error(t, ValidateMigrationMetadataTypes([]string{
		MigrationMetadataLabel, MigrationMetadataIssueComment,
	}))
	require.Error(t, ValidateMigrationMetadataTypes([]string{MigrationMetadataCRComment}))
	require.Error(t, ValidateMigrationMetadataTypes([]string{
		MigrationMetadataIssue, MigrationMetadataCRComment,
	}))

	require.NoError(t, ValidateMigrationMetadataTypes([]string{
		MigrationMetadataIssue, MigrationMetadataIssueComment,
	}))
	require.NoError(t, ValidateMigrationMetadataTypes([]string{
		MigrationMetadataPullRequest, MigrationMetadataCRComment,
	}))
	// 重复类型无副作用。
	require.NoError(t, ValidateMigrationMetadataTypes([]string{
		MigrationMetadataIssue, MigrationMetadataIssue, MigrationMetadataIssueComment,
	}))
}

func TestHasMigrationMetadataType(t *testing.T) {
	types := []string{MigrationMetadataLabel, MigrationMetadataIssueComment}
	require.True(t, HasMigrationMetadataType(types, MigrationMetadataLabel))
	require.True(t, HasMigrationMetadataType(types, MigrationMetadataIssueComment))
	require.False(t, HasMigrationMetadataType(types, MigrationMetadataIssue))
	require.False(t, HasMigrationMetadataType(nil, MigrationMetadataLabel))
}
