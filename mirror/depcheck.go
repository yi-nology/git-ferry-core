package mirror

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/oekit/pkg/errors"
	"golang.org/x/mod/modfile"
)

// ===== Dependency Validation(#61) =====
//
// 身份改写是**文本替换**:module path 换掉之后,go.mod 的 module 行、
// .go 文件的 import 路径、go.mod 的 require 三处必须同频——任何一处
// 漏改,发布出去的模块在消费者侧 go 解析直接失败(编译门禁能拦住
// 「当前树不可编译」,但依赖清单与 import 的**一致性**要在语义加载
// 之前就给出带行号的不一致清单,定位成本最低)。
//
// 与 TypeCheckGate 的分工:depcheck 管「声明面一致」(纯语法,毫秒级,
// 产出文件:行号清单);TypeCheckGate 管「语义可编译」(工具链加载)。
// 两个验证型步骤共用同一报告格式(字段都进 TagReport)。

// DepInconsistency 一条依赖不一致(文件 + 行号定位)。
type DepInconsistency struct {
	// File 仓库内相对路径(始终以 / 分隔,跨平台一致)。
	File string `json:"file"`
	// Line 1 起行号;go.mod module 行 / import 语句行。
	Line int `json:"line"`
	// Kind 不一致类别:module_decl(go.mod module 行)/ import(源文件
	// import 仍带旧 module 前缀)/ require(go.mod 依赖旧 module 自身)。
	Kind string `json:"kind"`
	// Found 实际内容(截断防报告爆炸)。
	Found string `json:"found"`
	// Expected 期望内容(新 module 前缀)。
	Expected string `json:"expected"`
}

// depcheck 的一致性类别常量(DepInconsistency.Kind)。
const (
	DepKindModuleDecl = "module_decl"
	DepKindImport     = "import"
	DepKindRequire    = "require"
)

// DependencyCheck 校验改写后树的依赖一致性:
//   - go.mod 的 module 声明必须是目标 module(mapping.Target);
//   - 全部 .go 的 import 不得再引用旧 module 前缀(mapping.Source);
//   - go.mod 的 require 不得依赖旧 module 自身。
//
// 返回不一致清单(空 = 一致);清单非空时调用方必须中止发布
// (与残留中止同纪律:声明面不一致的模块发出去就是坏的)。
func DependencyCheck(dir string, mapping Mapping) ([]DepInconsistency, error) {
	if mapping.Target == "" {
		return nil, errors.New("DependencyCheck: mapping.Target 为空")
	}
	var out []DepInconsistency

	// --- go.mod:module 声明 + require ---
	modData, err := os.ReadFile(filepath.Join(dir, "go.mod")) //nolint:gosec // dir 由物化步骤生成,非用户输入
	if err == nil {
		if mf, perr := modfile.Parse("go.mod", modData, nil); perr == nil {
			if mf.Module != nil && mf.Module.Mod.Path != mapping.Target {
				out = append(out, DepInconsistency{
					File: "go.mod", Line: mf.Module.Syntax.Start.Line,
					Kind: DepKindModuleDecl, Found: mf.Module.Mod.Path, Expected: mapping.Target,
				})
			}
			for _, req := range mf.Require {
				if mapping.Source != "" && req.Mod.Path == mapping.Source {
					out = append(out, DepInconsistency{
						File: "go.mod", Line: req.Syntax.Start.Line,
						Kind: DepKindRequire, Found: req.Mod.Path, Expected: mapping.Target,
					})
				}
			}
		}
		// go.mod 解析失败留给 TypeCheckGate 报(那里有工具链级诊断)。
	}

	// --- .go imports:旧 module 前缀残留 ---
	oldPrefix := mapping.Source
	if oldPrefix == "" {
		// 无源身份(快照发布)⇒ 只验 module 声明。
		sortDepInconsistencies(out)
		return out, nil
	}
	fset := token.NewFileSet()
	walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // 单个不可读条目不拖垮全量检查
		}
		if d.IsDir() {
			name := d.Name()
			if name == "vendor" || name == ".git" || name == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, rerr := filepath.Rel(dir, path)
		if rerr != nil {
			return nil
		}
		f, perr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if perr != nil {
			return nil // 语法错误由 TypeCheckGate 报
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if p == oldPrefix || strings.HasPrefix(p, oldPrefix+"/") {
				out = append(out, DepInconsistency{
					File: filepath.ToSlash(rel), Line: fset.Position(imp.Pos()).Line,
					Kind: DepKindImport, Found: p, Expected: mapping.Target + strings.TrimPrefix(p, oldPrefix),
				})
			}
		}
		return nil
	})
	if walkErr != nil {
		return out, errors.Wrap(walkErr, "遍历源码失败")
	}
	sortDepInconsistencies(out)
	return out, nil
}

// sortDepInconsistencies 确定性排序(文件 → 行 → 类别)。
func sortDepInconsistencies(list []DepInconsistency) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].File != list[j].File {
			return list[i].File < list[j].File
		}
		if list[i].Line != list[j].Line {
			return list[i].Line < list[j].Line
		}
		return list[i].Kind < list[j].Kind
	})
}

// DepInconsistencySummary 人类可读的一行摘要(错误信息/日志用)。
func DepInconsistencySummary(list []DepInconsistency, max int) string {
	parts := make([]string, 0, len(list))
	for i, d := range list {
		if max > 0 && i >= max {
			parts = append(parts, "…(其余 "+itoaDep(len(list)-max)+" 条略)")
			break
		}
		parts = append(parts, d.File+":"+itoaDep(d.Line)+" "+d.Kind+" "+d.Found+" → "+d.Expected)
	}
	return strings.Join(parts, "; ")
}

func itoaDep(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
