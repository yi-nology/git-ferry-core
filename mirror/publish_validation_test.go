package mirror

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeTree 造一个最小 Go 树。
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o640))
	}
	return dir
}

const consistentGoMod = `module example.com/new/mod

go 1.27

require github.com/some/dep v1.2.3
`

const consistentMain = `package mod

import (
	"github.com/some/dep/pkg"
)

func F() { _ = pkg.X }
`

// TestDependencyCheck_Consistent 改写一致的树零不一致。
func TestDependencyCheck_Consistent(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"go.mod":      consistentGoMod,
		"mod.go":      consistentMain,
		"sub/b.go":    "package sub\nimport \"example.com/new/mod\"\nvar _ = 1\n",
		"vendor/v.go": "package vendored\nimport \"example.com/old/mod\"\n", // vendor 跳过
	})
	deps, err := DependencyCheck(dir, Mapping{Source: "example.com/old/mod", Target: "example.com/new/mod"})
	require.NoError(t, err)
	assert.Empty(t, deps)
}

// TestDependencyCheck_ModuleDeclMismatch go.mod module 行与新身份不同频。
func TestDependencyCheck_ModuleDeclMismatch(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"go.mod": "module example.com/stale/mod\n\ngo 1.27\n",
		"m.go":   "package mod\n",
	})
	deps, err := DependencyCheck(dir, Mapping{Source: "example.com/old/mod", Target: "example.com/new/mod"})
	require.NoError(t, err)
	require.Len(t, deps, 1)
	assert.Equal(t, DepKindModuleDecl, deps[0].Kind)
	assert.Equal(t, "go.mod", deps[0].File)
	assert.Positive(t, deps[0].Line)
	assert.Equal(t, "example.com/stale/mod", deps[0].Found)
	assert.Equal(t, "example.com/new/mod", deps[0].Expected)
}

// TestDependencyCheck_StaleImports import 仍带旧前缀:逐条文件+行号(#61 验收)。
func TestDependencyCheck_StaleImports(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"go.mod":   consistentGoMod,
		"m.go":     "package mod\n\nimport \"example.com/old/mod/sub\"\n\nvar _ = 1\n",
		"sub/s.go": "package sub\n\nimport (\n\t\"fmt\"\n\toldmod \"example.com/old/mod\"\n)\n\nvar _ = fmt.Sprintf\nvar _ = oldmod.X\n",
	})
	deps, err := DependencyCheck(dir, Mapping{Source: "example.com/old/mod", Target: "example.com/new/mod"})
	require.NoError(t, err)
	require.Len(t, deps, 2)
	assert.Equal(t, DepKindImport, deps[0].Kind)
	assert.Equal(t, "m.go", deps[0].File)
	assert.Equal(t, 3, deps[0].Line)
	assert.Equal(t, "example.com/new/mod/sub", deps[0].Expected, "子路径改写期望保持后缀")
	assert.Equal(t, "sub/s.go", deps[1].File)
	assert.Equal(t, 5, deps[1].Line)
	// 排序确定性:m.go 在 sub/s.go 前
	assert.True(t, deps[0].File <= deps[1].File)
}

// TestDependencyCheck_RequireOldSelf go.mod require 依赖旧 module 自身。
func TestDependencyCheck_RequireOldSelf(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"go.mod": "module example.com/new/mod\n\ngo 1.27\n\nrequire example.com/old/mod v0.1.0\n",
		"m.go":   "package mod\n",
	})
	deps, err := DependencyCheck(dir, Mapping{Source: "example.com/old/mod", Target: "example.com/new/mod"})
	require.NoError(t, err)
	require.Len(t, deps, 1)
	assert.Equal(t, DepKindRequire, deps[0].Kind)
}

// TestDetectLicense 识别 MIT;缺失时 Present=false。
func TestDetectLicense(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"LICENSE": "MIT License\n\nCopyright (c) 2026\n",
		"m.go":    "package mod\n",
	})
	lic := DetectLicense(dir)
	assert.True(t, lic.Present)
	assert.Equal(t, "LICENSE", lic.File)
	assert.Equal(t, "MIT", lic.LicenseType)

	empty := DetectLicense(t.TempDir())
	assert.False(t, empty.Present)
	assert.Empty(t, empty.File)
}

// TestBuildSBOM 组件清单确定性(含根 module,按 module 排序)。
func TestBuildSBOM(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"go.mod": "module example.com/new/mod\n\ngo 1.27\n\nrequire (\n\tgithub.com/b/dep v1.2.0\n\tgithub.com/a/dep v1.0.0 // indirect\n)\n",
		"m.go":   "package mod\n",
	})
	sbom, err := BuildSBOM(dir, "example.com/new/mod", "v1.0.0")
	require.NoError(t, err)
	require.NotNil(t, sbom)
	assert.Equal(t, SBOMFormat, sbom.Format)
	assert.Equal(t, "example.com/new/mod", sbom.Module)
	assert.Equal(t, "v1.0.0", sbom.Version)
	require.Len(t, sbom.Components, 3)
	// 根 module + 依赖,按 module 排序(根在 example.com 段,排最前)
	assert.Equal(t, "example.com/new/mod", sbom.Components[0].Module)
	assert.Equal(t, "github.com/a/dep", sbom.Components[1].Module)
	assert.True(t, sbom.Components[1].Indirect)
	assert.Equal(t, "github.com/b/dep", sbom.Components[2].Module)
	assert.Equal(t, "v1.2.0", sbom.Components[2].Version)

	// 无 go.mod:SBOM 缺席(nil),不算错误
	sbom, err = BuildSBOM(t.TempDir(), "m", "v1")
	require.NoError(t, err)
	assert.Nil(t, sbom)
}
