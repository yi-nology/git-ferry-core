package mirror

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
)

// ===== License 检查与 SBOM 生成(#61,发布报告附加项) =====
//
// 先报告不阻断(评审定位:附加项);阻断走 Options.RequireLicense
// 显式开启(策略可配置的最小形态;publish 域操作准入已挂统一策略引擎,
// 条件化阻断规则由后续策略 schema 演进承接)。

// LicenseInfo 发布树的 License 事实(报告附加项)。
type LicenseInfo struct {
	// File LICENSE 文件的仓库内相对路径;空 = 未找到。
	File string `json:"file,omitempty"`
	// LicenseType 关键词启发识别的类型(MIT/Apache-2.0/BSD-3-Clause/
	// MPL-2.0/GPL-*/Unlicense/Proprietary);未识别 = "unknown"。
	LicenseType string `json:"license_type,omitempty"`
	// Present 报告直读字段(未找到时 false,其余字段零值)。
	Present bool `json:"present"`
}

// licenseFileNames 候选文件名(根目录,大小写不敏感)。
var licenseFileNames = []string{"LICENSE", "LICENCE", "COPYING", "LICENSE.md", "LICENSE.txt", "COPYING.txt"}

// licenseTypes 许可证关键词 → 规范名(按优先级序;先命中先定)。
var licenseTypes = []struct{ keyword, name string }{
	{"Apache License", "Apache-2.0"},
	{"Version 2.0, January 2004", "Apache-2.0"},
	{"MIT License", "MIT"},
	{"Permission is hereby granted, free of charge", "MIT"},
	{"BSD 3-Clause", "BSD-3-Clause"},
	{"Redistribution and use in source and binary forms", "BSD"},
	{"Mozilla Public License", "MPL-2.0"},
	{"GNU General Public License", "GPL"},
	{"GNU Lesser General Public License", "LGPL"},
	{"The Unlicense", "Unlicense"},
}

// DetectLicense 扫描发布树根目录的 License 文件并识别类型(报告附加项)。
func DetectLicense(dir string) LicenseInfo {
	entries, err := os.ReadDir(dir) //nolint:gosec // dir 由物化步骤生成
	if err != nil {
		return LicenseInfo{}
	}
	candidates := map[string]struct{}{}
	for _, n := range licenseFileNames {
		candidates[strings.ToLower(n)] = struct{}{}
	}
	var found string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if _, ok := candidates[strings.ToLower(e.Name())]; ok {
			found = e.Name()
			break
		}
	}
	if found == "" {
		return LicenseInfo{Present: false}
	}
	data, rerr := os.ReadFile(filepath.Join(dir, found)) //nolint:gosec // 文件名来自上面的白名单匹配
	if rerr != nil {
		return LicenseInfo{File: found, Present: true, LicenseType: "unknown"}
	}
	text := string(data)
	if len(text) > 64*1024 {
		text = text[:64*1024] // 识别只看前 64KiB
	}
	typ := "unknown"
	for _, lt := range licenseTypes {
		if strings.Contains(text, lt.keyword) {
			typ = lt.name
			break
		}
	}
	return LicenseInfo{File: found, Present: true, LicenseType: typ}
}

// SBOMEntry SBOM 组件清单条目(go.mod 直接依赖)。
type SBOMEntry struct {
	Module  string `json:"module"`
	Version string `json:"version"`
	// Indirect 间接依赖标记(go.mod // indirect 注释)。
	Indirect bool `json:"indirect,omitempty"`
}

// SBOM 发布模块的软件物料清单(确定性:组件按 module 排序)。
//
// 形态是 go.mod 依赖清单的**声明面快照**(CycloneDX 的最小化对齐:
// 只收 name/version/scope,不含哈希——哈希面随 module proxy 的
// checksumdb 可查,这里不复制)。根module 自身是第一组件。
type SBOM struct {
	// Format schema 标识(消费方按此判版)。
	Format string `json:"format"`
	// Module 发布模块身份(改写后的目标 module)。
	Module string `json:"module"`
	// Version 发布版本(tag)。
	Version string `json:"version"`
	// Components 直接依赖清单(module 升序)。
	Components []SBOMEntry `json:"components"`
	// GeneratedAt 生成时间(UTC)。
	GeneratedAt time.Time `json:"generated_at"`
}

// SBOMFormat 当前 SBOM schema 标识。
const SBOMFormat = "git-ferry-sbom/1"

// BuildSBOM 从发布树 go.mod 构造 SBOM(报告附加项;无 go.mod 返回 nil)。
func BuildSBOM(dir, module, version string) (*SBOM, error) {
	data, err := os.ReadFile(filepath.Join(dir, "go.mod")) //nolint:gosec // dir 由物化步骤生成
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	mf, perr := modfile.Parse("go.mod", data, nil)
	if perr != nil {
		return nil, nil // 解析失败留给编译门禁报,SBOM 缺席即可
	}
	out := &SBOM{
		Format:      SBOMFormat,
		Module:      module,
		Version:     version,
		Components:  []SBOMEntry{},
		GeneratedAt: time.Now().UTC(),
	}
	if module != "" {
		out.Components = append(out.Components, SBOMEntry{Module: module, Version: version})
	}
	for _, req := range mf.Require {
		out.Components = append(out.Components, SBOMEntry{
			Module: req.Mod.Path, Version: req.Mod.Version, Indirect: req.Indirect,
		})
	}
	sort.Slice(out.Components, func(i, j int) bool { return out.Components[i].Module < out.Components[j].Module })
	return out, nil
}
