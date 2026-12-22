package model

import (
	"strings"
	"time"

	sdkmodel "github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
	"gorm.io/gorm"
)

// Platform 存储 Git 平台配置
type Platform struct {
	ID          uint   `json:"id" gorm:"primaryKey"`
	Key         string `json:"key" gorm:"uniqueIndex;size:255;not null"`
	Name        string `json:"name" gorm:"size:100;not null"`
	Type        string `json:"type" gorm:"size:50;not null"`     // github, gitlab, gitea, gitee, gitcode, atomgit, tencent_code, custom
	InstanceURL string `json:"instance_url" gorm:"size:255"`     // 实例地址，如 github.com, gitlab.company.com
	APIURL      string `json:"api_url" gorm:"size:255;not null"` // API 地址，如 https://api.github.com
	AccessToken string `json:"-" gorm:"type:text"`               // 访问令牌（加密存储）
	// GitHub App 认证(优先于 PAT):安装级、可轮换、细粒度(借鉴 gickup/ghorg)
	GitHubAppID          int64  `json:"github_app_id" gorm:"default:0"`
	GitHubInstallationID int64  `json:"github_installation_id" gorm:"default:0"`
	GitHubPrivateKey     string `json:"-" gorm:"type:text"`                   // PEM 私钥(加密存储)
	SkipTLSVerify        bool   `json:"skip_tls_verify" gorm:"default:false"` // 跳过 TLS 证书验证
	CACertPath           string `json:"ca_cert_path" gorm:"size:500"`         // 自定义 CA 证书路径
	ProxyURL             string `json:"proxy_url" gorm:"size:255"`            // HTTP 代理地址
	// SSHHostKeyFingerprint SSH 主机公钥指纹钉扎("SHA256:xxx");设置后优先于 known_hosts
	SSHHostKeyFingerprint string `json:"ssh_host_key_fingerprint" gorm:"size:128"`
	// SSHKnownHostsPath 平台级 known_hosts 路径(空=用 ~/.ssh/known_hosts)
	SSHKnownHostsPath string         `json:"ssh_known_hosts_path" gorm:"size:500"`
	IsDefault         bool           `json:"is_default" gorm:"default:false"`      // 是否为默认平台
	Status            string         `json:"status" gorm:"size:20;default:active"` // 状态: active, error
	LastTestAt        *time.Time     `json:"last_test_at"`                         // 最后测试时间
	LastTestResult    string         `json:"last_test_result" gorm:"size:500"`     // 最后测试结果
	RepoCount         int            `json:"repo_count" gorm:"default:0"`          // 关联的仓库数量
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
	DeletedAt         gorm.DeletedAt `json:"-" gorm:"index"`
}

func (Platform) TableName() string {
	return "platforms"
}

// 平台类型常量:SDK 已注册平台直接复用 sdkmodel.Platform 常量(字符串值相同);
// SDK 未注册的扩展类型保留本地定义。
const (
	PlatformTypeGitHub      = string(sdkmodel.PlatformGitHub)      // "github"
	PlatformTypeGitLab      = string(sdkmodel.PlatformGitLab)      // "gitlab"
	PlatformTypeGitea       = string(sdkmodel.PlatformGitea)       // "gitea"
	PlatformTypeGitee       = string(sdkmodel.PlatformGitee)       // "gitee"
	PlatformTypeGitCode     = string(sdkmodel.PlatformGitCode)     // "gitcode"
	PlatformTypeTencentCode = string(sdkmodel.PlatformTencentCode) // "tencent_code"
	// SDK 未注册的扩展类型
	PlatformTypeAtomGit = "atomgit"
	PlatformTypeCustom  = "custom"
)

// PlatformStatus 平台状态常量
const (
	PlatformStatusActive = "active"
	PlatformStatusError  = "error"
)

// ValidPlatformType 检查平台类型是否合法:SDK 已注册平台 + 扩展白名单。
// 替代旧的 ValidPlatformTypes 静态 map,与 SDK 注册表自动同步。
func ValidPlatformType(t string) bool {
	return provider.IsRegistered(sdkmodel.Platform(t)) || extensionPlatforms[t]
}

// extensionPlatforms SDK 未注册但业务支持的扩展平台。
var extensionPlatforms = map[string]bool{
	PlatformTypeAtomGit: true,
	PlatformTypeCustom:  true,
}

// PlatformAPIPaths 各平台的 API 路径(壳层 GetAPIURL 用)。
// SDK 已注册平台的值作为已知默认;扩展平台是唯一数据源。
var PlatformAPIPaths = map[string]string{
	PlatformTypeGitHub:      "/api/v3",
	PlatformTypeGitLab:      "/api/v4",
	PlatformTypeGitea:       "/api/v1",
	PlatformTypeGitee:       "/api/v5",
	PlatformTypeGitCode:     "/api/v5",
	PlatformTypeAtomGit:     "/api/v1",
	PlatformTypeTencentCode: "/api/v3",
}

// PlatformDefaultInstances 各平台的默认实例地址。
var PlatformDefaultInstances = map[string]string{
	PlatformTypeGitHub:      "github.com",
	PlatformTypeGitLab:      "gitlab.com",
	PlatformTypeGitea:       "gitea.com",
	PlatformTypeGitee:       "gitee.com",
	PlatformTypeGitCode:     "gitcode.com",
	PlatformTypeAtomGit:     "atomgit.com",
	PlatformTypeTencentCode: "git.code.tencent.com",
}

// PlatformAPIBaseURLs 已知 SaaS 实例的 API 基址(整域名,而非"主机+路径")。
//
// 这类平台的 REST API 不在"实例域名 + 固定路径"上:
//   - GitHub SaaS 的 API 在 api.github.com。github.com/api/v3 是
//     **GitHub Enterprise** 的路径 —— 按它拼出来的平台必然 404
//     (实测:创建 GitHub 平台时连通性检测直接失败,平台建出来是坏的)。
//   - GitCode 的 API 在 api.gitcode.com/api/v5。
//
// 与 SDK 的 provider.knownHostPlatforms 保持一致(SDK 是实际发请求的那一层,
// 这里只是"建平台时填 api_url"的推导)。
var PlatformAPIBaseURLs = map[string]string{
	"github.com":       "https://api.github.com",
	"gitcode.com":      "https://api.gitcode.com/api/v5",
	"gitee.com":        "https://gitee.com/api/v5",
	"gitea.com":        "https://gitea.com/api/v1",
	"gitlab.com":       "https://gitlab.com/api/v4",
	"atomgit.com":      "https://atomgit.com/api/v1",
	"code.tencent.com": "https://git.code.tencent.com/api/v3",
}

// GetAPIURL 根据实例地址生成 API URL。
// 自建实例(非默认域名)的 URL 由壳层传入 instanceURL 覆盖;
// SDK 的 provider.NewProvider 也能推导已知平台的 URL,但 DB 字段 NOT NULL
// 要求壳层在创建时就提供非空值,因此保留此辅助函数。
func GetAPIURL(platformType, instanceURL string) string {
	instanceURL = strings.TrimSpace(instanceURL)
	if instanceURL == "" {
		instanceURL = PlatformDefaultInstances[platformType]
	}
	// 兼容两种录入口径:裸主机(gitlab.example.com)与带 scheme 的实例地址
	// (https://gitlab.example.com)。后者若不拆 scheme 会拼出
	// "https://https://..." 的坏 API URL;显式 http:// 自建实例保留 scheme。
	scheme := "https://"
	host := instanceURL
	if i := strings.Index(host, "://"); i >= 0 {
		scheme = host[:i+3]
		host = host[i+3:]
	}
	host = strings.TrimSuffix(host, "/")
	// 已知 SaaS 实例:API 基址是另一个主机,不能按"主机+路径"拼。
	if base, ok := PlatformAPIBaseURLs[host]; ok {
		return base
	}
	apiPath := PlatformAPIPaths[platformType]
	if apiPath == "" {
		return ""
	}
	return scheme + host + apiPath
}
