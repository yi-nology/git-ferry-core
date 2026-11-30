package service

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/logx"

	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/yi-nology/git-ferry-core/model"
)

// ===== 统一策略引擎:评估单源入口(#60) =====
//
// sync / publish / restore 三个域的操作前都走 EvaluatePolicy:
//   - 继承链:global → platform:<key> → task:<key>(enabled 层参与);
//   - 解析确定性:层序 task > platform > global,层内 exact action >
//     "*",首个命中即终 —— 三层叠加结果可复现(验收项);
//   - 全部评估落 policy_evaluations(谁在何时以什么策略版本批准/拒绝,
//     审计可回放);留痕失败不阻塞操作(只告警,留痕面不得反向阻断)。
//
// 与 RBAC 的分工:RBAC(壳层 authz)管「谁能发起这个操作」,策略管
// 「这个操作此刻的条件是否满足」——决策三态与身份无关,不冲突。

// ErrPolicyDenied / ErrPolicyApprovalRequired 策略决策的两个阻断形态。
// 调用方用 errors.Is 判定;require_approval 在无审批链的域以此返回,
// 壳层转人工处置(有审批链的域如 force-push 走既有审批流)。
var (
	ErrPolicyDenied           = oekiterrors.New("operation denied by policy")
	ErrPolicyApprovalRequired = oekiterrors.New("operation requires approval (policy)")
)

// policyEvaluationRetention 评估留痕保留期(量大;审计导出面另有 CSV)。
const policyEvaluationRetention = 7 * 24 * time.Hour

// PolicySubject 评估入参:哪个域的什么动作、落在哪个对象上、谁发起。
type PolicySubject struct {
	Domain      string // sync / publish / restore
	Action      string // 具体动作(如 run/publish/restore)
	TaskKey     string // 任务或仓 key(可空)
	PlatformKey string // 平台 key(可空)
	Operator    string // 触发源/发起者(留痕用)
}

// PolicyEvaluationResult 评估结果(决策 + 理由 + 逐层命中痕迹)。
type PolicyEvaluationResult struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
	// Chain 继承链逐层痕迹(含未命中层,回放可解释)。
	Chain []model.PolicyChainEntry `json:"chain"`
	// TaskKey/PlatformKey/Operator/Action 回传入参(留痕行构造复用)。
	Domain      string `json:"domain"`
	Action      string `json:"action"`
	TaskKey     string `json:"taskKey,omitempty"`
	PlatformKey string `json:"platformKey,omitempty"`
	Operator    string `json:"operator,omitempty"`
}

// EvaluatePolicy 策略评估单源入口(三域同一入口、同一留痕格式 —— 验收项)。
// 决策不经此入口不得产生;评估失败(DB 瞬断)按 fail-closed 拒绝:
// 条件无法证实时不放行操作(与 mirror_lock_fail_closed 同纪律)。
func (s *Service) EvaluatePolicy(ctx context.Context, subj PolicySubject) (*PolicyEvaluationResult, error) {
	res, err := s.evaluatePolicyChain(ctx, subj)
	if err != nil {
		return nil, err
	}
	// 留痕(失败只告警):审计可回放,但不反向阻断主链路。
	s.recordPolicyEvaluation(ctx, subj, res)
	return res, nil
}

// evaluatePolicyChain 装载继承链并解析决策。
func (s *Service) evaluatePolicyChain(ctx context.Context, subj PolicySubject) (*PolicyEvaluationResult, error) {
	res := &PolicyEvaluationResult{
		Domain: subj.Domain, Action: subj.Action,
		TaskKey: subj.TaskKey, PlatformKey: subj.PlatformKey, Operator: subj.Operator,
	}
	if s.policySets == nil {
		res.Decision = model.PolicyDecisionAllow
		res.Reason = "策略引擎未装配,默认放行"
		return res, nil
	}

	// 继承链三层(任务在最上,平台居中,全局兜底)。
	scopes := make([]string, 0, 3)
	if subj.TaskKey != "" {
		scopes = append(scopes, model.ScopeForTask(subj.TaskKey))
	}
	if subj.PlatformKey != "" {
		scopes = append(scopes, model.ScopeForPlatform(subj.PlatformKey))
	}
	scopes = append(scopes, model.PolicyScopeGlobal)

	sets, err := s.policySets.FindByScopes(ctx, scopes)
	if err != nil {
		return nil, oekiterrors.Wrap(err, "load policy chain")
	}
	byScope := make(map[string]*model.PolicySet, len(sets))
	for i := range sets {
		byScope[sets[i].Scope] = &sets[i]
	}

	// 逐层判定:task > platform > global,层内 exact > "*"。
	for _, scope := range scopes {
		entry := model.PolicyChainEntry{Scope: scope}
		ps := byScope[scope]
		if ps == nil {
			res.Chain = append(res.Chain, entry)
			continue
		}
		entry.Version = ps.Version
		if !ps.Enabled {
			res.Chain = append(res.Chain, entry)
			continue
		}
		rules, rerr := ps.Rules()
		if rerr != nil {
			// 规则损坏:fail-closed(比放行安全)。
			entry.Matched = true
			entry.Action = subj.Action
			entry.Effect = model.PolicyDecisionDeny
			res.Chain = append(res.Chain, entry)
			res.Decision = model.PolicyDecisionDeny
			res.Reason = "策略规则损坏(反序列化失败),按 deny 处理"
			return res, nil
		}
		effect, action, hit := resolveRule(rules, subj.Action)
		if !hit {
			res.Chain = append(res.Chain, entry)
			continue
		}
		entry.Matched = true
		entry.Action = action
		entry.Effect = effect
		res.Chain = append(res.Chain, entry)
		res.Decision = effect
		res.Reason = ruleReason(scope, ps.Version, action, effect, rules)
		return res, nil
	}

	res.Decision = model.PolicyDecisionAllow
	res.Reason = "无策略命中,默认放行"
	return res, nil
}

// resolveRule 单层规则解析:exact 命中优先于通配,先声明者优先(确定性)。
func resolveRule(rules []model.PolicyRule, action string) (effect, matchedAction string, hit bool) {
	for _, r := range rules {
		if r.Action == action {
			return r.Effect, r.Action, true
		}
	}
	for _, r := range rules {
		if r.Action == model.PolicyActionWildcard {
			return r.Effect, r.Action, true
		}
	}
	return "", "", false
}

// ruleReason 终局理由(含命中层/版本/规则与该规则声明的理由)。
func ruleReason(scope string, version int, action, effect string, rules []model.PolicyRule) string {
	for _, r := range rules {
		if r.Action == action && r.Effect == effect && r.Reason != "" {
			return scope + "@v" + strconv.Itoa(version) + " " + action + "→" + effect + ": " + r.Reason
		}
	}
	return scope + "@v" + strconv.Itoa(version) + " " + action + "→" + effect
}

// recordPolicyEvaluation 评估留痕(审计可回放)。
func (s *Service) recordPolicyEvaluation(ctx context.Context, subj PolicySubject, res *PolicyEvaluationResult) {
	if s.policyEvals == nil {
		return
	}
	chainJSON, _ := json.Marshal(res.Chain)
	ev := &model.PolicyEvaluation{
		Domain:      subj.Domain,
		Action:      subj.Action,
		TaskKey:     subj.TaskKey,
		PlatformKey: subj.PlatformKey,
		Operator:    subj.Operator,
		Decision:    res.Decision,
		Reason:      res.Reason,
		ChainJSON:   string(chainJSON),
	}
	if err := s.policyEvals.Record(ctx, ev); err != nil {
		logx.Warn("policy: 评估留痕失败(不阻塞操作)", "domain", subj.Domain, "action", subj.Action, "error", err)
	}
}

// EnforcePolicy 评估 + 阻断语义的便捷封装:allow → nil;deny /
// require_approval → 对应哨兵错误(调用方 errors.Is 分型)。
func (s *Service) EnforcePolicy(ctx context.Context, subj PolicySubject) (*PolicyEvaluationResult, error) {
	res, err := s.EvaluatePolicy(ctx, subj)
	if err != nil {
		// 评估自身失败(DB 瞬断):fail-closed,拒绝操作。
		return nil, oekiterrors.Wrap(err, "policy evaluation failed (fail-closed)")
	}
	switch res.Decision {
	case model.PolicyDecisionAllow:
		return res, nil
	case model.PolicyDecisionDeny:
		return res, oekiterrors.Wrap(ErrPolicyDenied, res.Reason)
	default: // require_approval
		return res, oekiterrors.Wrap(ErrPolicyApprovalRequired, res.Reason)
	}
}

// ===== 策略集管理面(scope CRUD + 审计) =====

// UpsertPolicyScope 创建/更新一层策略(version 递增;变更入审计链)。
func (s *Service) UpsertPolicyScope(ctx context.Context, scope string, rules []model.PolicyRule, operator string) (int, error) {
	if !validPolicyScope(scope) {
		return 0, oekiterrors.New("invalid policy scope (global | platform:<key> | task:<key>)")
	}
	p := &model.PolicySet{Scope: scope, Enabled: true, UpdatedBy: operator}
	if err := p.SetRules(rules); err != nil {
		return 0, err
	}
	version, err := s.policySets.UpsertWithVersion(ctx, p)
	if err != nil {
		return 0, err
	}
	// 变更入审计(哈希链);重要变更的审批由壳层 RBAC 把关 API 入口。
	if s.opLogs == nil {
		return version, nil
	}
	_ = s.RecordOperation(ctx, &model.OperationLog{
		Action:       "update",
		ResourceType: "policy",
		ResourceKey:  scope,
		Resource:     "策略更新 " + scope + " → v" + strconv.Itoa(version),
		Actor:        operator,
		Detail:       "version=" + strconv.Itoa(version) + " rules=" + strconv.Itoa(len(rules)),
		CreatedAt:    time.Now(),
	})
	return version, nil
}

// DeletePolicyScope 删除一层策略(继承链回落;变更入审计)。
func (s *Service) DeletePolicyScope(ctx context.Context, scope, operator string) error {
	if err := s.policySets.DeleteByScope(ctx, scope); err != nil {
		return err
	}
	if s.opLogs == nil {
		return nil
	}
	return s.RecordOperation(ctx, &model.OperationLog{
		Action:       "delete",
		ResourceType: "policy",
		ResourceKey:  scope,
		Resource:     "策略删除 " + scope,
		Actor:        operator,
		CreatedAt:    time.Now(),
	})
}

// ListPolicyScopes 全部策略层(管理面)。
func (s *Service) ListPolicyScopes(ctx context.Context) ([]model.PolicySet, error) {
	return s.policySets.List(ctx)
}

// ListPolicyEvaluations 评估留痕审计查询。
func (s *Service) ListPolicyEvaluations(ctx context.Context, domain, decision string, limit int) ([]model.PolicyEvaluation, error) {
	return s.policyEvals.ListEvaluations(ctx, domain, decision, limit)
}

// CleanupPolicyEvaluations 保留期清理(reaper 侧周期调用)。
func (s *Service) CleanupPolicyEvaluations(ctx context.Context) {
	if s.policyEvals == nil {
		return
	}
	if _, err := s.policyEvals.CleanupOlderThan(ctx, policyEvaluationRetention); err != nil {
		logx.Warn("policy: 评估留痕清理失败", "error", err)
	}
}

// validPolicyScope scope 形态校验(写入口)。
func validPolicyScope(scope string) bool {
	switch {
	case scope == model.PolicyScopeGlobal:
		return true
	case strings.HasPrefix(scope, "platform:") && len(scope) > len("platform:"):
		return true
	case strings.HasPrefix(scope, "task:") && len(scope) > len("task:"):
		return true
	default:
		return false
	}
}
