package repository

import (
	"context"
	"time"

	"github.com/oekit/pkg/contextx"
	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
)

type WebhookEventRepository struct {
	base[model.WebhookEvent, uint]
}

func NewWebhookEventRepository(db *gorm.DB) *WebhookEventRepository {
	return &WebhookEventRepository{base: newBase[model.WebhookEvent, uint](db)}
}

func (d *WebhookEventRepository) FindByEventID(eventID string) (*model.WebhookEvent, error) {
	return d.getByCondition(context.Background(), "event_id = ?", eventID)
}

func (d *WebhookEventRepository) FindByRepoKey(repoKey string, page Pagination) ([]*model.WebhookEvent, int64, error) {
	var events []*model.WebhookEvent
	// 列表场景不需要原始 payload(可达 10MB),单独的详情路径再取全文
	query := d.db.Omit("payload").Where("repo_key = ?", repoKey)
	total, err := Paginate(query, page, &events)
	return events, total, err
}

func (d *WebhookEventRepository) Create(event *model.WebhookEvent) error {
	return d.create(context.Background(), event)
}

// Update 回写事件(列白名单;高频状态路径请走 UpdateStatus* —— 它们只写
// 状态列,避免 payload 大字段整行回写)。
func (d *WebhookEventRepository) Update(event *model.WebhookEvent) error {
	return d.update(context.Background(), event)
}

// UpdateStatus 仅更新 status 和 processed_at 字段,避免全字段回写(payload 可能很大)。
func (d *WebhookEventRepository) UpdateStatus(id uint, status string, processedAt *time.Time) error {
	return d.db.Model(&model.WebhookEvent{}).Where("id = ?", id).
		Updates(map[string]interface{}{"status": status, "processed_at": processedAt}).Error
}

// UpdateStatusAndError 更新事件状态与失败原因(失败终态)。
func (d *WebhookEventRepository) UpdateStatusAndError(id uint, status string, processedAt *time.Time, reason string) error {
	return d.db.Model(&model.WebhookEvent{}).Where("id = ?", id).
		Updates(map[string]interface{}{"status": status, "processed_at": processedAt, "error_message": reason}).Error
}

func (d *WebhookEventRepository) FindByID(id uint) (*model.WebhookEvent, error) {
	return d.getByID(context.Background(), id)
}

func (d *WebhookEventRepository) FindRecent(repoKey string, page Pagination) ([]*model.WebhookEvent, error) {
	var events []*model.WebhookEvent
	query := d.db.Offset(page.Offset).Limit(page.Limit).Order("id DESC")
	if repoKey != "" {
		query = query.Where("repo_key = ?", repoKey)
	}
	err := query.Find(&events).Error
	return events, err
}

func (d *WebhookEventRepository) CleanupOlderThan(ctx context.Context, olderThan time.Duration) (int64, error) {
	cutoff := time.Now().Add(-olderThan)
	var total int64
	for {
		if ctx.Err() != nil {
			return total, ctx.Err()
		}
		result := d.db.WithContext(ctx).Where("created_at < ?", cutoff).Limit(1000).Delete(&model.WebhookEvent{})
		if result.Error != nil {
			return total, result.Error
		}
		total += result.RowsAffected
		if result.RowsAffected == 0 {
			break
		}
	}
	return total, nil
}

// FindStuckProcessing 找出卡在 processing 的事件。
//
// processing 只在"正在处理"期间存在 ⇒ 进程被 SIGKILL / 崩溃 / goroutine panic
// 时,事件会永远停在这个状态 ⇒ 既不失败也不重试 ⇒ 这次推送的提交静默丢失。
// MarkStuckProcessingFailed 批量把卡在 processing 的事件置为 failed。
// 单条 UPDATE 替代逐行读取整行(payload 可能很大)+ 逐行回写。
func (d *WebhookEventRepository) MarkStuckProcessingFailed(ctx context.Context, olderThan time.Duration, reason string) (int64, error) {
	cutoff := time.Now().Add(-olderThan)
	now := time.Now()
	res := d.db.WithContext(ctx).Model(&model.WebhookEvent{}).
		Where("status = ? AND created_at < ?", model.StatusProcessing, cutoff).
		Updates(map[string]any{
			"status":        model.StatusFailed,
			"processed_at":  now,
			"error_message": reason,
		})
	return res.RowsAffected, res.Error
}

func (d *WebhookEventRepository) CountByRepoKey(repoKey string) (int64, error) {
	var count int64
	err := d.db.Model(&model.WebhookEvent{}).Where("repo_key = ?", repoKey).Count(&count).Error
	return count, err
}

// MaxEventIDByRepo 返回指定仓库已入库 webhook 事件的最大 ID(无事件时为 0)。
func (d *WebhookEventRepository) MaxEventIDByRepo(ctx context.Context, repoKey string) (uint, error) {
	var maxID int64
	err := d.db.WithContext(contextx.OrBackground(ctx)).Model(&model.WebhookEvent{}).
		Where("repo_key = ?", repoKey).
		Select("COALESCE(MAX(id), 0)").
		Scan(&maxID).Error
	if err != nil {
		return 0, err
	}
	if maxID < 0 {
		maxID = 0
	}
	return uint(maxID), nil
}

// ListEventsAfter 按 id 升序返回指定仓库在 afterID 之后入库的事件(最多 limit 条)。
// 供元数据事件补偿扫描按水位游标补齐漏投事件。
func (d *WebhookEventRepository) ListEventsAfter(ctx context.Context, repoKey string, afterID uint, limit int) ([]*model.WebhookEvent, error) {
	if limit <= 0 {
		limit = 200
	}
	var events []*model.WebhookEvent
	err := d.db.WithContext(contextx.OrBackground(ctx)).
		Where("repo_key = ? AND id > ?", repoKey, afterID).
		Order("id ASC").Limit(limit).Find(&events).Error
	return events, err
}
