package migration

import (
	"fmt"
	"sort"
	"time"
)

// Check 状态常量。
const (
	CheckPass = "pass"
	CheckFail = "fail"
	CheckWarn = "warn"
	CheckSkip = "skip"
)

// Check 一条一致性校验结果。
type Check struct {
	Category string `json:"category"`
	Key      string `json:"key"`
	Status   string `json:"status"`
	Detail   string `json:"detail,omitempty"`
}

// ParityReport 一致性报告(单仓库对或活动合并结果)。
type ParityReport struct {
	GeneratedAt time.Time `json:"generated_at"`
	Stale       bool      `json:"stale"`
	Passed      bool      `json:"passed"`
	Checks      []Check   `json:"checks"`
	Blocking    []string  `json:"blocking,omitempty"`
	Warnings    []string  `json:"warnings,omitempty"`
	Unsupported []string  `json:"unsupported,omitempty"`
}

// BuildParityReport 按 checks 生成报告:任一 CheckFail => Passed=false。
// Category=unsupported 的 warn/skip 检查同步记入 Unsupported(能力降级提示,
// 不阻塞门禁);warn 同时照常进入 Warnings。
func BuildParityReport(checks []Check) *ParityReport {
	rep := &ParityReport{GeneratedAt: time.Now().UTC(), Checks: checks, Passed: true}
	for _, c := range checks {
		line := fmt.Sprintf("%s/%s: %s", c.Category, c.Key, c.Detail)
		switch c.Status {
		case CheckFail:
			rep.Passed = false
			rep.Blocking = append(rep.Blocking, line)
		case CheckWarn:
			rep.Warnings = append(rep.Warnings, line)
		case CheckSkip:
			// skip 不阻塞也不告警,仅 unsupported 类别在下方记入 Unsupported。
		}
		if c.Category == "unsupported" && (c.Status == CheckWarn || c.Status == CheckSkip) {
			rep.Unsupported = append(rep.Unsupported, line)
		}
	}
	return rep
}

// MergeParityReports 合并多个仓库对的报告(活动级报告)。
func MergeParityReports(reports ...*ParityReport) *ParityReport {
	out := &ParityReport{GeneratedAt: time.Now().UTC(), Passed: true}
	for _, r := range reports {
		if r == nil {
			continue
		}
		out.Checks = append(out.Checks, r.Checks...)
		out.Blocking = append(out.Blocking, r.Blocking...)
		out.Warnings = append(out.Warnings, r.Warnings...)
		out.Unsupported = append(out.Unsupported, r.Unsupported...)
		if !r.Passed {
			out.Passed = false
		}
	}
	return out
}

// RefSnapshot 源/目标仓库的引用快照。
type RefSnapshot struct {
	DefaultBranch string            `json:"default_branch"`
	Branches      map[string]string `json:"branches"`
	Tags          map[string]string `json:"tags"`
}

// CompareRefs 比较源/目标 refs:缺失、SHA 不一致、目标多出 branch/tag、默认分支不一致都算 fail。
func CompareRefs(src, tgt RefSnapshot) []Check {
	var checks []Check
	if src.DefaultBranch != tgt.DefaultBranch {
		checks = append(checks, Check{Category: "refs", Key: "default_branch", Status: CheckFail,
			Detail: fmt.Sprintf("source=%q target=%q", src.DefaultBranch, tgt.DefaultBranch)})
	} else {
		checks = append(checks, Check{Category: "refs", Key: "default_branch", Status: CheckPass})
	}
	for _, name := range sortedStringKeys(src.Branches) {
		want := src.Branches[name]
		got, ok := tgt.Branches[name]
		switch {
		case !ok:
			checks = append(checks, Check{Category: "refs", Key: "branch:" + name, Status: CheckFail, Detail: "missing on target"})
		case got != want:
			checks = append(checks, Check{Category: "refs", Key: "branch:" + name, Status: CheckFail,
				Detail: fmt.Sprintf("source=%s target=%s", want, got)})
		default:
			checks = append(checks, Check{Category: "refs", Key: "branch:" + name, Status: CheckPass})
		}
	}
	for _, name := range sortedStringKeys(tgt.Branches) {
		if _, ok := src.Branches[name]; !ok {
			checks = append(checks, Check{Category: "refs", Key: "branch:" + name, Status: CheckFail, Detail: "exists only on target"})
		}
	}
	for _, name := range sortedStringKeys(src.Tags) {
		want := src.Tags[name]
		got, ok := tgt.Tags[name]
		switch {
		case !ok:
			checks = append(checks, Check{Category: "refs", Key: "tag:" + name, Status: CheckFail, Detail: "missing on target"})
		case got != want:
			checks = append(checks, Check{Category: "refs", Key: "tag:" + name, Status: CheckFail,
				Detail: fmt.Sprintf("source=%s target=%s", want, got)})
		default:
			checks = append(checks, Check{Category: "refs", Key: "tag:" + name, Status: CheckPass})
		}
	}
	for _, name := range sortedStringKeys(tgt.Tags) {
		if _, ok := src.Tags[name]; !ok {
			checks = append(checks, Check{Category: "refs", Key: "tag:" + name, Status: CheckFail, Detail: "exists only on target"})
		}
	}
	return checks
}

func sortedStringKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
