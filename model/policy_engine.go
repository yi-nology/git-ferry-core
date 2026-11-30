package model

import (
	"encoding/json"
	"time"

	oekiterrors "github.com/oekit/pkg/errors"
)

// ===== 统一策略引擎(#60) =====
//
// 此前三者身份各源:任务配置(同步)、PolicySnapshot(mirror 发布内容规则,
// 与操作准入无关)、RBAC(壳层身份)。本文件建立**操作准入**的统一模型:
//
//   - Schema:PolicySet(scope 唯一 + 递增版本 + 规则集 JSON);
//   - 继承链:全局默认 → 平台 → 任务,解析确定性(层序 task > platform >
//     global,层内 exact action > 通配),叠加结果可复现;
//   - 单源入口:sync / publish / restore 操作前统一过 EvaluatePolicy,
//     产出 allow / deny / require_approval 三态与理由;
//   - 审计回放:每次评估落 policy_evaluations(谁在何时以什么策略版本
//     批准/拒绝),PolicySnapshot 的「执行时留痕」思想泛化到操作域。
//
// 边界:RBAC 管身份(谁能调这个 API),策略管操作条件(这个操作此刻
// 能不能发生)——两者不互替、不冲突。

// 决策三态(PolicyEvaluation.Decision)。
const (
	// PolicyDecisionAllow 放行。
	PolicyDecisionAllow = "allow"
	// PolicyDecisionDeny 拒绝(确定性规则,非身份问题)。
	PolicyDecisionDeny = "deny"
	// PolicyDecisionRequireApproval 条件放行:需人工审批后才能执行。
	// 与 deny 的区别:审批通过后同一操作可重放;审批链路由各域的既有
	// 审批设施承接(如 force-push 审批),无审批链的域以
	// ErrPolicyApprovalRequired 形态返回给调用方人工处置。
	PolicyDecisionRequireApproval = "require_approval"
)

// 策略评估的域(PolicySubject.Domain)。
const (
	PolicyDomainSync    = "sync"
	PolicyDomainPublish = "publish"
	PolicyDomainRestore = "restore"
)

// PolicyActionWildcard 通配动作(层内 exact 优先于通配)。
const PolicyActionWildcard = "*"

// PolicyScopeGlobal / ScopeForPlatform / ScopeForTask 继承链三层的
// scope 命名(唯一的事实源,解析器与写入口共用)。
const PolicyScopeGlobal = "global"

// ScopeForPlatform 平台层 scope。
func ScopeForPlatform(platformKey string) string { return "platform:" + platformKey }

// ScopeForTask 任务层 scope。
func ScopeForTask(taskKey string) string { return "task:" + taskKey }

// PolicyRule 一条准入规则:动作 → 效果。
type PolicyRule struct {
	// Action 动作名(如 run/publish/restore/force_push);"*"=该层全部动作。
	Action string `json:"action"`
	// Effect ∈ PolicyDecision* 三态。
	Effect string `json:"effect"`
	// Reason 理由(审计回放展示)。
	Reason string `json:"reason,omitempty"`
}

// PolicySet 一份策略(一个 scope 一个现行版本)。
type PolicySet struct {
	ID uint `json:"id" gorm:"primaryKey"`
	// Scope 策略归属(global / platform:<key> / task:<key>),唯一。
	Scope string `json:"scope" gorm:"size:128;not null;uniqueIndex:uk_policy_sets_scope"`
	// Version 递增版本:每次变更 +1,评估留痕记版本(回放可解释)。
	Version int `json:"version" gorm:"not null;default:1"`
	// Enabled 停用后继承链解析跳过该层。
	Enabled bool `json:"enabled" gorm:"not null;default:true"`
	// RulesJSON 规则集 JSON([]PolicyRule)。
	RulesJSON string `json:"rulesJson" gorm:"type:text"`
	// UpdatedBy 最近变更人(审计)。
	UpdatedBy string    `json:"updatedBy" gorm:"size:64"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (PolicySet) TableName() string { return TablePolicySets }

// Rules 解析规则集(坏 JSON 返回错误——写入口已校验,这里兜底)。
func (p *PolicySet) Rules() ([]PolicyRule, error) {
	if p.RulesJSON == "" {
		return nil, nil
	}
	var rules []PolicyRule
	if err := json.Unmarshal([]byte(p.RulesJSON), &rules); err != nil {
		return nil, oekiterrors.Wrap(err, "policy rules corrupt")
	}
	return rules, nil
}

// SetRules 序列化规则集(写入口校验 effect/action 非空)。
func (p *PolicySet) SetRules(rules []PolicyRule) error {
	for _, r := range rules {
		if r.Action == "" {
			return oekiterrors.New("policy rule action must not be empty")
		}
		switch r.Effect {
		case PolicyDecisionAllow, PolicyDecisionDeny, PolicyDecisionRequireApproval:
		default:
			return oekiterrors.New("policy rule effect must be allow|deny|require_approval")
		}
	}
	b, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	p.RulesJSON = string(b)
	return nil
}

// PolicyChainEntry 继承链逐层命中痕迹(评估留痕,回放可解释)。
type PolicyChainEntry struct {
	Scope   string `json:"scope"`
	Version int    `json:"version"`
	// Action 命中的规则动作(exact 或 "*");未命中为空。
	Action string `json:"action,omitempty"`
	Effect string `json:"effect,omitempty"`
	// Matched 该层是否产生终局/参与判定的命中。
	Matched bool `json:"matched"`
}

// PolicyEvaluation 一次策略评估的留痕(#60:谁在何时以什么策略版本
// 批准/拒绝,审计可回放)。
type PolicyEvaluation struct {
	ID uint `json:"id" gorm:"primaryKey"`
	// Domain ∈ PolicyDomain*;Action 具体动作。
	Domain string `json:"domain" gorm:"size:20;not null;index"`
	Action string `json:"action" gorm:"size:64;not null"`
	// TaskKey/PlatformKey 操作对象(可空:全局操作)。
	TaskKey     string `json:"taskKey" gorm:"size:128;index"`
	PlatformKey string `json:"platformKey" gorm:"size:64"`
	// Operator 发起者(触发源/人工身份;身份鉴权归 RBAC,这里只留痕)。
	Operator string `json:"operator" gorm:"size:128"`
	// Decision ∈ PolicyDecision* 三态。
	Decision string `json:"decision" gorm:"size:20;not null;index"`
	// Reason 终局理由(命中规则的理由或默认放行说明)。
	Reason string `json:"reason" gorm:"type:text"`
	// ChainJSON 继承链逐层命中痕迹([]PolicyChainEntry)。
	ChainJSON string    `json:"chainJson" gorm:"type:text"`
	CreatedAt time.Time `json:"createdAt"`
}

func (PolicyEvaluation) TableName() string { return TablePolicyEvaluations }
