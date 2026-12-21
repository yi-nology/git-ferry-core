package migration

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"sort"
	"strconv"
	"strings"
	"time"

	sdkmodel "github.com/yi-nology/go-git-platform/model"
)

// 本文件提供 M2 元数据双写/对齐使用的纯函数:内容指纹(sha256 十六进制)、
// 跨平台权限/状态词表归一化、IID 比较。指纹只覆盖可跨平台比较的语义字段,
// 不包含平台本地编号(ID/number)与时间戳(由平台按调用身份重置)。

// writeFingerprintFields 以长度前缀写字段,避免分隔符歧义导致不同字段拼接碰撞。
func writeFingerprintFields(h hash.Hash, fields ...string) {
	for _, f := range fields {
		_, _ = h.Write([]byte(strconv.Itoa(len(f))))
		_, _ = h.Write([]byte(":"))
		_, _ = h.Write([]byte(f))
		_, _ = h.Write([]byte{0})
	}
}

func fingerprintHex(h hash.Hash) string {
	return hex.EncodeToString(h.Sum(nil))
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func boolString(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func triStateString(v *bool) string {
	if v == nil {
		return "nil"
	}
	return boolString(*v)
}

func timeFingerprint(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// LabelFingerprint 仓库标签内容指纹(name/color/description)。
func LabelFingerprint(l *sdkmodel.Label) string {
	h := sha256.New()
	if l == nil {
		writeFingerprintFields(h, "label")
		return fingerprintHex(h)
	}
	writeFingerprintFields(h, "label", l.Name, l.Color, l.Description)
	return fingerprintHex(h)
}

// MilestoneFingerprint 里程碑内容指纹(title/description/state/due_on)。
// Number 是平台本地寻址标识,不参与指纹。
func MilestoneFingerprint(m *sdkmodel.Milestone) string {
	h := sha256.New()
	if m == nil {
		writeFingerprintFields(h, "milestone")
		return fingerprintHex(h)
	}
	writeFingerprintFields(h, "milestone", m.Title, m.Description, string(m.State), timeFingerprint(m.DueOn))
	return fingerprintHex(h)
}

// IssueFingerprint Issue 内容指纹(title/body/state/labels/assignees/milestone 标题)。
// labels/assignees 排序后参与计算(集合语义,顺序无关);milestone 仅取标题,
// 因为源/目标平台里程碑编号空间不同。
func IssueFingerprint(i *sdkmodel.Issue) string {
	h := sha256.New()
	if i == nil {
		writeFingerprintFields(h, "issue")
		return fingerprintHex(h)
	}
	labels := sortedCopy(i.Labels)
	assignees := sortedCopy(i.Assignees)
	milestoneTitle := ""
	if i.Milestone != nil {
		milestoneTitle = i.Milestone.Title
	}
	writeFingerprintFields(h, "issue", i.Title, i.Body, string(i.State),
		strings.Join(labels, "\x1f"), strings.Join(assignees, "\x1f"), milestoneTitle)
	return fingerprintHex(h)
}

// IssueCommentFingerprint Issue 评论内容指纹(正文)。
func IssueCommentFingerprint(c *sdkmodel.IssueComment) string {
	h := sha256.New()
	if c == nil {
		writeFingerprintFields(h, "issue_comment")
		return fingerprintHex(h)
	}
	writeFingerprintFields(h, "issue_comment", c.Body)
	return fingerprintHex(h)
}

// CRFingerprint Change Request 内容指纹(title/description/归一化状态/labels/分支)。
func CRFingerprint(c *sdkmodel.ChangeRequest) string {
	h := sha256.New()
	if c == nil {
		writeFingerprintFields(h, "cr")
		return fingerprintHex(h)
	}
	labels := sortedCopy(c.Labels)
	writeFingerprintFields(h, "cr", c.Title, c.Description, string(NormalizeCRStateForTarget(c.State)),
		strings.Join(labels, "\x1f"), c.SourceBranch, c.TargetBranch)
	return fingerprintHex(h)
}

// CRCommentFingerprint Change Request 评论内容指纹(正文)。
func CRCommentFingerprint(c *sdkmodel.IssueComment) string {
	h := sha256.New()
	if c == nil {
		writeFingerprintFields(h, "cr_comment")
		return fingerprintHex(h)
	}
	writeFingerprintFields(h, "cr_comment", c.Body)
	return fingerprintHex(h)
}

// ReleaseFingerprint Release 内容指纹(tag/title/body/draft/prerelease)。
func ReleaseFingerprint(r *sdkmodel.ReleaseInfo) string {
	h := sha256.New()
	if r == nil {
		writeFingerprintFields(h, "release")
		return fingerprintHex(h)
	}
	writeFingerprintFields(h, "release", r.TagName, r.Title, r.Body, boolString(r.Draft), boolString(r.Prerelease))
	return fingerprintHex(h)
}

// BranchProtectionFingerprint 分支保护规则内容指纹。
// 列表字段排序后参与计算(集合语义);三态指针区分 nil(平台未返回)与显式 false。
func BranchProtectionFingerprint(b *sdkmodel.BranchProtection) string {
	h := sha256.New()
	if b == nil {
		writeFingerprintFields(h, "branch_protection")
		return fingerprintHex(h)
	}
	contexts := sortedCopy(b.Contexts)
	usernames := sortedCopy(b.PushWhitelistUsernames)
	teams := sortedCopy(b.PushWhitelistTeams)
	writeFingerprintFields(h, "branch_protection",
		b.BranchName, b.RuleName,
		strconv.Itoa(b.RequiredApprovingReviews),
		boolString(b.RequiredStatusChecks),
		boolString(b.AllowForcePushes),
		boolString(b.AllowDeletions),
		boolString(b.EnablePush),
		boolString(b.EnablePushWhitelist),
		strings.Join(usernames, "\x1f"),
		strings.Join(teams, "\x1f"),
		boolString(b.PushWhitelistDeployKeys),
		boolString(b.RequireSignedCommits),
		b.ProtectedFilePatterns,
		strings.Join(contexts, "\x1f"),
		triStateString(b.RequireCodeOwnerReviews),
		triStateString(b.EnforceAdmins),
	)
	return fingerprintHex(h)
}

// NormalizeMemberPermission 把各平台成员权限词表归一到 read/write/admin;
// 未知值返回小写去空白后的原词(不静默丢弃)。
func NormalizeMemberPermission(perm string) string {
	p := strings.ToLower(strings.TrimSpace(perm))
	switch p {
	case "reporter", "guest", "read":
		return "read"
	case "developer", "write":
		return "write"
	case "maintainer", "owner", "admin":
		return "admin"
	default:
		return p
	}
}

// NormalizeCRStateForTarget 把源 CR 状态归一为目标平台可表达的状态:
// merged 在多数目标平台体现为 closed。
func NormalizeCRStateForTarget(state sdkmodel.CRState) sdkmodel.CRState {
	switch state {
	case sdkmodel.CRStateMerged:
		return sdkmodel.CRStateClosed
	case sdkmodel.CRStateOpened:
		return sdkmodel.CRStateOpened
	case sdkmodel.CRStateClosed:
		return sdkmodel.CRStateClosed
	default:
		return state
	}
}

// IIDEqual 比较源/目标对象编号:字符串相等或数值相等(忽略前导零)均视为相等;
// 非数值平台标识(如 Gitee 字母 ID)退化为字符串比较。
func IIDEqual(sourceNumber, targetNumber string) bool {
	s := strings.TrimSpace(sourceNumber)
	t := strings.TrimSpace(targetNumber)
	if s == t {
		return true
	}
	si, sErr := strconv.ParseInt(s, 10, 64)
	ti, tErr := strconv.ParseInt(t, 10, 64)
	if sErr == nil && tErr == nil {
		return si == ti
	}
	return false
}
