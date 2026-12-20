package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/oekit/logx"

	"github.com/oekit/pkg/errors"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	"github.com/yi-nology/go-git-platform/filter/branchfilter"
)

// WebhookService handles webhook-related operations.
type WebhookService struct {
	ruleRepository  *repository.WebhookRuleRepository
	eventRepository *repository.WebhookEventRepository
	repoRepository  *repository.RepoRepository
}

// NewWebhookService creates a new WebhookService instance.
func NewWebhookService(ruleRepository *repository.WebhookRuleRepository, eventRepository *repository.WebhookEventRepository, repoRepository *repository.RepoRepository) *WebhookService {
	return &WebhookService{
		ruleRepository:  ruleRepository,
		eventRepository: eventRepository,
		repoRepository:  repoRepository,
	}
}

// ListRules returns webhook rules for a repository.
func (ws *WebhookService) ListRules(ctx context.Context, repoKey string) ([]*model.WebhookRule, error) {
	return ws.ruleRepository.FindByRepoKey(repoKey)
}

// GetRule returns a webhook rule by ID.
func (ws *WebhookService) GetRule(ctx context.Context, id uint) (*model.WebhookRule, error) {
	rule, err := ws.ruleRepository.FindByID(id)
	if err != nil {
		return nil, mapNotFound(err, ErrRuleNotFound)
	}
	return rule, nil
}

// 规则默认值。
//
// **默认值在 service 显式赋予,模型不再声明 gorm default**:
// GORM 对带 default 标签的零值字段会用默认值替换 ⇒ 显式的
// enabled=false / min_interval=0 被吞掉 ⇒ "先建一条禁用的规则、配好再启用"
// 会变成"建出来就生效",规则立刻开始触发同步。
const (
	defaultRuleMinInterval = 60
	defaultRuleEnabled     = true
)

// CreateRule creates a new webhook rule.
func (ws *WebhookService) CreateRule(ctx context.Context, req *model.CreateRuleRequest) (*model.WebhookRule, error) {
	projectID := req.ProjectID
	if projectID == 0 {
		projectID = model.DefaultProjectID
	}
	rule := &model.WebhookRule{
		ProjectID:     projectID,
		Name:          req.Name,
		RepoKey:       req.RepoKey,
		EventType:     req.EventType,
		BranchPattern: req.BranchPattern,
		Action:        req.Action,
		MinInterval:   defaultRuleMinInterval,
		Enabled:       defaultRuleEnabled,
		Description:   req.Description,
	}
	// 显式值优先(指针非 nil):enabled=false / min_interval=0 都是有效意图。
	if req.MinInterval != nil {
		rule.MinInterval = *req.MinInterval
	}
	if req.Enabled != nil {
		rule.Enabled = *req.Enabled
	}
	rule.SetTaskKeys(req.TaskKeys)

	if err := ws.ruleRepository.Create(rule); err != nil {
		return nil, err
	}

	return rule, nil
}

// UpdateRule updates an existing webhook rule.
func (ws *WebhookService) UpdateRule(ctx context.Context, req *model.UpdateRuleRequest) (*model.WebhookRule, error) {
	rule, err := ws.ruleRepository.FindByID(req.ID)
	if err != nil {
		return nil, mapNotFound(err, ErrRuleNotFound)
	}

	// **只改请求里带了字段**(指针/非空语义):
	// 局部更新(只带 id+enabled,例如前端在列表里切换启用开关)以前会把
	// branchPattern 清空 ⇒ 规则从"只跟 main"悄悄放宽成"任何分支都触发";
	// 还把 enabled 写成 false ⇒ 规则被静默禁用 ⇒ 之后所有 webhook 都不再触发同步。
	if req.Name != "" {
		rule.Name = req.Name
	}
	if req.EventType != "" {
		rule.EventType = req.EventType
	}
	if req.BranchPattern != nil {
		rule.BranchPattern = *req.BranchPattern
	}
	if req.Action != "" {
		rule.Action = req.Action
	}
	if req.TaskKeys != nil {
		rule.SetTaskKeys(req.TaskKeys)
	}
	if req.MinInterval != nil {
		rule.MinInterval = *req.MinInterval
	}
	if req.Enabled != nil {
		rule.Enabled = *req.Enabled
	}
	if req.Description != nil {
		rule.Description = *req.Description
	}

	var uerr error
	if req.TaskKeys != nil {
		uerr = ws.ruleRepository.Update(rule)
	} else {
		uerr = ws.ruleRepository.UpdateRuleOnly(rule)
	}
	if uerr != nil {
		return nil, uerr
	}

	return rule, nil
}

// DeleteRule deletes a webhook rule by ID.
func (ws *WebhookService) DeleteRule(ctx context.Context, id uint) error {
	return ws.ruleRepository.Delete(id)
}

// ListEvents returns webhook events for a repository.
func (ws *WebhookService) ListEvents(ctx context.Context, repoKey string, offset, limit int) ([]*model.WebhookEvent, int64, error) {
	page := repository.DefaultPagination(offset, limit)
	return ws.eventRepository.FindByRepoKey(repoKey, page)
}

// MarkEventProcessing 查找事件并标记为 processing,返回该事件供后续处理。
func (ws *WebhookService) MarkEventProcessing(ctx context.Context, eventID uint) (*model.WebhookEvent, error) {
	event, err := ws.eventRepository.FindByID(eventID)
	if err != nil {
		return nil, mapNotFound(err, ErrEventNotFound)
	}
	event.Status = model.StatusProcessing
	// targeted UPDATE,避免全字段回写大 payload
	if err := ws.eventRepository.UpdateStatus(event.ID, model.StatusProcessing, nil); err != nil {
		logx.Error("failed to update event status to processing", "eventID", eventID, "error", err)
	}
	return event, nil
}

// MarkEventProcessed 标记事件为 processed(处理完成后调用)。
// 用 targeted UPDATE 仅写 status+processed_at,避免全字段回写大 payload。
func (ws *WebhookService) MarkEventProcessed(event *model.WebhookEvent) error {
	now := time.Now()
	event.ProcessedAt = &now
	event.Status = model.StatusProcessed
	if err := ws.eventRepository.UpdateStatus(event.ID, model.StatusProcessed, &now); err != nil {
		logx.Error("failed to update event status to processed", "eventID", event.ID, "error", err)
		return err
	}
	return nil
}

// MarkEventFailed 标记事件为 failed(触发同步失败时调用)。
//
// 事件必须有失败终态:否则"这次没同步"在事件列表里与成功事件无法区分,
// 运维只能靠猜;而且没有失败对象可供重试。
func (ws *WebhookService) MarkEventFailed(event *model.WebhookEvent, reason string) error {
	now := time.Now()
	event.ProcessedAt = &now
	event.Status = model.StatusFailed
	event.ErrorMessage = reason
	if err := ws.eventRepository.UpdateStatusAndError(event.ID, model.StatusFailed, &now, reason); err != nil {
		logx.Error("failed to update event status to failed", "eventID", event.ID, "error", err)
		return err
	}
	return nil
}

// RecoverStuckEvents 回收卡在 processing 的事件,标成 failed(带原因)。
//
// 进程被 SIGKILL / 崩溃 / goroutine panic 时,事件停在 processing ⇒
// 既没有失败记录(看不出"这次没同步"),也没有 pending 可补 ⇒
// 这次推送的提交**静默丢失**。⇒ 回收成 failed ⇒ 可见、可人工重试
// (壳层已有 POST /api/v1/webhook/event/retry)。
//
// 只回收**超过 olderThan** 的:正在处理中的事件不该被误伤
// (一次大同步可能跑很久)。
func (ws *WebhookService) RecoverStuckEvents(ctx context.Context, olderThan time.Duration) (int64, error) {
	return ws.eventRepository.MarkStuckProcessingFailed(ctx, olderThan,
		"事件处理中断(进程重启或处理超时),已回收,可重试")
}

// FindEventByEventID returns a webhook event by event ID (internal use).
func (ws *WebhookService) FindEventByEventID(eventID string) (*model.WebhookEvent, error) {
	return ws.eventRepository.FindByEventID(eventID)
}

// FindEventByID returns a webhook event by ID (internal use).
func (ws *WebhookService) FindEventByID(id uint) (*model.WebhookEvent, error) {
	ev, err := ws.eventRepository.FindByID(id)
	if err != nil {
		return nil, mapNotFound(err, ErrEventNotFound)
	}
	return ev, nil
}

// ApplyRules applies webhook rules to an event.
//
// **返回聚合错误**:触发同步失败时必须让调用方知道 ——
// 以前失败只进日志,事件照样被标成 processed ⇒ 事件列表里与成功事件无法区分,
// 也没有任何可观测信号说"这次没同步",更没有可自动重试的对象。
//
// minInterval 走 window(TriggerWindow):原子占窗,受理失败 Release 回滚;
// 分布式部署下窗口跨副本共享(每副本独立窗口 = 触发频率 N 倍)。
func (ws *WebhookService) ApplyRules(ctx context.Context, repoKey string, event *model.WebhookEvent, window TriggerWindow, runTaskFn func(ctx context.Context, taskKey, trigger string, webhookEventID *uint) error, webhookEventID *uint) error {
	rules, err := ws.ruleRepository.FindByRepoKey(repoKey)
	if err != nil {
		logx.Error("find rules failed", "repoKey", repoKey, "error", err)
		return err
	}

	// 缓存已编译的 branch filter,避免同一 pattern 重复编译
	filterCache := make(map[string]*branchfilter.BranchFilter)
	// failures 收集触发失败(用于把事件标成 failed 而不是 processed)。
	var failures []string
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}

		if !matchEventType(rule.EventType, event.EventType) {
			continue
		}

		compiled, ok := filterCache[rule.BranchPattern]
		if !ok {
			f, err := branchfilter.New(rule.BranchPattern)
			if err != nil {
				// 非法分支模式:跳过该规则,不拖垮整次匹配
				continue
			}
			compiled = f
			filterCache[rule.BranchPattern] = compiled
		}
		if !compiled.Match(event.Branch) {
			continue
		}

		if rule.Action == model.ActionSync {
			taskKeys := rule.GetTaskKeys()
			for _, taskKey := range taskKeys {
				if taskKey == "" {
					continue
				}
				var acquired bool
				if rule.MinInterval > 0 {
					key := fmt.Sprintf("%s:%s", rule.RepoKey, taskKey)
					if !window.TryAcquire(ctx, key, time.Duration(rule.MinInterval)*time.Second) {
						logx.Warn("skipping due to min interval", "taskKey", taskKey, "minInterval", rule.MinInterval)
						continue
					}
					acquired = true
				}
				if err := runTaskFn(ctx, taskKey, model.TriggerWebhook, webhookEventID); err != nil {
					logx.Error("run task failed", "taskKey", taskKey, "error", err)
					// 触发受理失败回滚窗口:入队失败(DB 抖动/队列未接线)不占
					// 窗口,同窗口内的下一次 webhook 仍可立即重试。
					if acquired {
						window.Release(ctx, fmt.Sprintf("%s:%s", rule.RepoKey, taskKey))
					}
					failures = append(failures, fmt.Sprintf("触发任务 %s 失败:%v", taskKey, err))
					continue
				}
				// 受理成功:窗口保持(TTL 到 MinInterval 自动放行),无需再记。
			}
		}
	}
	if len(failures) > 0 {
		return errors.New(fmt.Sprintf("%d 个任务触发失败:%s", len(failures), strings.Join(failures, "; ")))
	}
	return nil
}

// CreateWebhookEvent creates a new webhook event.
func (ws *WebhookService) CreateWebhookEvent(event *model.WebhookEvent) error {
	return ws.eventRepository.Create(event)
}

// CleanupOldEvents removes webhook events older than the specified duration.
func (ws *WebhookService) CleanupOldEvents(ctx context.Context, maxAge time.Duration) (int64, error) {
	return ws.eventRepository.CleanupOlderThan(ctx, maxAge)
}
