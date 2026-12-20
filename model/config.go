package model

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/oekit/core/config"
	"github.com/oekit/pkg/errors"
)

type Config struct {
	// Mode 显式部署模式(见 DeployMode* 常量):
	// 空 = standalone(零配置兼容,当前行为不变);
	// 显式声明 distributed/worker 后按该模式的硬约束校验,不满足即拒绝启动。
	Mode      string          `yaml:"mode" env:"GIT_SYNC_MODE"`
	Server    ServerConfig    `yaml:"server"`
	Database  DatabaseConfig  `yaml:"database"`
	Redis     RedisConfig     `yaml:"redis"`
	Git       GitConfig       `yaml:"git"`
	Sync      SyncConfig      `yaml:"sync"`
	Webhook   WebhookConfig   `yaml:"webhook"`
	Log       LogConfig       `yaml:"log"`
	Templates TemplatesConfig `yaml:"templates"`
}

// 部署模式(Config.Mode)。
const (
	// DeployModeStandalone 单实例:sqlite/MySQL 均可;durable_queue 任意;
	// execute_jobs 默认 true(显式 false 无语义,拒绝)。
	DeployModeStandalone = "standalone"
	// DeployModeDistributed 多副本:必须 MySQL + durable_queue=true +
	// Redis 已配置 + mirror_lock_fail_closed=true(见 ValidateDeploymentMode)。
	DeployModeDistributed = "distributed"
	// DeployModeWorker 纯执行角色:durable_queue=true 且 execute_jobs!=false;
	// 不暴露管理 API 属壳层约束,core 只能校验队列/执行开关。
	DeployModeWorker = "worker"
)

// TemplatesConfig 同步策略模板库（JSON 文件存储，壳层原本直接持有；下沉到 core 统一管理）。
type TemplatesConfig struct {
	// Path 模板库文件路径，空 = data/templates.json（与历史壳层默认一致）。
	Path string `yaml:"path" env:"GIT_SYNC_TEMPLATES_PATH"`
}

// ServerConfig 壳层 HTTP 监听相关配置。
// 用户登录 / API Key / SSO 等鉴权不属于本库；由 git-ferry / git-ferry-intranet 自行持有。
// core 库本身不监听端口、不做用户鉴权。
type ServerConfig struct {
	Host string `yaml:"host" env:"GIT_SYNC_SERVER_HOST"`
	Port int    `yaml:"port" env:"GIT_SYNC_SERVER_PORT"`
	Mode string `yaml:"mode" env:"GIT_SYNC_SERVER_MODE"`
	// TrustedProxies 可信代理网段(CIDR)。空 = 不信任任何代理头(XFF 一律
	// 忽略,ClientIP=直连对端);反代/Ingress 部署必须配置,否则限流与审计
	// 看到的全是代理 IP(P2b,2026-12-20 安全深扫:缺省信任 0.0.0.0/0 时
	// XFF 可被任意伪造)。
	TrustedProxies []string `yaml:"trusted_proxies"`
}

type DatabaseConfig struct {
	Driver         string `yaml:"driver" env:"GIT_SYNC_DB_DRIVER"`
	DSN            string `yaml:"dsn" env:"GIT_SYNC_DB_DSN"`
	MaxIdleConns   int    `yaml:"max_idle_conns" env:"GIT_SYNC_DB_MAX_IDLE_CONNS"`
	MaxOpenConns   int    `yaml:"max_open_conns" env:"GIT_SYNC_DB_MAX_OPEN_CONNS"`
	ConnMaxLifeSec int    `yaml:"conn_max_life_sec" env:"GIT_SYNC_DB_CONN_MAX_LIFE_SEC"` // 连接最大存活秒数,0 用默认 5 分钟
	ConnMaxIdleSec int    `yaml:"conn_max_idle_sec" env:"GIT_SYNC_DB_CONN_MAX_IDLE_SEC"` // 空闲连接最大存活秒数,0 用默认 2 分钟
}

type RedisConfig struct {
	Addr            string `yaml:"addr" env:"GIT_SYNC_REDIS_ADDR"`
	Password        string `yaml:"password" env:"GIT_SYNC_REDIS_PASSWORD"`
	DB              int    `yaml:"db" env:"GIT_SYNC_REDIS_DB"`
	PoolSize        int    `yaml:"pool_size" env:"GIT_SYNC_REDIS_POOL_SIZE"`                 // 连接池大小,0 用 go-redis 默认(10*GOMAXPROCS)
	MinIdleConns    int    `yaml:"min_idle_conns" env:"GIT_SYNC_REDIS_MIN_IDLE_CONNS"`       // 最小空闲连接数,0 不预热
	DialTimeoutSec  int    `yaml:"dial_timeout_sec" env:"GIT_SYNC_REDIS_DIAL_TIMEOUT_SEC"`   // 建连超时秒数,0 不设超时
	ReadTimeoutSec  int    `yaml:"read_timeout_sec" env:"GIT_SYNC_REDIS_READ_TIMEOUT_SEC"`   // 读超时秒数,0 不设超时
	WriteTimeoutSec int    `yaml:"write_timeout_sec" env:"GIT_SYNC_REDIS_WRITE_TIMEOUT_SEC"` // 写超时秒数,0 不设超时
}

type GitConfig struct {
	Backend string `yaml:"backend" env:"GIT_SYNC_GIT_BACKEND"`
	TempDir string `yaml:"temp_dir" env:"GIT_SYNC_GIT_TEMP_DIR"`
}

// BackupDestinationConfig 冷备多目的地之一(s3/webdav/azure/local)。
type BackupDestinationConfig struct {
	Type string `yaml:"type" json:"type"` // s3 | webdav | azure | local
	Name string `yaml:"name" json:"name"`
	// S3/OSS/MinIO
	Endpoint  string `yaml:"endpoint,omitempty" json:"endpoint,omitempty"`
	Region    string `yaml:"region,omitempty" json:"region,omitempty"`
	Bucket    string `yaml:"bucket,omitempty" json:"bucket,omitempty"`
	Prefix    string `yaml:"prefix,omitempty" json:"prefix,omitempty"`
	AccessKey string `yaml:"access_key,omitempty" json:"access_key,omitempty"`
	SecretKey string `yaml:"secret_key,omitempty" json:"secret_key,omitempty"`
	PathStyle bool   `yaml:"path_style,omitempty" json:"path_style,omitempty"`
	// WebDAV / local dir(用 url 字段)
	URL      string `yaml:"url,omitempty" json:"url,omitempty"`
	Username string `yaml:"username,omitempty" json:"username,omitempty"`
	Password string `yaml:"password,omitempty" json:"password,omitempty"`
	// Azure Blob
	AccountName string `yaml:"account_name,omitempty" json:"account_name,omitempty"`
	AccountKey  string `yaml:"account_key,omitempty" json:"account_key,omitempty"`
	Container   string `yaml:"container,omitempty" json:"container,omitempty"`
	Enabled     *bool  `yaml:"enabled,omitempty" json:"enabled,omitempty"`
}

type SyncConfig struct {
	// BackupDir git bundle 冷备输出目录(空=禁用)
	BackupDir string `yaml:"backup_dir" env:"GIT_SYNC_BACKUP_DIR"`
	// HistoryWorkDir 历史同步的移植产物目录(apply 的工作副本)。
	//
	// 空 = 系统临时目录下的 git-ferry-history 子目录。
	// **建议指到持久目录**:产物要活到「apply 之后的那次 push」,
	// 放临时目录的话,系统清理临时文件会把待推送的产物删掉。
	HistoryWorkDir string `yaml:"history_work_dir" env:"GIT_SYNC_HISTORY_WORK_DIR"`
	// BackupKeep 每任务保留最近 N 份 bundle(0=不轮转,全部保留)
	BackupKeep int `yaml:"backup_keep" env:"GIT_SYNC_BACKUP_KEEP"`
	// BackupDestinations 多目的地扇出(s3/webdav/azure/local);
	// 逐目的地独立成功/失败。
	BackupDestinations []BackupDestinationConfig `yaml:"backup_destinations"`
	// BackupEncryptKey 冷备加密密钥(base64 32 字节 AES-256-GCM);空=不加密。
	// 加密文件后缀 .bundle.enc,恢复时需同一密钥。
	BackupEncryptKey string `yaml:"backup_encrypt_key" env:"GIT_SYNC_BACKUP_ENCRYPT_KEY"`
	// BackupRetentionDays 冷备保留天数(0=不按天清理);与 BackupKeep 取更严者。
	BackupRetentionDays int `yaml:"backup_retention_days" env:"GIT_SYNC_BACKUP_RETENTION_DAYS"`
	// LegalHold 冻结清理(合规保留),true 时禁止自动轮转/过期删除。
	LegalHold bool `yaml:"legal_hold" env:"GIT_SYNC_LEGAL_HOLD"`
	// BackupSignKey 备份清单签名密钥(#59):配置后 BuildBackupManifest
	// 对清单做 HMAC-SHA256 签名,恢复侧(RestoreBundle)验签通过才放行
	// ——「有签名字段却验不了」fail-closed 拒绝。空 = 不签名(存量兼容,
	// Merkle 完整性照常)。独立于 BackupEncryptKey:签名密钥泄露不影响
	// 加密面,反之亦然。
	BackupSignKey string `yaml:"backup_sign_key" env:"GIT_SYNC_BACKUP_SIGN_KEY"`
	// BackupSignKeyFile 签名密钥文件(TD-7):与 config 权限分离,推荐用
	// secret 挂载(如 K8s Secret 只读文件)。**优先于 BackupSignKey**;
	// 文件读取失败或内容为空 ⇒ fail-closed(拒绝生成/恢复,不静默降级
	// 为未签名)。
	BackupSignKeyFile string `yaml:"backup_sign_key_file" env:"GIT_SYNC_BACKUP_SIGN_KEY_FILE"`
	// BackupProtectedDays 备份保留期锁定(#59):N 天内的备份任何删除
	// 路径(轮转/过期清理)都拒绝并留痕审计 —— 保留期内任何身份不可删。
	// 0 = 不锁定(轮转/清理按原语义)。与 LegalHold(全量冻结)互补:
	// LegalHold 是全停,本项是时间窗。
	BackupProtectedDays int `yaml:"backup_protected_days" env:"GIT_SYNC_BACKUP_PROTECTED_DAYS"`
	// BackupRequireManifest 恢复门 fail-closed(TD-1,#78):开启后清单缺失
	// 直接拒绝恢复 —— 关闭时「删清单再换包」可一次绕过验签+完整性两道闸。
	// 默认 false(存量兼容):升级路径 = 先 BuildBackupManifest 全量生成清单
	// 再开开关;下一破坏性版本默认值翻转。清单存在时无论开关如何都走
	// 签名+哈希闸(开关只管「缺清单」这一态)。
	BackupRequireManifest bool `yaml:"backup_require_manifest" env:"GIT_SYNC_BACKUP_REQUIRE_MANIFEST"`
	// BackupRequireSignedManifest 恢复门签名强化(R1):开启后清单必须带
	// 签名、BackupSignKey 必须配置,且 BackupSignatureDir 必须配置并校验
	// 分离证据 —— 「备份包 + 清单同时被替换」在证据目录未被同步篡改时
	// 由哈希绑定拦下。仅管签名面;缺清单仍由 BackupRequireManifest 决定。
	BackupRequireSignedManifest bool `yaml:"backup_require_signed_manifest" env:"GIT_SYNC_BACKUP_REQUIRE_SIGNED_MANIFEST"`
	// BackupSignatureDir 签名证据目录(与 BackupDir 分离):
	// BuildBackupManifest 写入 backup-manifest.sig.json(清单 SHA256 + 签名块);
	// 空 = 不落分离证据。RequireSignedManifest 开启时本项必须配置。
	BackupSignatureDir string `yaml:"backup_signature_dir" env:"GIT_SYNC_BACKUP_SIGNATURE_DIR"`
	// BackupMetaDir 备份元数据目录(TD-2):清单(backup-manifest.json)与
	// 演练历史(drill-history.jsonl)写到这里,与备份包分离 —— 能写备份目录
	// 的主体不能连带改写/删除完整性证据(配合 BackupSignatureDir 的签名证据,
	// 三层证据异位)。空 = 仍写 BackupDir(存量兼容)。
	// 注意:分离后恢复/校验需要同时提供元数据目录;异地恢复时备份包与
	// 元数据目录必须分别恢复。
	BackupMetaDir string `yaml:"backup_meta_dir" env:"GIT_SYNC_BACKUP_META_DIR"`
	// DrillCron 全局 DR 演练计划(#58):cron 表达式,到点自动演练备份目录
	// 全部 bundle 并落哈希链历史;演练失败进告警链路(outbox dr.drill_failed)。
	// 空 = 不配置全局计划(任务级计划经 UpsertDrillSchedule 管理)。
	// 调度复用 next_fire_at CAS 抢占(#40 同型),多实例单胜者。
	DrillCron string `yaml:"drill_cron" env:"GIT_SYNC_DRILL_CRON"`
	// AutoDiscoverIntervalMinutes 平台自动发现周期(分钟);0=关闭。
	AutoDiscoverIntervalMinutes int `yaml:"auto_discover_interval_minutes" env:"GIT_SYNC_AUTO_DISCOVER_INTERVAL"`
	// AutoDiscoverImport 发现到新仓库时是否自动导入(否则仅报告)。
	AutoDiscoverImport bool `yaml:"auto_discover_import" env:"GIT_SYNC_AUTO_DISCOVER_IMPORT"`
	// PartialClone 部分克隆 filter(blob:none / tree:0),空=全量
	PartialClone   string `yaml:"partial_clone" env:"GIT_SYNC_PARTIAL_CLONE"`
	MaxConcurrent  int    `yaml:"max_concurrent" env:"GIT_SYNC_MAX_CONCURRENT"`
	DefaultTimeout int    `yaml:"default_timeout" env:"GIT_SYNC_DEFAULT_TIMEOUT"`
	RetryCount     int    `yaml:"retry_count" env:"GIT_SYNC_RETRY_COUNT"`
	// PostExecScript 同步结束（成功或失败）后执行的脚本；
	// 注入 GITFERRY_TASK / GITFERRY_RESULT / GITFERRY_RUN_ID / GITFERRY_TRIGGER。
	PostExecScript string `yaml:"post_exec_script" env:"GIT_SYNC_POST_EXEC_SCRIPT"`
	// BackupFormat 冷备形态:bundle(默认,git 语义) | tar(人工取件友好)
	BackupFormat string `yaml:"backup_format" env:"GIT_SYNC_BACKUP_FORMAT"`
	// BackupRemotes 额外备份远端（GitHub/GitLab 等），同步成功后 push 镜像副本。
	// 与「镜像中心开源发布」区分：此处不改写 module 身份，纯备份。
	BackupRemotes []BackupRemoteConfig `yaml:"backup_remotes"`
	// HistoryRetentionDays 执行历史（webhook 事件 / 同步运行 / 运行步骤）保留天数。
	// 0=不按天清理（默认）。非 0 时由后台周期任务按天清理过期数据。
	//
	// **为什么需要它**：这三张表此前**没有任何清理入口** ⇒ 随运行次数无限增长
	// （现网两个月已有 92 次运行 / 355 条步骤）。
	HistoryRetentionDays int `yaml:"history_retention_days" env:"GIT_SYNC_HISTORY_RETENTION_DAYS"`
	// DurableQueue 持久化执行队列(execution_jobs,P2 分布式地基):
	// true=触发先入队,由派发器按 lease 认领执行——实例崩溃/K8s 驱逐后
	// 任务可被其它实例接管;重复触发自动合并不重复发布,且执行中到达的
	// 触发以代次承接、收尾后补跑(#36)——合并不丢触发;
	// false(默认)=直接执行(旧行为,零变化)。
	DurableQueue bool `yaml:"durable_queue" env:"GIT_SYNC_DURABLE_QUEUE"`
	// ReconcileIntervalHours 周期对账间隔(小时):>0 启用——按周期对全部
	// 启用任务做跨平台一致性对账(ReconcileTask),drift/分支缺失落
	// reconcile_results 并写 outbox 事件(reconcile.drift);0=关闭(默认)。
	ReconcileIntervalHours int `yaml:"reconcile_interval_hours" env:"GIT_SYNC_RECONCILE_INTERVAL_HOURS"`
	// MaxWorkdirMB 单任务工作目录(克隆+LFS 对象)磁盘配额,0=不限制。
	// 超限即中止本次执行并清理工作区(reclaim 磁盘),下次执行全量重克隆。
	// 大仓库/多任务共享 temp 目录时的宿主机保护(P2 资源限制)。
	MaxWorkdirMB int `yaml:"max_workdir_mb" env:"GIT_SYNC_MAX_WORKDIR_MB"`
	// CloneCacheDir 同源共享克隆缓存目录(P2 Clone Cache):空=关闭(默认,零行为变化)。
	// 配置后,指向同一源仓库的首次克隆会先种一棵共享仓(no-checkout 全量),
	// 之后每个 workdir 经 objects/info/alternates 借用其对象库——同源 N 任务
	// 网络从 N×全量降到 1×全量+N×增量,磁盘从 N×仓库体降到 1×共享+N×元数据;
	// 每次克隆前对共享仓做一次增量 fetch 保鲜。**仅 native 后端**(gogit 不支持
	// reference clone,配置了会在 NewExecutor fail-fast)。
	// 生命周期:共享仓是 per-instance 本地目录(勿多实例共享同一路径);手动删除
	// 共享仓不会打死存量 workdir——下轮执行检出 alternates 悬空即清工作区全量
	// 重克隆(并重建缓存)。不参与 max_workdir_mb 配额(配额只量单任务工作区)。
	CloneCacheDir string `yaml:"clone_cache_dir" env:"GIT_SYNC_CLONE_CACHE_DIR"`
	// CloneCacheMaxMB 共享缓存总量上限(MiB),<=0=不限制(默认)。
	// 超限即按 mtime 淘汰最旧条目(LRU 近似;刚种入/刚复用的永不删,
	// 单条超限保留并告警防抖)。被淘汰条目被存量 workdir 引用时,
	// 下轮执行由 alternates 悬空自愈重建(与手动删缓存同轨)。
	CloneCacheMaxMB int `yaml:"clone_cache_max_mb" env:"GIT_SYNC_CLONE_CACHE_MAX_MB"`
	// ExecuteJobs 本实例是否执行队列任务:nil/true=入队+派发执行(API/Worker 合一);
	// false=只入队不执行(纯 API/调度实例,配合独立 Worker 进程)。
	// 仅 DurableQueue=true 时有意义。
	//
	// **noinit 不可省略**:envconfig 默认会把未设置的指针字段物化成
	// 零值指针(false)——那样 YAML 里不写 execute_jobs 也会被当成显式
	// false,既改变默认行为,也让「显式配置」无法与「未配置」区分(#42)。
	ExecuteJobs *bool `yaml:"execute_jobs" env:"GIT_SYNC_EXECUTE_JOBS"`
	// MirrorLockFailClosed 镜像跨实例锁的 Redis 异常策略:
	// false(默认,单实例友好)= 获取锁遇非竞争类错误(Redis 抖动)时降级为
	// 仅进程内互斥,不阻断镜像任务(可用性优先,接受双实例短暂并发窗口);
	// true(多实例推荐)= 直接拒绝执行 —— 无法证明互斥成立时**不许进入
	// 互斥区**(fail-closed),宁可镜像任务失败重试,不可两个实例同时发布。
	MirrorLockFailClosed bool `yaml:"mirror_lock_fail_closed" env:"GIT_SYNC_MIRROR_LOCK_FAIL_CLOSED"`
}

// BackupRemoteConfig 备份远端（git push）。
type BackupRemoteConfig struct {
	// Name 远端名（日志用）
	Name string `yaml:"name" json:"name"`
	// URL git 远端地址（https/ssh）；支持 {owner}/{repo} 占位由任务推导
	URL string `yaml:"url" json:"url"`
	// Token 注入用；也可走 GIT_SYNC_TOKEN_<NAME>
	Token string `yaml:"token,omitempty" json:"token,omitempty"`
	// Force 是否允许 force（仍受任务 force_push_policy 约束）
	Force bool `yaml:"force" json:"force"`
	// Enabled 默认 true
	Enabled *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
}

type WebhookConfig struct {
	RateLimit   int `yaml:"rate_limit" env:"GIT_SYNC_WEBHOOK_RATE_LIMIT"`
	MaxBodySize int `yaml:"max_body_size" env:"GIT_SYNC_WEBHOOK_MAX_BODY_SIZE"`
}

type LogConfig struct {
	Level  string `yaml:"level" env:"GIT_SYNC_LOG_LEVEL"`
	Format string `yaml:"format" env:"GIT_SYNC_LOG_FORMAT"`
}

// LoadConfig 从指定路径加载配置文件。
// path 参数由调用方控制（通常是启动参数或环境变量），不存在用户注入风险。
//
// 解码与 tag 接线统一走 oekit/core/config（YAML → ApplyEnv → 默认值/校验）；
// 再 ApplyEnvOverlay 实现 12-factor 的「环境变量覆盖 YAML」（含显式零值）。
func LoadConfig(path string) (*Config, error) {
	var cfg Config
	if err := config.LoadFile(path, &cfg); err != nil {
		return nil, err
	}
	if err := config.ApplyEnvOverlay(&cfg); err != nil {
		return nil, errors.Wrap(err, "processing environment variables")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Validate 校验配置并填充默认值。
// 注意：环境变量覆盖发生在 Validate 之前，因此此处的默认值逻辑仅在
// YAML 和环境变量均未提供对应字段时才生效。
func (c *Config) Validate() error {
	if c.Server.Host == "" {
		c.Server.Host = DefaultHost
	}
	if c.Server.Port <= 0 || c.Server.Port > 65535 {
		c.Server.Port = DefaultPort
	}
	if c.Database.Driver == "" {
		return errors.New("database driver is required")
	}
	if c.Database.DSN == "" {
		return errors.New("database dsn is required")
	}
	if c.Database.Driver != DriverMySQL && c.Database.Driver != DriverSQLite {
		return errors.New(fmt.Sprintf("unsupported database driver: %s", c.Database.Driver))
	}
	if c.Database.MaxIdleConns <= 0 {
		c.Database.MaxIdleConns = DefaultMaxIdleConns
	}
	if c.Database.MaxOpenConns <= 0 {
		c.Database.MaxOpenConns = DefaultMaxOpenConns
	}
	if c.Database.ConnMaxLifeSec <= 0 {
		c.Database.ConnMaxLifeSec = DefaultConnMaxLifeSec
	}
	if c.Database.ConnMaxIdleSec <= 0 {
		c.Database.ConnMaxIdleSec = DefaultConnMaxIdleSec
	}
	if c.Git.TempDir == "" {
		c.Git.TempDir = DefaultTempDir
	}
	if c.Sync.MaxConcurrent <= 0 {
		c.Sync.MaxConcurrent = DefaultMaxConcurrent
	}
	if c.Sync.DefaultTimeout <= 0 {
		c.Sync.DefaultTimeout = DefaultTimeout
	}
	if c.Sync.RetryCount <= 0 {
		c.Sync.RetryCount = DefaultRetryCount
	}
	// clone_cache_dir 必须绝对路径:相对路径随进程 cwd 漂移(重启后缓存
	// "凭空消失"重新种一遍),~/ 波浪号不被展开(实测会字面量建出 ~ 目录)。
	// IsAbs 同时挡住这两种形态;空=关闭放行。
	if c.Sync.CloneCacheDir != "" && !filepath.IsAbs(c.Sync.CloneCacheDir) {
		return errors.New(fmt.Sprintf("sync.clone_cache_dir must be an absolute path (got %q; ~ is not expanded)", c.Sync.CloneCacheDir))
	}
	switch strings.ToLower(c.Sync.BackupFormat) {
	case "", "bundle", "tar":
	default:
		return errors.New(fmt.Sprintf("unsupported sync.backup_format %q (bundle|tar)", c.Sync.BackupFormat))
	}
	if c.Webhook.RateLimit <= 0 {
		c.Webhook.RateLimit = DefaultWebhookRateLimit
	}
	if c.Webhook.MaxBodySize <= 0 {
		c.Webhook.MaxBodySize = DefaultMaxBodySize
	}
	// Redis 超时默认值:0 意味着无限阻塞,生产环境必须有超时
	if c.Redis.Addr != "" {
		if c.Redis.DialTimeoutSec <= 0 {
			c.Redis.DialTimeoutSec = DefaultRedisDialTimeout
		}
		if c.Redis.ReadTimeoutSec <= 0 {
			c.Redis.ReadTimeoutSec = DefaultRedisReadTimeout
		}
		if c.Redis.WriteTimeoutSec <= 0 {
			c.Redis.WriteTimeoutSec = DefaultRedisWriteTimeout
		}
	}
	// 数值上限:防止配置错误导致资源耗尽
	if c.Sync.MaxConcurrent > MaxConcurrent {
		c.Sync.MaxConcurrent = MaxConcurrent
	}
	if c.Database.MaxOpenConns > MaxDBOpenConns {
		c.Database.MaxOpenConns = MaxDBOpenConns
	}
	if c.Webhook.MaxBodySize > MaxWebhookBodySize {
		c.Webhook.MaxBodySize = MaxWebhookBodySize
	}
	if c.Webhook.RateLimit > MaxWebhookRateLimit {
		c.Webhook.RateLimit = MaxWebhookRateLimit
	}
	// 部署模式一致性:配置错误必须在启动时拒绝,而不是运行期以
	// 「偶发双执行/双发布」表现(#42)。
	return c.ValidateDeploymentMode()
}

// DeploymentMode 返回生效的部署模式(空 = standalone)。
func (c *Config) DeploymentMode() string {
	if c == nil || c.Mode == "" {
		return DeployModeStandalone
	}
	return c.Mode
}

// ValidateDeploymentMode 校验部署模式与其硬约束(#42)。
//
// 关键原则:
//   - 零配置兼容:mode 缺省 = standalone,不改变现有行为;
//   - 显式声明 distributed/worker 后**不再降级** —— 缺 MySQL、缺队列、
//     缺 Redis 或 fail-closed 关闭都直接拒绝启动,错误信息明确指出缺哪一项
//     以及为什么(多副本下这些开关是「不双执行/不双发布」的前提);
//   - execute_jobs 只在 durable_queue=true 时有意义,显式设置却未开队列
//     ⇒ 配置误导,拒绝启动。
func (c *Config) ValidateDeploymentMode() error {
	if c == nil {
		return nil
	}
	mode := c.Mode
	if mode == "" {
		mode = DeployModeStandalone
	}
	// 角色开关与队列模式必须一致(否则 execute_jobs 是静默 no-op,
	// 运维以为限制了执行者,实际每个实例都在派发)。
	if !c.Sync.DurableQueue && c.Sync.ExecuteJobs != nil {
		return errors.New("invalid deployment config: sync.execute_jobs is only meaningful when sync.durable_queue=true (currently durable_queue=false, so execute_jobs is a no-op and misleads operators)")
	}

	switch mode {
	case DeployModeStandalone:
		return nil
	case DeployModeDistributed:
		var missing []string
		if c.Database.Driver != DriverMySQL {
			missing = append(missing, fmt.Sprintf("database.driver must be mysql (got %q; shared SQLite cannot provide cross-replica locking/queue semantics)", c.Database.Driver))
		}
		if !c.Sync.DurableQueue {
			missing = append(missing, "sync.durable_queue=true is required (multiple replicas must dedupe/lease through the shared queue)")
		}
		if c.Redis.Addr == "" {
			missing = append(missing, "redis.addr is required (cross-instance execution/mirror locks need a shared Redis)")
		}
		if !c.Sync.MirrorLockFailClosed {
			missing = append(missing, "sync.mirror_lock_fail_closed=true is required (when lock mutual exclusion cannot be proven, replicas must refuse to enter the mirror critical section)")
		}
		if len(missing) > 0 {
			return errors.New("invalid deployment config for mode=distributed: " + strings.Join(missing, "; "))
		}
		return nil
	case DeployModeWorker:
		var missing []string
		if !c.Sync.DurableQueue {
			missing = append(missing, "sync.durable_queue=true is required (worker role only consumes the durable queue)")
		}
		if c.Sync.ExecuteJobs != nil && !*c.Sync.ExecuteJobs {
			missing = append(missing, "sync.execute_jobs must not be false in mode=worker (otherwise the worker executes nothing)")
		}
		if len(missing) > 0 {
			return errors.New("invalid deployment config for mode=worker: " + strings.Join(missing, "; "))
		}
		return nil
	default:
		return errors.New(fmt.Sprintf("invalid deployment config: unknown mode %q (supported: %s, %s, %s)",
			c.Mode, DeployModeStandalone, DeployModeDistributed, DeployModeWorker))
	}
}
