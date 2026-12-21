package service

import (
	"context"
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	"gorm.io/gorm"
)

// newPolicyEngineService 造带策略引擎的轻量服务。
func newPolicyEngineService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	t.Setenv("ENCRYPTION_KEY", "0123456789abcdef0123456789abcdef")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.SyncTask{}, &model.SyncRun{}, &model.SyncRunStep{}, &model.Repo{},
		&model.PolicySet{}, &model.PolicyEvaluation{}, &model.OperationLog{}, &model.AuditChainMeta{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	repoDAO, err := repository.NewRepoRepository(db)
	require.NoError(t, err)
	taskSvc := NewTaskService(repository.NewSyncTaskRepository(db), repository.NewSyncRunRepository(db),
		repository.NewSyncRunStepRepository(db), repoDAO)
	opRepo := repository.NewOperationLogRepository(db)

	svc := &Service{
		repos:       NewRepoService(repoDAO, nil, nil),
		tasks:       taskSvc,
		opLogs:      NewOperationLogService(opRepo),
		policySets:  repository.NewPolicySetRepository(db),
		policyEvals: repository.NewPolicyEvaluationRepository(db),
		bgCtx:       context.Background(),
		config:      &model.Config{},
	}
	return svc, db
}

// TestPolicyEngine_ChainDeterminism 继承链解析确定性(#60 验收:全局默认、
// 平台覆盖、任务覆盖三层叠加结果可复现)。
func TestPolicyEngine_ChainDeterminism(t *testing.T) {
	svc, _ := newPolicyEngineService(t)
	ctx := context.Background()

	// 层 1:global deny restore
	v, err := svc.UpsertPolicyScope(ctx, model.PolicyScopeGlobal,
		[]model.PolicyRule{{Action: "restore", Effect: model.PolicyDecisionDeny, Reason: "全局冻结"}}, "op")
	require.NoError(t, err)
	assert.Equal(t, 1, v)

	// 层 2:platform:github allow restore(覆盖全局)
	_, err = svc.UpsertPolicyScope(ctx, model.ScopeForPlatform("github"),
		[]model.PolicyRule{{Action: "restore", Effect: model.PolicyDecisionAllow, Reason: "github 已解锁"}}, "op")
	require.NoError(t, err)

	// 层 3:task:prod deny restore(最具体,终局)
	_, err = svc.UpsertPolicyScope(ctx, model.ScopeForTask("prod-repo"),
		[]model.PolicyRule{{Action: "restore", Effect: model.PolicyDecisionDeny, Reason: "prod 保护"}}, "op")
	require.NoError(t, err)

	subj := PolicySubject{Domain: model.PolicyDomainRestore, Action: "restore",
		TaskKey: "prod-repo", PlatformKey: "github", Operator: "tester"}

	// 三层齐备:task 层终局 deny,可复现(跑三遍同一结果)
	for i := 0; i < 3; i++ {
		res, err := svc.EvaluatePolicy(ctx, subj)
		require.NoError(t, err)
		assert.Equal(t, model.PolicyDecisionDeny, res.Decision)
		assert.Contains(t, res.Reason, "task:prod-repo@v1")
		assert.Contains(t, res.Reason, "prod 保护")
	}

	// 删任务层 → 平台层终局 allow
	require.NoError(t, svc.DeletePolicyScope(ctx, model.ScopeForTask("prod-repo"), "op"))
	res, err := svc.EvaluatePolicy(ctx, subj)
	require.NoError(t, err)
	assert.Equal(t, model.PolicyDecisionAllow, res.Decision)
	assert.Contains(t, res.Reason, "platform:github@v1")

	// 删平台层 → 全局 deny
	require.NoError(t, svc.DeletePolicyScope(ctx, model.ScopeForPlatform("github"), "op"))
	res, err = svc.EvaluatePolicy(ctx, subj)
	require.NoError(t, err)
	assert.Equal(t, model.PolicyDecisionDeny, res.Decision)
	assert.Contains(t, res.Reason, "global@v1")
}

// TestPolicyEngine_ExactOverWildcard 层内 exact 优先于通配(确定性)。
func TestPolicyEngine_ExactOverWildcard(t *testing.T) {
	svc, _ := newPolicyEngineService(t)
	ctx := context.Background()
	_, err := svc.UpsertPolicyScope(ctx, model.PolicyScopeGlobal, []model.PolicyRule{
		{Action: model.PolicyActionWildcard, Effect: model.PolicyDecisionDeny, Reason: "默认全关"},
		{Action: "publish", Effect: model.PolicyDecisionAllow, Reason: "发布白名单"},
	}, "op")
	require.NoError(t, err)

	res, err := svc.EvaluatePolicy(ctx, PolicySubject{Domain: model.PolicyDomainPublish, Action: "publish"})
	require.NoError(t, err)
	assert.Equal(t, model.PolicyDecisionAllow, res.Decision, "exact 必须优先于通配")

	res, err = svc.EvaluatePolicy(ctx, PolicySubject{Domain: model.PolicyDomainSync, Action: "run"})
	require.NoError(t, err)
	assert.Equal(t, model.PolicyDecisionDeny, res.Decision, "无 exact 命中回落通配")
}

// TestPolicyEngine_DefaultAllowAndDisabled 无策略 = 默认放行(存量用户
// 零影响);停用层跳过解析。
func TestPolicyEngine_DefaultAllowAndDisabled(t *testing.T) {
	svc, db := newPolicyEngineService(t)
	ctx := context.Background()

	res, err := svc.EvaluatePolicy(ctx, PolicySubject{Domain: model.PolicyDomainSync, Action: "run", TaskKey: "any"})
	require.NoError(t, err)
	assert.Equal(t, model.PolicyDecisionAllow, res.Decision)

	// 停用的 task 层不参与判定(全局 deny 兜底生效)
	_, err = svc.UpsertPolicyScope(ctx, model.ScopeForTask("t1"),
		[]model.PolicyRule{{Action: model.PolicyActionWildcard, Effect: model.PolicyDecisionAllow}}, "op")
	require.NoError(t, err)
	_, err = svc.UpsertPolicyScope(ctx, model.PolicyScopeGlobal,
		[]model.PolicyRule{{Action: model.PolicyActionWildcard, Effect: model.PolicyDecisionDeny}}, "op")
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.PolicySet{}).Where("scope = ?", "task:t1").
		Update("enabled", false).Error)

	res, err = svc.EvaluatePolicy(ctx, PolicySubject{Domain: model.PolicyDomainSync, Action: "run", TaskKey: "t1"})
	require.NoError(t, err)
	assert.Equal(t, model.PolicyDecisionDeny, res.Decision, "停用层必须被跳过")
}

// TestPolicyEngine_RequireApprovalAndAudit require_approval 三态 + 评估
// 留痕(审计可回放:决策/理由/策略版本链)。
func TestPolicyEngine_RequireApprovalAndAudit(t *testing.T) {
	svc, _ := newPolicyEngineService(t)
	ctx := context.Background()
	_, err := svc.UpsertPolicyScope(ctx, model.PolicyScopeGlobal,
		[]model.PolicyRule{{Action: "force_push", Effect: model.PolicyDecisionRequireApproval, Reason: "覆盖历史需审批"}}, "op")
	require.NoError(t, err)

	// EnforcePolicy:allow → nil;require_approval → 哨兵错误
	_, err = svc.EnforcePolicy(ctx, PolicySubject{Domain: model.PolicyDomainSync, Action: "force_push", TaskKey: "t"})
	require.ErrorIs(t, err, ErrPolicyApprovalRequired)
	_, err = svc.EnforcePolicy(ctx, PolicySubject{Domain: model.PolicyDomainPublish, Action: "publish"})
	require.NoError(t, err, "未命中规则默认放行")

	// 评估留痕:三域同格式落库,含版本链
	evs, err := svc.ListPolicyEvaluations(ctx, "", "", 100)
	require.NoError(t, err)
	require.Len(t, evs, 2)
	byDecision := map[string]model.PolicyEvaluation{}
	for _, ev := range evs {
		byDecision[ev.Decision] = ev
	}
	ra, ok := byDecision[model.PolicyDecisionRequireApproval]
	require.True(t, ok)
	assert.Equal(t, "sync", ra.Domain)
	assert.Contains(t, ra.ChainJSON, `"scope":"global"`)
	assert.Contains(t, ra.ChainJSON, `"version":1`)
	assert.Contains(t, ra.Reason, "覆盖历史需审批")
	_, ok = byDecision[model.PolicyDecisionAllow]
	assert.True(t, ok, "放行同样留痕(可回放)")
}

// TestPolicyEngine_VersionIncrement version 单调递增(评估留痕按版本回放)。
func TestPolicyEngine_VersionIncrement(t *testing.T) {
	svc, _ := newPolicyEngineService(t)
	ctx := context.Background()
	rules := []model.PolicyRule{{Action: "run", Effect: model.PolicyDecisionAllow}}
	v1, err := svc.UpsertPolicyScope(ctx, model.PolicyScopeGlobal, rules, "op-a")
	require.NoError(t, err)
	rules[0].Effect = model.PolicyDecisionDeny
	v2, err := svc.UpsertPolicyScope(ctx, model.PolicyScopeGlobal, rules, "op-b")
	require.NoError(t, err)
	assert.Equal(t, 1, v1)
	assert.Equal(t, 2, v2)

	res, err := svc.EvaluatePolicy(ctx, PolicySubject{Domain: model.PolicyDomainSync, Action: "run"})
	require.NoError(t, err)
	assert.Equal(t, "global@v2", res.Reason[:len("global@v2")])
}

// TestPolicyEngine_SyncDomainWiring sync 域接线:deny 阻断 RunTaskWithTrigger,
// 评估留痕接线即落库(操作者=触发源)。
func TestPolicyEngine_SyncDomainWiring(t *testing.T) {
	svc := newDeliveryTestService(t, "wired")
	t.Setenv("ENCRYPTION_KEY", "0123456789abcdef0123456789abcdef")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.PolicySet{}, &model.PolicyEvaluation{}, &model.OperationLog{}, &model.AuditChainMeta{}))
	svc.policySets = repository.NewPolicySetRepository(db)
	svc.policyEvals = repository.NewPolicyEvaluationRepository(db)
	ctx := context.Background()

	_, err = svc.UpsertPolicyScope(ctx, model.ScopeForTask("wired"),
		[]model.PolicyRule{{Action: "run", Effect: model.PolicyDecisionDeny, Reason: "维护窗口"}}, "op")
	require.NoError(t, err)

	err = svc.RunTaskWithTrigger(ctx, "wired", model.TriggerManual, nil)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrPolicyDenied), "deny 必须阻断同步触发, got %v", err)

	// 评估留痕已落库(接线即留痕)
	evs, err := svc.policyEvals.ListEvaluations(ctx, model.PolicyDomainSync, model.PolicyDecisionDeny, 10)
	require.NoError(t, err)
	require.Len(t, evs, 1)
	assert.Equal(t, "wired", evs[0].TaskKey)
	assert.Equal(t, model.TriggerManual, evs[0].Operator)
}

// TestPolicyEngine_AsyncDomainWiring RunTaskAsync 同样过闸(#60 补口):
// 手动触发/重试/重建全走本入口,deny 必须在受理层拒绝,且队列模式下
// deny 的触发不得入队。
func TestPolicyEngine_AsyncDomainWiring(t *testing.T) {
	svc := newDeliveryTestService(t, "async-wired")
	t.Setenv("ENCRYPTION_KEY", "0123456789abcdef0123456789abcdef")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.PolicySet{}, &model.PolicyEvaluation{}, &model.OperationLog{},
		&model.ExecutionJob{}, &model.ExecutionTaskState{}, &model.AuditChainMeta{}))
	svc.policySets = repository.NewPolicySetRepository(db)
	svc.policyEvals = repository.NewPolicyEvaluationRepository(db)
	svc.jobs = repository.NewExecutionJobRepository(db)
	svc.config.Sync.DurableQueue = true
	ctx := context.Background()

	_, err = svc.UpsertPolicyScope(ctx, model.ScopeForTask("async-wired"),
		[]model.PolicyRule{{Action: "run", Effect: model.PolicyDecisionDeny, Reason: "冻结"}}, "op")
	require.NoError(t, err)

	err = svc.RunTaskAsync("async-wired", model.TriggerManual, nil)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrPolicyDenied), "deny 必须阻断手动受理, got %v", err)

	// 队列模式下 deny 的触发不得入队
	ids, err := svc.jobs.ListPendingIDs(ctx, 10)
	require.NoError(t, err)
	assert.Empty(t, ids, "被策略拒绝的触发不得进队列")

	// 评估留痕已落库
	evs, err := svc.policyEvals.ListEvaluations(ctx, model.PolicyDomainSync, model.PolicyDecisionDeny, 10)
	require.NoError(t, err)
	require.Len(t, evs, 1)
	assert.Equal(t, model.TriggerManual, evs[0].Operator)
}

// TestPolicyEngine_CorruptRulesFailClosed 规则损坏 → deny(fail-closed)。
func TestPolicyEngine_CorruptRulesFailClosed(t *testing.T) {
	svc, db := newPolicyEngineService(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&model.PolicySet{
		Scope: model.ScopeForTask("bad"), Version: 1, Enabled: true,
		RulesJSON: "{not-json", UpdatedBy: "op",
	}).Error)

	res, err := svc.EvaluatePolicy(ctx, PolicySubject{Domain: model.PolicyDomainRestore, Action: "restore", TaskKey: "bad"})
	require.NoError(t, err)
	assert.Equal(t, model.PolicyDecisionDeny, res.Decision, "规则损坏必须 fail-closed")
	_, err = svc.EnforcePolicy(ctx, PolicySubject{Domain: model.PolicyDomainRestore, Action: "restore", TaskKey: "bad"})
	require.ErrorIs(t, err, ErrPolicyDenied)
}

// TestPolicyEngine_InvalidScopeAndRules 写入口校验。
func TestPolicyEngine_InvalidScopeAndRules(t *testing.T) {
	svc, _ := newPolicyEngineService(t)
	ctx := context.Background()
	_, err := svc.UpsertPolicyScope(ctx, "evil", nil, "op")
	require.Error(t, err, "非法 scope 拒绝")
	_, err = svc.UpsertPolicyScope(ctx, model.PolicyScopeGlobal,
		[]model.PolicyRule{{Action: "run", Effect: "maybe"}}, "op")
	require.Error(t, err, "非法 effect 拒绝")
	_, err = svc.UpsertPolicyScope(ctx, model.PolicyScopeGlobal,
		[]model.PolicyRule{{Action: "", Effect: model.PolicyDecisionAllow}}, "op")
	require.Error(t, err, "空 action 拒绝")
}
