package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

// OperationLog 记录用户对系统发起的写操作（审计日志）。
// 哈希链:EntryHash = SHA256(PrevHash || payload);篡改任意条目可被 VerifyAuditChain 检出。
type OperationLog struct {
	ID           uint   `json:"id" gorm:"primaryKey"`
	Action       string `json:"action" gorm:"size:32;not null;index"`  // create/update/delete/run/retry/sync
	ResourceType string `json:"resource_type" gorm:"size:32;not null"` // repo/task/rule/platform/event
	ResourceKey  string `json:"resource_key" gorm:"size:255;index"`    // 资源标识（key/name/id）
	Resource     string `json:"resource" gorm:"size:500"`              // 中文摘要，如 "创建仓库 repo-main"
	Actor        string `json:"actor" gorm:"size:128;index"`           // 操作者
	IP           string `json:"ip" gorm:"size:64"`
	Status       string `json:"status" gorm:"size:16;default:success"` // success/failed
	Detail       string `json:"detail" gorm:"type:text"`
	// ActorUserID 稳定人员 id（0=旧数据/无用户行）。
	ActorUserID uint `json:"actor_user_id" gorm:"not null;default:0;index"`
	// ActorSource session|oidc|api_key|env_key|external|legacy。
	ActorSource string `json:"actor_source" gorm:"size:16;not null;default:''"`
	// RequestID 请求链路 id（X-Request-ID）。
	RequestID string `json:"request_id" gorm:"size:64;not null;default:''"`
	// PrevHash 上一条审计的 EntryHash(首条为空)
	PrevHash string `json:"prev_hash" gorm:"size:64;index"`
	// EntryHash 本条哈希链值
	EntryHash string    `json:"entry_hash" gorm:"size:64;index"`
	CreatedAt time.Time `json:"created_at" gorm:"index"`
}

func (OperationLog) TableName() string {
	return TableOperationLogs
}

// ComputeEntryHash 计算审计条目哈希(prev 可为空)。
//
// v16 条件扩展：只有真实身份三列非零/非空时才加入 payload，
// 旧行三列为零值 ⇒ 重算结果与旧算法逐字节一致，历史链仍可验证。
func ComputeEntryHash(prev string, e *OperationLog) string {
	payload := map[string]any{
		"action":        e.Action,
		"resource_type": e.ResourceType,
		"resource_key":  e.ResourceKey,
		"resource":      e.Resource,
		"actor":         e.Actor,
		"ip":            e.IP,
		"status":        e.Status,
		"detail":        e.Detail,
		"created_at":    e.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
	if e.ActorUserID != 0 || e.ActorSource != "" || e.RequestID != "" {
		payload["actor_user_id"] = e.ActorUserID
		payload["actor_source"] = e.ActorSource
		payload["request_id"] = e.RequestID
	}
	raw, _ := json.Marshal(payload)
	h := sha256.Sum256(append([]byte(prev), raw...))
	return hex.EncodeToString(h[:])
}
