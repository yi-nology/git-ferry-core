package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"
)

func TestOperationLog_TableName(t *testing.T) {
	l := OperationLog{}
	expected := "operation_logs"

	if l.TableName() != expected {
		t.Errorf("expected table name '%s', got '%s'", expected, l.TableName())
	}
}

func TestOperationLog_Fields(t *testing.T) {
	now := time.Now()
	l := OperationLog{
		ID:           1,
		Actor:        "admin",
		Action:       "create",
		ResourceType: "repo",
		ResourceKey:  "test-repo",
		Resource:     "创建仓库 test-repo",
		Detail:       "详细信息",
		IP:           "192.168.1.1",
		Status:       "success",
		CreatedAt:    now,
	}

	if l.ID != 1 {
		t.Errorf("expected ID 1, got %d", l.ID)
	}

	if l.Actor != "admin" {
		t.Errorf("expected actor 'admin', got '%s'", l.Actor)
	}

	if l.Action != "create" {
		t.Errorf("expected action 'create', got '%s'", l.Action)
	}

	if l.ResourceType != "repo" {
		t.Errorf("expected resource type 'repo', got '%s'", l.ResourceType)
	}

	if l.ResourceKey != "test-repo" {
		t.Errorf("expected resource key 'test-repo', got '%s'", l.ResourceKey)
	}

	if l.Resource != "创建仓库 test-repo" {
		t.Errorf("expected resource '创建仓库 test-repo', got '%s'", l.Resource)
	}

	if l.Detail != "详细信息" {
		t.Errorf("expected detail '详细信息', got '%s'", l.Detail)
	}

	if l.IP != "192.168.1.1" {
		t.Errorf("expected IP '192.168.1.1', got '%s'", l.IP)
	}

	if l.Status != "success" {
		t.Errorf("expected status 'success', got '%s'", l.Status)
	}
}

// TestComputeEntryHash_LegacyCompatibility v16 条件扩展：旧行（三列零值）
// 重算必须与旧算法逐字节一致，新行被额外字段覆盖且可检出篡改。
func TestComputeEntryHash_LegacyCompatibility(t *testing.T) {
	old := &OperationLog{
		Action: "create", ResourceType: "repo", ResourceKey: "r1", Resource: "创建 r1",
		Actor: "admin", IP: "127.0.0.1", Status: "success",
		CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	}
	legacy := func(e *OperationLog) string {
		payload, _ := json.Marshal(map[string]any{
			"action": e.Action, "resource_type": e.ResourceType, "resource_key": e.ResourceKey,
			"resource": e.Resource, "actor": e.Actor, "ip": e.IP, "status": e.Status,
			"detail": e.Detail, "created_at": e.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
		h := sha256.Sum256(payload)
		return hex.EncodeToString(h[:])
	}
	old.EntryHash = legacy(old)

	neo := &OperationLog{
		Action: "login", ResourceType: "user", ResourceKey: "alice", Resource: "登录",
		Actor: "Alice@alice", IP: "10.0.0.1", Status: "success",
		ActorUserID: 7, ActorSource: "session", RequestID: "req-1",
		CreatedAt: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC),
	}
	neo.PrevHash = old.EntryHash
	neo.EntryHash = ComputeEntryHash(old.EntryHash, neo)

	prev := ""
	for _, e := range []*OperationLog{old, neo} {
		if e.PrevHash != prev {
			t.Fatalf("prev mismatch at %s", e.Action)
		}
		if got := ComputeEntryHash(e.PrevHash, e); got != e.EntryHash {
			t.Fatalf("hash mismatch at %s", e.Action)
		}
		prev = e.EntryHash
	}

	neo.ActorUserID = 99
	if ComputeEntryHash(neo.PrevHash, neo) == neo.EntryHash {
		t.Fatal("tampered actor_user_id must change hash")
	}
}
