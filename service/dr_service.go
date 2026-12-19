package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/logx"

	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/pathx"
	"github.com/yi-nology/git-ferry-core/executor"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/pkg/strutil"
)

// DrillReport = executor.DrillReport(壳层直接使用)
type DrillReport = executor.DrillReport

// DrillHistoryEntry = executor.DrillHistoryEntry
type DrillHistoryEntry = executor.DrillHistoryEntry

// BackupManifest = executor.BackupManifest
type BackupManifest = executor.BackupManifest

// ManifestVerifyResult = executor.ManifestVerifyResult
type ManifestVerifyResult = executor.ManifestVerifyResult

// RunDRDrill 对指定 bundle 做灾备演练,并写入哈希链历史。
func (s *Service) RunDRDrill(ctx context.Context, name string) (*DrillReport, error) {
	dir := s.config.Sync.BackupDir
	if dir == "" {
		return nil, ErrBackupDisabled
	}
	if !pathx.IsSafeFileName(name) {
		return nil, errInvalidName
	}
	// **加密冷备要先解密再演练**:
	// 同文件的 VerifyBundle/RestoreBundle 都走 DecryptToTemp,唯独演练直接
	// 把密文喂给 `git bundle list-heads` ⇒ 配了 backup_encrypt_key 之后,
	// **真正发到异地的密文件无法演练**(能演练的只是本地明文 bundle)。
	path := filepath.Join(dir, name)
	cleanup := func() {}
	if executor.IsEncryptedFile(name) {
		tmp, derr := executor.DecryptToTemp(path, s.config.Sync.BackupEncryptKey)
		if derr != nil {
			return nil, derr
		}
		path = tmp
		cleanup = func() { _ = os.RemoveAll(filepath.Dir(tmp)) }
	}
	defer cleanup()

	rep, err := executor.RunDRDrill(ctx, path)
	if rep != nil {
		// 演练报告写不进哈希链要**报错**:否则"演练做过了"却查无此记录,
		// 而链校验仍报"完整"。
		if _, serr := executor.SaveDrillReport(s.drillHistoryPath(), rep); serr != nil {
			return rep, oekiterrors.Wrap(serr, "save drill report")
		}
	}
	return rep, err
}

// BatchDRDrill 演练多个 bundle(空=目录下全部,最多 max 个)。
func (s *Service) BatchDRDrill(ctx context.Context, names []string, max int) ([]*DrillReport, map[string]any, error) {
	dir := s.config.Sync.BackupDir
	if dir == "" {
		return nil, nil, ErrBackupDisabled
	}
	var paths []string
	if len(names) == 0 {
		all, err := executor.ListBundles(dir, "")
		if err != nil {
			return nil, nil, err
		}
		// 新→旧
		sort.Slice(all, func(i, j int) bool { return all[i].ModTime.After(all[j].ModTime) })
		if max > 0 && len(all) > max {
			all = all[:max]
		}
		for _, b := range all {
			paths = append(paths, b.Path)
		}
	} else {
		for _, n := range names {
			if !pathx.IsSafeFileName(n) {
				return nil, nil, errInvalidName
			}
			paths = append(paths, filepath.Join(dir, n))
		}
	}
	reports, summary := executor.BatchDRDrill(ctx, paths)
	// 落链错误必须浮出:与单次演练路径同口径 —— 报告写不进哈希链,
	// 审计面就少一份记录且不可见(cron 路径恰走这里,此前静默丢)。
	var chainErrs []string
	for _, r := range reports {
		if _, serr := executor.SaveDrillReport(s.drillHistoryPath(), r); serr != nil {
			chainErrs = append(chainErrs, serr.Error())
		}
	}
	if len(chainErrs) > 0 {
		return reports, summary, fmt.Errorf("演练报告落链失败 %d 条: %s",
			len(chainErrs), strings.Join(chainErrs, "; "))
	}
	return reports, summary, nil
}

// DrillHistory 读取演练历史。
func (s *Service) DrillHistory(limit int) ([]executor.DrillHistoryEntry, error) {
	return executor.LoadDrillHistory(s.drillHistoryPath(), limit)
}

// VerifyDrillChain 校验演练历史哈希链。
func (s *Service) VerifyDrillChain() (bool, int, string) {
	return executor.VerifyDrillChain(s.drillHistoryPath())
}

// backupMetaDir 备份元数据目录(TD-2):BackupMetaDir 优先,空 = BackupDir。
// 清单与演练历史写这里,与备份包分离(能写备份目录不能连带改证据)。
func (s *Service) backupMetaDir() string {
	if s.config == nil {
		return ""
	}
	if d := s.config.Sync.BackupMetaDir; d != "" {
		return d
	}
	return s.config.Sync.BackupDir
}

// BuildBackupManifest 生成并保存冷备完整性清单。
func (s *Service) BuildBackupManifest() (*executor.BackupManifest, error) {
	dir := s.config.Sync.BackupDir
	if dir == "" {
		return nil, ErrBackupDisabled
	}
	m, err := executor.BuildManifest(dir)
	if err != nil {
		return nil, err
	}
	// 清单里的 task_key 用**任务表**解析(不从文件名猜):
	// 旧实现按 "-" 切第一段 ⇒ key 带 "-" 时对不上任何任务,
	// 清单的归属信息就是错的(merkle 根只算 name|size|sha,不受影响)。
	known := s.knownTaskPrefixes()
	for i := range m.Entries {
		m.Entries[i].TaskKey = resolveBundleTaskKey(m.Entries[i].Name, known)
	}
	// 签名(#59):配置 BackupSignKey 或 BackupSignKeyFile 时对清单做
	// HMAC-SHA256 —— 恢复侧验签通过才放行 restore;签名密钥独立于加密密钥
	// (泄露不互相影响)。密钥文件读取失败 fail-closed(TD-7)。
	key, kerr := s.backupSigningKey()
	if kerr != nil {
		return nil, oekiterrors.Wrap(kerr, "resolve backup signing key")
	}
	if key != "" {
		if serr := m.SignManifest(key, s.instanceID); serr != nil {
			return nil, oekiterrors.Wrap(serr, "sign manifest")
		}
	}
	path, err := executor.SaveManifestTo(m, s.backupMetaDir())
	if err != nil {
		return nil, err
	}
	// 分离签名证据(R1):配置证据目录时写「清单哈希 + 签名块」到备份目录
	// 之外;配置了目录却拿不出签名(未配 BackupSignKey)必须 fail-closed,
	// 否则恢复侧会以为证据存在而实际缺失。
	if s.config.Sync.BackupSignatureDir != "" {
		if m.Signature == nil {
			return nil, oekiterrors.New("BackupSignatureDir 已配置但清单未签名:请先配置 BackupSignKey 或 BackupSignKeyFile")
		}
		if serr := executor.SaveSignatureEvidence(path, s.config.Sync.BackupSignatureDir, m.Signature); serr != nil {
			return nil, oekiterrors.Wrap(serr, "save signature evidence")
		}
	}
	return m, nil
}

// VerifyBackupManifest 现场重算并比对清单。
func (s *Service) VerifyBackupManifest() (*executor.ManifestVerifyResult, error) {
	dir := s.config.Sync.BackupDir
	if dir == "" {
		return nil, ErrBackupDisabled
	}
	// 还没有清单(没做过冷备)不是"错误" —— 返回"没东西可校验"的可读结果。
	// 否则调用方拿到的是 500 "load manifest: no such file or directory",
	// 看不出是"还没做冷备"还是"真出事了"。
	meta := s.backupMetaDir()
	if _, err := os.Stat(executor.ManifestPath(meta)); err != nil {
		return &executor.ManifestVerifyResult{
			OK:      false,
			Message: "尚无冷备完整性清单(还没做过冷备):先跑一次冷备生成清单,再回来校验",
		}, nil
	}
	res, err := executor.VerifyManifestAt(meta, dir)
	if err != nil {
		return nil, err
	}
	// 签名核验(#59):Merkle 之上再验 HMAC —— 有签名验不了/验签失败都
	// 判不通过(fail-closed);未签名清单照常 Merkle 校验,消息里注明。
	if stored, lerr := executor.LoadManifest(meta); lerr == nil && stored.Signature != nil {
		key, kerr := s.backupSigningKey()
		if kerr != nil {
			res.OK = false
			res.Message = "签名密钥不可用:" + kerr.Error()
			res.SignatureVerified = false
			return res, nil
		}
		if verr := stored.VerifySignature(key); verr != nil {
			res.OK = false
			res.Message = "清单签名核验未通过:" + verr.Error()
			res.SignatureVerified = false
			return res, nil
		}
		res.SignatureVerified = true
	}
	return res, nil
}

// RPOMetric 单任务/仓库的恢复点观测。
type RPOMetric struct {
	TaskKey      string    `json:"task_key"`
	RepoKey      string    `json:"repo_key,omitempty"`
	LatestBundle string    `json:"latest_bundle"`
	LastBackupAt time.Time `json:"last_backup_at"`
	BundleCount  int       `json:"bundle_count"`
	TotalSize    int64     `json:"total_size"`
	RPOSeconds   int64     `json:"rpo_seconds"`
	RPOHuman     string    `json:"rpo_human"`
	RPOViolated  bool      `json:"rpo_violated"`
	EstRTO       string    `json:"est_rto"`
	// NoRecoveryPoint 启用备份(GitBundle)但从未产出可恢复 bundle:
	// 以「任务创建至今」作为 RPO 下界,仍按策略参与违约判定。
	NoRecoveryPoint bool `json:"no_recovery_point"`
}

// RPOReport 全量 RPO/RTO 观测。
type RPOReport struct {
	Generated       time.Time   `json:"generated"`
	BackupDir       string      `json:"backup_dir"`
	RPOMaxSeconds   int64       `json:"rpo_max_seconds"`
	OverallRPOSec   int64       `json:"overall_rpo_seconds"`
	OverallRPOHuman string      `json:"overall_rpo_human"`
	WorstTask       string      `json:"worst_task"`
	Violations      int         `json:"violations"`
	Metrics         []RPOMetric `json:"metrics"`
}

// rpoBundleCacheTTL RPO bundle 列表缓存有效期:备份写入没有统一 hook
// (executor 直接落盘),TTL 是防陈旧的上限;主动失效用于清理/恢复路径。
const rpoBundleCacheTTL = 10 * time.Second

type rpoBundleCache struct {
	dir     string
	at      time.Time
	bundles []executor.BundleInfo
}

// listBundlesForRPO 带短 TTL 的 ListBundles(TD-5):RPO Dashboard 每次渲染
// 都要列目录 + stat,10k bundle 时是 O(N) 系统调用;并发请求共用一次快照
// (持锁期间执行,顺带防缓存击穿)。
func (s *Service) listBundlesForRPO(dir string) ([]executor.BundleInfo, error) {
	now := time.Now()
	s.rpoCacheMu.Lock()
	defer s.rpoCacheMu.Unlock()
	if s.rpoCache != nil && s.rpoCache.dir == dir && now.Sub(s.rpoCache.at) < rpoBundleCacheTTL {
		return s.rpoCache.bundles, nil
	}
	all, err := executor.ListBundles(dir, "")
	if err != nil {
		return nil, err
	}
	s.rpoCache = &rpoBundleCache{dir: dir, at: now, bundles: all}
	return all, nil
}

// invalidateRPOCache 备份目录内容变化后主动失效(清理/恢复等已知写路径)。
func (s *Service) invalidateRPOCache() {
	s.rpoCacheMu.Lock()
	s.rpoCache = nil
	s.rpoCacheMu.Unlock()
}

// RPOReport 按冷备目录聚合每个任务的备份新鲜度(RPO)与估算恢复时间(RTO)。
// rpoMaxSeconds>0 时标记超标任务。
func (s *Service) RPOReport(rpoMaxSeconds int64) (*RPOReport, error) {
	dir := s.config.Sync.BackupDir
	if dir == "" {
		return nil, ErrBackupDisabled
	}
	all, err := s.listBundlesForRPO(dir)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	// 任务 key 的**权威来源是任务表**,不是文件名。
	//
	// 旧实现从文件名反推(按 "-" 切第一段)⇒ 任务 key 里带 "-" 时
	// ("prod-eu" / "prod-us"、以及 UUID)反推出来的值要么对不上任何任务,
	// 要么**两个任务被合成一条指标** —— 停更 3 天的任务被另一个
	// 5 分钟前刚备份的任务"洗白",超标不报警。
	tasks, terr := s.allTasksForRPO()
	if terr != nil {
		// 任务表不可读:降级为"按文件名归组",观测面不因 DB 抖动变空。
		logx.Warn("RPO 报告:取任务列表失败,冷备将按文件名归组(可能不精确)", "error", terr)
	}
	known := taskPrefixes(tasks)
	byTask := map[string][]executor.BundleInfo{}
	for _, b := range all {
		key := b.TaskKey
		if key == "" {
			key = resolveBundleTaskKey(b.Name, known)
		}
		byTask[key] = append(byTask[key], b)
	}
	// 统计全集 = 启用备份的任务 ∪ 已有 bundle 的任务。
	// 只遍历 bundle 会让「启用备份但从未成功生成」的任务从报告消失,
	// RPO 告警永远看不到它(P1)。
	universe := map[string]*model.SyncTask{}
	for _, t := range tasks {
		if t != nil && t.Key != "" && t.GitBundle {
			universe[t.Key] = t
		}
	}
	keys := make(map[string]struct{}, len(byTask)+len(universe))
	for k := range byTask {
		keys[k] = struct{}{}
	}
	for k := range universe {
		keys[k] = struct{}{}
	}
	rep := &RPOReport{
		Generated:     now.UTC(),
		BackupDir:     dir,
		RPOMaxSeconds: rpoMaxSeconds,
		Metrics:       []RPOMetric{},
	}
	var worstSec int64 = -1
	for task := range keys {
		bundles := byTask[task]
		if len(bundles) == 0 {
			// 零恢复点:任务创建至今为 RPO 下界(无更早可信起点)。
			// 超过窗口仍无 bundle ⇒ 按策略违约,不再从统计中消失。
			rpo := int64(now.Sub(universe[task].CreatedAt).Seconds())
			if rpo < 0 {
				rpo = 0
			}
			m := RPOMetric{
				TaskKey:         task,
				RPOSeconds:      rpo,
				RPOHuman:        humanSeconds(rpo),
				NoRecoveryPoint: true,
			}
			if rpoMaxSeconds > 0 {
				m.RPOViolated = rpo > rpoMaxSeconds
				if m.RPOViolated {
					rep.Violations++
				}
			}
			if rpo > worstSec {
				worstSec = rpo
				rep.WorstTask = task
			}
			rep.Metrics = append(rep.Metrics, m)
			continue
		}
		sort.Slice(bundles, func(i, j int) bool { return bundles[i].ModTime.After(bundles[j].ModTime) })
		latest := bundles[0]
		rpo := int64(now.Sub(latest.ModTime).Seconds())
		var total int64
		for _, b := range bundles {
			total += b.Size
		}
		m := RPOMetric{
			TaskKey:      task,
			LatestBundle: latest.Name,
			LastBackupAt: latest.ModTime.UTC(),
			BundleCount:  len(bundles),
			TotalSize:    total,
			RPOSeconds:   rpo,
			RPOHuman:     humanSeconds(rpo),
			EstRTO:       estimateRTO(latest.Size),
		}
		if rpoMaxSeconds > 0 {
			m.RPOViolated = rpo > rpoMaxSeconds
			if m.RPOViolated {
				rep.Violations++
			}
		}
		if rpo > worstSec {
			worstSec = rpo
			rep.WorstTask = task
		}
		rep.Metrics = append(rep.Metrics, m)
	}
	sort.Slice(rep.Metrics, func(i, j int) bool {
		return rep.Metrics[i].RPOSeconds > rep.Metrics[j].RPOSeconds
	})
	rep.OverallRPOSec = worstSec
	if worstSec >= 0 {
		rep.OverallRPOHuman = humanSeconds(worstSec)
	}
	return rep, nil
}

func (s *Service) drillHistoryPath() string {
	// TD-2:演练历史与清单同属完整性证据,放元数据目录(默认=备份目录,
	// 存量兼容);与备份包分离后,能写备份目录的主体不能连带改写证据。
	dir := s.backupMetaDir()
	if dir == "" {
		dir = "data"
	}
	return filepath.Join(dir, "drill-history.jsonl")
}

// knownTaskPrefixes 返回"任务 key 文件名前缀 → 真实任务 key"的映射。
//
// 冷备文件名以 SanitizeFileToken(taskKey) + "-" 开头 ⇒ 用**最长前缀匹配**
// 就能把文件映射回真实任务,不需要从文件名里"猜"。
func (s *Service) knownTaskPrefixes() map[string]string {
	tasks, err := s.allTasksForRPO()
	if err != nil {
		logx.Warn("RPO 报告:取任务列表失败,冷备将按文件名归组(可能不精确)", "error", err)
		return map[string]string{}
	}
	return taskPrefixes(tasks)
}

// allTasksForRPO 全量任务(不分页)—— RPO 统计全集不能受列表分页钳制。
// 没有任务服务(测试/精简装配)时返回空集,调用方退回文件名归组。
func (s *Service) allTasksForRPO() ([]*model.SyncTask, error) {
	if s == nil || s.tasks == nil || s.tasks.taskRepository == nil {
		return nil, nil
	}
	return s.tasks.taskRepository.FindAllForExport(context.Background())
}

// taskPrefixes 把任务表映射为「文件名前缀 → 真实任务 key」。
func taskPrefixes(tasks []*model.SyncTask) map[string]string {
	out := make(map[string]string, len(tasks))
	for _, t := range tasks {
		if t == nil || t.Key == "" {
			continue
		}
		out[strutil.SanitizeFileToken(t.Key)+"-"] = t.Key
	}
	return out
}

// resolveBundleTaskKey 把冷备文件名映射回任务 key。
//
// 已知任务 ⇒ 最长前缀匹配(返回真实 key);
// 未知任务(已删除/超出任务列表上限)⇒ 去掉扩展名与末尾时间戳,
// **至少不把两个任务合成一条指标**(旧实现按 "-" 切第一段会)。
func resolveBundleTaskKey(name string, known map[string]string) string {
	best, bestKey := "", ""
	for prefix, key := range known {
		if strings.HasPrefix(name, prefix) && len(prefix) > len(best) {
			best, bestKey = prefix, key
		}
	}
	if bestKey != "" {
		return bestKey
	}
	base := name
	for _, suf := range []string{".bundle.enc", ".tar.enc", ".bundle", ".tar"} {
		if strings.HasSuffix(base, suf) {
			base = strings.TrimSuffix(base, suf)
			break
		}
	}
	// 末尾是 "-20060102-150405"(时间戳 15 字符 + 分隔符 = 16)⇒ 去掉
	if len(base) > 16 && base[len(base)-16] == '-' {
		base = base[:len(base)-16]
	}
	return base
}

func humanSeconds(sec int64) string {
	if sec < 0 {
		return "n/a"
	}
	if sec < 60 {
		return formatSec(sec) + "s"
	}
	if sec < 3600 {
		return formatSec(sec/60) + "m"
	}
	if sec < 86400 {
		return formatSec(sec/3600) + "h"
	}
	return formatSec(sec/86400) + "d"
}

func formatSec(n int64) string {
	return strconv.FormatInt(n, 10)
}

// estimateRTO 按 bundle 大小粗估恢复耗时(经验值:约 80MB/s 落盘+fsck)。
func estimateRTO(size int64) string {
	const bytesPerSec = 80 * 1024 * 1024
	if size <= 0 {
		return "<1s"
	}
	sec := size / bytesPerSec
	if sec < 1 {
		sec = 1
	}
	// fsck 固定开销约 2s
	sec += 2
	return humanSeconds(sec)
}

// ExportDrillHistory 导出演练历史为 JSON 或 CSV(供审计/上报)。
func (s *Service) ExportDrillHistory(format string, limit int) (contentType string, data []byte, err error) {
	entries, err := s.DrillHistory(limit)
	if err != nil {
		return "", nil, err
	}
	if format == "csv" {
		var b strings.Builder
		b.WriteString("bundle_name,started_at,duration_ms,success,fsck_ok,commit_count,est_rto,bundle_size,missing_refs,errors,hash\n")
		for _, e := range entries {
			r := e.Report
			if r == nil {
				continue
			}
			miss := strings.Join(r.MissingRefs, "|")
			errs := strings.Join(r.Errors, "|")
			b.WriteString(strutil.CSVEscape(r.BundleName) + "," +
				strutil.CSVEscape(r.StartedAt.Format(time.RFC3339)) + "," +
				strconv.FormatInt(r.DurationMS, 10) + "," +
				strconv.FormatBool(r.Success) + "," +
				strconv.FormatBool(r.FsckOK) + "," +
				strconv.Itoa(r.CommitCount) + "," +
				strutil.CSVEscape(r.EstRTO) + "," +
				strconv.FormatInt(r.BundleSize, 10) + "," +
				strutil.CSVEscape(miss) + "," +
				strutil.CSVEscape(errs) + "," +
				strutil.CSVEscape(e.Hash) + "\n")
		}
		return "text/csv; charset=utf-8", []byte(b.String()), nil
	}
	out, err := json.MarshalIndent(map[string]any{
		"exported_at": time.Now().UTC().Format(time.RFC3339),
		"total":       len(entries),
		"items":       entries,
	}, "", "  ")
	if err != nil {
		return "", nil, err
	}
	return "application/json; charset=utf-8", out, nil
}
