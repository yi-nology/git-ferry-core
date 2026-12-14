package executor

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yi-nology/git-ferry-core/pkg/strutil"

	"github.com/oekit/pkg/encoding"
	oekiterrors "github.com/oekit/pkg/errors"
)

// ManifestEntry 单个冷备文件的完整性条目。
type ManifestEntry struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	SHA256   string    `json:"sha256"`
	ModTime  time.Time `json:"mod_time"`
	TaskKey  string    `json:"task_key,omitempty"`
	LeafHash string    `json:"leaf_hash"`
}

// BackupManifest 冷备目录的完整性清单(Merkle 根可证明「目录未被静默篡改」)。
//
// v2(#59):新增 Signature —— 备份签名密钥对**不含签名字段的规范化
// JSON**做 HMAC-SHA256;恢复侧验签通过才允许 restore(验签失败拒绝并
// 入审计)。签名把「清单本身被篡改」从可检测升级为可拒止:
// 攻击者改 Merkle 根与条目可以自洽,但没有密钥造不出合法签名。
type BackupManifest struct {
	Version    int             `json:"version"`
	Generated  time.Time       `json:"generated"`
	BackupDir  string          `json:"backup_dir"`
	EntryCount int             `json:"entry_count"`
	TotalSize  int64           `json:"total_size"`
	MerkleRoot string          `json:"merkle_root"`
	Entries    []ManifestEntry `json:"entries"`
	// Signature 签名块(v2;nil = 未签名:未配置 BackupSignKey 的存量
	// 清单仍可校验 Merkle,但 restore 门禁会对「有签名字段却验不了」
	// fail-closed)。
	Signature *ManifestSignature `json:"signature,omitempty"`
}

// ManifestSignature 清单签名块(#59)。
type ManifestSignature struct {
	// Algorithm 当前恒为 "HMAC-SHA256"。
	Algorithm string `json:"algorithm"`
	// Signer 签名者标识(实例名/操作者,观测面)。
	Signer string `json:"signer,omitempty"`
	// SignedAt 签名时间(UTC)。
	SignedAt time.Time `json:"signed_at"`
	// Value hex(HMAC-SHA256(key, canonical_json(manifest 去掉本字段)))。
	Value string `json:"value"`
}

// ManifestSignatureAlgorithm 当前签名算法标识(验签侧只认它)。
const ManifestSignatureAlgorithm = "HMAC-SHA256"

// SignManifest 就地给清单签名:key 派生(SHA256(key) 作 HMAC 密钥),
// 签名对象是**去掉 Signature 字段后的规范化 JSON**(确定性字节,
// 与字段顺序无关——json.Marshal 结构体序固定)。
func (m *BackupManifest) SignManifest(key, signer string) error {
	if key == "" {
		return oekiterrors.New("sign manifest: key is empty")
	}
	mac, err := manifestMAC(key)
	if err != nil {
		return err
	}
	m.Signature = nil // 载荷不含签名字段
	payload, jerr := json.Marshal(m)
	if jerr != nil {
		return jerr
	}
	m.Signature = &ManifestSignature{
		Algorithm: ManifestSignatureAlgorithm,
		Signer:    signer,
		SignedAt:  time.Now().UTC(),
		Value:     hex.EncodeToString(mac.Sum(payload)),
	}
	return nil
}

// VerifySignature 校验清单签名:未签名清单返回 ErrManifestUnsigned
// (调用方决定存量兼容策略);签名存在但 key 为空/算法未知/值不匹配
// 一律报错 —— 「有签名验不了」必须 fail-closed。
func (m *BackupManifest) VerifySignature(key string) error {
	if m.Signature == nil {
		return ErrManifestUnsigned
	}
	if m.Signature.Algorithm != ManifestSignatureAlgorithm {
		return oekiterrors.New("manifest signature: unknown algorithm " + m.Signature.Algorithm)
	}
	if key == "" {
		return oekiterrors.New("manifest signature present but no verify key configured")
	}
	mac, err := manifestMAC(key)
	if err != nil {
		return err
	}
	sig := m.Signature
	m.Signature = nil
	payload, jerr := json.Marshal(m)
	m.Signature = sig
	if jerr != nil {
		return jerr
	}
	if hex.EncodeToString(mac.Sum(payload)) != sig.Value {
		return ErrManifestSignatureInvalid
	}
	return nil
}

// ErrManifestUnsigned / ErrManifestSignatureInvalid 清单签名哨兵
// (调用方 errors.Is 分型;restore 门禁对两者都拒绝)。
var (
	ErrManifestUnsigned         = oekiterrors.New("manifest is unsigned (no signature block)")
	ErrManifestSignatureInvalid = oekiterrors.New("manifest signature verification failed: backup package must not be restored")
)

func manifestMAC(key string) (hash.Hash, error) {
	sum := sha256.Sum256([]byte(key))
	return hmac.New(sha256.New, sum[:]), nil
}

const manifestFileName = "backup-manifest.json"

// BuildManifest 扫描 backupDir 下所有 .bundle,计算 SHA256 与 Merkle 根。
func BuildManifest(backupDir string) (*BackupManifest, error) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		if os.IsNotExist(err) {
			return &BackupManifest{
				Version:   1,
				Generated: time.Now().UTC(),
				BackupDir: backupDir,
				Entries:   []ManifestEntry{},
			}, nil
		}
		return nil, err
	}
	m := &BackupManifest{
		Version:   1,
		Generated: time.Now().UTC(),
		BackupDir: backupDir,
		Entries:   []ManifestEntry{},
	}
	for _, e := range entries {
		if e.IsDir() || !IsBackupProduct(e.Name()) {
			continue
		}
		path := filepath.Join(backupDir, e.Name())
		fi, err := e.Info()
		if err != nil {
			continue
		}
		sum, err := fileSHA256(path)
		if err != nil {
			return nil, oekiterrors.Wrap(err, fmt.Sprintf("hash %s", e.Name()))
		}
		leaf := leafHash(e.Name(), fi.Size(), sum)
		m.Entries = append(m.Entries, ManifestEntry{
			Name:     e.Name(),
			Size:     fi.Size(),
			SHA256:   sum,
			ModTime:  fi.ModTime().UTC(),
			LeafHash: leaf,
		})
		m.TotalSize += fi.Size()
	}
	// 名称排序保证 Merkle 根确定性
	sort.Slice(m.Entries, func(i, j int) bool {
		return m.Entries[i].Name < m.Entries[j].Name
	})
	// TaskKey 不在这里反解:文件名是 <taskKey>-<branch>-<ts>,而 taskKey
	// 本身允许含 '-'，按 '-' 切第一段会把 key 截错。需要归属的调用方
	// (service.BuildBackupManifest) 用已知任务清单做最长前缀匹配回填。
	m.EntryCount = len(m.Entries)
	m.MerkleRoot = merkleRoot(m.Entries)
	return m, nil
}

// SaveManifest 写入 backupDir/backup-manifest.json(兼容入口)。
func SaveManifest(m *BackupManifest) (string, error) {
	return SaveManifestTo(m, m.BackupDir)
}

// SaveManifestTo 把清单写入指定元数据目录(TD-2:与备份目录分离,
// 便于独立权限/secret 挂载;默认调用方传 BackupDir 保持兼容)。
func SaveManifestTo(m *BackupManifest, dir string) (string, error) {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, manifestFileName)
	if err := os.WriteFile(path, data, 0o640); err != nil {
		return "", err
	}
	return path, nil
}

// LoadManifest 读取已保存的清单。
func LoadManifest(backupDir string) (*BackupManifest, error) {
	path := filepath.Join(backupDir, manifestFileName)
	data, err := os.ReadFile(path) //nolint:gosec // 内部路径
	if err != nil {
		return nil, err
	}
	var m BackupManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// ManifestPath 清单文件的绝对路径(签名证据绑定用)。
func ManifestPath(backupDir string) string {
	return filepath.Join(backupDir, manifestFileName)
}

// signatureEvidenceFileName 分离存储的签名证据文件名。
const signatureEvidenceFileName = "backup-manifest.sig.json"

// ManifestSignatureEvidence 与备份目录分离存储的签名证据:
// 绑定「清单文件内容哈希 + 签名块」。备份包与清单一同被替换时,
// 只要证据目录未被同步篡改,哈希绑定就会失配而拒绝恢复。
type ManifestSignatureEvidence struct {
	Version        int               `json:"version"`
	ManifestSHA256 string            `json:"manifest_sha256"`
	Signature      ManifestSignature `json:"signature"`
	RecordedAt     time.Time         `json:"recorded_at"`
}

// SaveSignatureEvidence 把清单哈希与签名块写入独立证据目录(0600)。
// signatureDir 为空或清单未签名 ⇒ 报错(fail-closed,不静默跳过)。
func SaveSignatureEvidence(manifestPath, signatureDir string, sig *ManifestSignature) error {
	if signatureDir == "" {
		return oekiterrors.New("signature evidence: directory is empty")
	}
	if sig == nil {
		return oekiterrors.New("signature evidence: manifest is unsigned")
	}
	sum, err := fileSHA256(manifestPath)
	if err != nil {
		return oekiterrors.Wrap(err, "hash manifest for evidence")
	}
	ev := ManifestSignatureEvidence{
		Version:        1,
		ManifestSHA256: sum,
		Signature:      *sig,
		RecordedAt:     time.Now().UTC(),
	}
	data, err := json.MarshalIndent(ev, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(signatureDir, 0o700); err != nil {
		return oekiterrors.Wrap(err, "create signature evidence dir")
	}
	path := filepath.Join(signatureDir, signatureEvidenceFileName)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return oekiterrors.Wrap(err, "write signature evidence")
	}
	return nil
}

// VerifySignatureEvidence 校验分离签名证据与当前清单/签名一致且验签通过:
//  1. 证据存在且可解析(缺失/损坏 ⇒ 拒绝);
//  2. 当前清单文件哈希 == 证据绑定哈希(清单被替换 ⇒ 拒绝);
//  3. 清单内嵌签名块 == 证据签名块(证据与清单来自同一次签名);
//  4. HMAC-SHA256 验签通过(无密钥无法伪造)。
func VerifySignatureEvidence(manifestPath, signatureDir, key string) error {
	if signatureDir == "" {
		return oekiterrors.New("signature evidence: directory is empty")
	}
	path := filepath.Join(signatureDir, signatureEvidenceFileName)
	data, err := os.ReadFile(path) //nolint:gosec // 内部路径
	if err != nil {
		return oekiterrors.Wrap(err, "load signature evidence")
	}
	var ev ManifestSignatureEvidence
	if err := json.Unmarshal(data, &ev); err != nil {
		return oekiterrors.Wrap(err, "decode signature evidence")
	}
	sum, err := fileSHA256(manifestPath)
	if err != nil {
		return oekiterrors.Wrap(err, "hash manifest")
	}
	if sum != ev.ManifestSHA256 {
		return oekiterrors.New("签名证据与当前清单不符(清单可能被替换),拒绝恢复")
	}
	m, err := LoadManifest(filepath.Dir(manifestPath))
	if err != nil {
		return oekiterrors.Wrap(err, "load manifest for evidence")
	}
	if m.Signature == nil {
		return oekiterrors.New("签名证据存在但清单未签名,拒绝恢复")
	}
	if m.Signature.Value != ev.Signature.Value ||
		m.Signature.Algorithm != ev.Signature.Algorithm ||
		!m.Signature.SignedAt.Equal(ev.Signature.SignedAt) {
		return oekiterrors.New("签名证据与清单签名块不一致,拒绝恢复")
	}
	if err := m.VerifySignature(key); err != nil {
		return oekiterrors.Wrap(err, "signature evidence verify")
	}
	return nil
}

// ManifestVerifyResult 清单校验结果。
type ManifestVerifyResult struct {
	OK bool `json:"ok"`
	// SignatureVerified 签名核验结果(true=签名验证通过;false=无签名
	// 或验签失败 —— 具体看 Message;#59)。
	SignatureVerified bool     `json:"signature_verified"`
	MerkleRoot        string   `json:"merkle_root"`
	StoredRoot        string   `json:"stored_root,omitempty"`
	CheckedCount      int      `json:"checked_count"`
	MissingFiles      []string `json:"missing_files,omitempty"`
	HashMismatch      []string `json:"hash_mismatch,omitempty"`
	ExtraFiles        []string `json:"extra_files,omitempty"`
	Message           string   `json:"message"`
}

// VerifyManifest 现场重算并与存储清单比对。
// 既能发现文件被删/被改,也能发现目录被塞入多余 bundle。
func VerifyManifest(backupDir string) (*ManifestVerifyResult, error) {
	return VerifyManifestAt(backupDir, backupDir)
}

// VerifyManifestAt 从 manifestDir 读清单、对 backupDir 现场重算(TD-2:
// 清单可放独立元数据目录)。默认 metaDir=backupDir 时与 VerifyManifest 等价。
func VerifyManifestAt(manifestDir, backupDir string) (*ManifestVerifyResult, error) {
	stored, err := LoadManifest(manifestDir)
	if err != nil {
		return nil, oekiterrors.Wrap(err, "load manifest")
	}
	fresh, err := BuildManifest(backupDir)
	if err != nil {
		return nil, oekiterrors.Wrap(err, "rebuild manifest")
	}
	res := &ManifestVerifyResult{
		MerkleRoot: fresh.MerkleRoot,
		StoredRoot: stored.MerkleRoot,
	}
	storedMap := map[string]ManifestEntry{}
	for _, e := range stored.Entries {
		storedMap[e.Name] = e
	}
	freshMap := map[string]ManifestEntry{}
	for _, e := range fresh.Entries {
		freshMap[e.Name] = e
	}
	for name, se := range storedMap {
		fe, ok := freshMap[name]
		if !ok {
			res.MissingFiles = append(res.MissingFiles, name)
			continue
		}
		res.CheckedCount++
		if fe.SHA256 != se.SHA256 {
			res.HashMismatch = append(res.HashMismatch, name)
		}
	}
	for name := range freshMap {
		if _, ok := storedMap[name]; !ok {
			res.ExtraFiles = append(res.ExtraFiles, name)
		}
	}
	res.OK = len(res.MissingFiles) == 0 && len(res.HashMismatch) == 0 &&
		len(res.ExtraFiles) == 0 && fresh.MerkleRoot == stored.MerkleRoot
	// **零条目 = 一个文件都没校验**,不是"校验通过"。
	//
	// merkleRoot 对空列表返回 "" ⇒ 两边都是 "" 时 OK 判定成立,
	// 消息还写着 "merkle root matches" —— 备份目录为空/只有非 .bundle 产物时,
	// 运维看到的是**绿色通过**,而实际什么都没校验(发到异地的密文件也不在覆盖范围)。
	if res.OK && len(fresh.Entries) == 0 {
		res.OK = false
		res.Message = "没有可校验的冷备产物(备份目录里没有 .bundle/.tar 产物)—— 校验未实际执行"
	} else if res.OK {
		res.Message = "backup integrity verified: merkle root matches"
	} else {
		parts := []string{}
		if len(res.MissingFiles) > 0 {
			parts = append(parts, "missing")
		}
		if len(res.HashMismatch) > 0 {
			parts = append(parts, "hash mismatch")
		}
		if len(res.ExtraFiles) > 0 {
			parts = append(parts, "extra files")
		}
		if fresh.MerkleRoot != stored.MerkleRoot {
			parts = append(parts, "merkle root drift")
		}
		res.Message = "integrity check failed: " + strings.Join(parts, ", ")
	}
	return res, nil
}

// FileSHA256 计算文件 SHA256(恢复验签门 #59 复用;导出供 service 层)。
func FileSHA256(path string) (string, error) {
	return fileSHA256(path)
}

func fileSHA256(path string) (string, error) {
	// 流式单遍哈希(oekit/pkg/encoding.Sha256Tee):冷备 bundle 可达 GB 级,
	// 旧实现 ReadFile 把整个文件读进内存会造成 OOM 尖峰;摘要口径不变。
	f, err := os.Open(path) //nolint:gosec // 内部路径
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	_, sum, err := encoding.Sha256Tee(f, io.Discard)
	if err != nil {
		return "", err
	}
	return sum, nil
}

func leafHash(name string, size int64, contentSHA string) string {
	h := sha256.Sum256([]byte(name + "|" + strutil.Itoa64(size) + "|" + contentSHA))
	return hex.EncodeToString(h[:])
}

// merkleRoot 自底向上两两哈希;奇数个时最后一个提升。
func merkleRoot(entries []ManifestEntry) string {
	if len(entries) == 0 {
		return ""
	}
	level := make([]string, len(entries))
	for i, e := range entries {
		level[i] = e.LeafHash
	}
	for len(level) > 1 {
		var next []string
		for i := 0; i < len(level); i += 2 {
			if i+1 < len(level) {
				h := sha256.Sum256([]byte(level[i] + level[i+1]))
				next = append(next, hex.EncodeToString(h[:]))
			} else {
				next = append(next, level[i])
			}
		}
		level = next
	}
	return level[0]
}
