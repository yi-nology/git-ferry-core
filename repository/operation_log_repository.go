package repository

import (
	"context"
	"github.com/oekit/pkg/errors"
	"time"

	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OperationLogFilter 审计日志过滤条件。
type OperationLogFilter struct {
	Search    string // LIKE resource / detail
	Action    string // 精确匹配
	Actor     string // 精确匹配
	StartDate string // YYYY-MM-DD（含，按 created_at 起算）
	EndDate   string // YYYY-MM-DD（含，按 created_at 止算）
}

type OperationLogRepository struct {
	base[model.OperationLog, uint]
}

func NewOperationLogRepository(db *gorm.DB) *OperationLogRepository {
	return &OperationLogRepository{base: newBase[model.OperationLog, uint](db)}
}

// Create 写入一条审计日志。
func (d *OperationLogRepository) Create(log *model.OperationLog) error {
	return d.create(context.Background(), log)
}

// CreateChained 事务内续接哈希链并写入。
//
// 「读最新一条 → 算 prev_hash → 插入」是读改写序列:并发写会各自读到
// 同一个链尾,产生两条 prev_hash 相同的分叉,校验时被误报为篡改。
// 这里对最新一条做锁定读(MySQL `SELECT ... FOR UPDATE`),跨实例串行化;
// sqlite 由单写者事务 + 服务层互斥兜底。
func (d *OperationLogRepository) CreateChained(ctx context.Context, entry *model.OperationLog) error {
	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var last model.OperationLog
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Order("id DESC").First(&last).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			entry.PrevHash = ""
		case err != nil:
			return err
		default:
			entry.PrevHash = last.EntryHash
		}
		entry.EntryHash = model.ComputeEntryHash(entry.PrevHash, entry)
		if err := tx.Create(entry).Error; err != nil {
			return err
		}
		// 链尾锚同事务更新(P2):保留期清理删链头/删光行后,
		// VerifyAuditChain 凭锚区分「裁剪」与「截断篡改」。
		return tx.Where("id = 1").Assign(model.AuditChainMeta{ID: 1, AnchorHash: entry.EntryHash, UpdatedAt: time.Now()}).
			FirstOrCreate(&model.AuditChainMeta{ID: 1}).Error
	})
}

// Latest 返回最新一条审计(用于哈希链续接);无记录时返回 nil,nil。
func (d *OperationLogRepository) Latest() (*model.OperationLog, error) {
	var log model.OperationLog
	err := d.db.Order("id DESC").First(&log).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &log, nil
}

// ListAscending 按 id 升序返回全部审计(哈希链校验用)。
func (d *OperationLogRepository) ListAscending() ([]*model.OperationLog, error) {
	var logs []*model.OperationLog
	err := d.db.Order("id ASC").Find(&logs).Error
	return logs, err
}

// List 按过滤条件分页查询审计日志，返回列表与总数。
func (d *OperationLogRepository) List(page Pagination, filter *OperationLogFilter) ([]*model.OperationLog, int64, error) {
	var logs []*model.OperationLog
	var total int64

	// 非时间谓词(SQL 侧,索引友好)。
	applyNonTime := func(q *gorm.DB) *gorm.DB {
		if filter.Search != "" {
			like := "%" + EscapeLikePattern(filter.Search) + "%"
			q = q.Where("(resource LIKE ? ESCAPE '\\' OR detail LIKE ? ESCAPE '\\')", like, like)
		}
		if filter.Action != "" {
			q = q.Where("action = ?", filter.Action)
		}
		if filter.Actor != "" {
			q = q.Where("actor = ?", filter.Actor)
		}
		return q
	}

	// 无日期窗口:纯 SQL 路径(原样)。
	if filter.StartDate == "" && filter.EndDate == "" {
		query := applyNonTime(d.db.Model(&model.OperationLog{}))
		if err := query.Count(&total).Error; err != nil {
			return nil, 0, err
		}
		if err := query.Offset(page.Offset).Limit(page.Limit).Order("id DESC").Find(&logs).Error; err != nil {
			return nil, 0, err
		}
		return logs, total, nil
	}

	// 带日期窗口:两段式(Go 侧比较)。sqlite 存储=T 分隔本地偏移,SQL 绑
	// UTC 空格格式的字符串比较必然错位(AGENTS.md 硬规矩第 8 条同款坑,
	// MarkStuckFailed 同修法)——UTC runner 的 CI 恒绿、本地 CST 恒红,
	// 生产审计过滤在非 UTC 时区直接查空。日期按本地墙钟日界(用户语义),
	// 比较在 Go 侧用真实时刻,任何时区都确定。
	var start time.Time
	var endExcl time.Time
	if filter.StartDate != "" {
		t, perr := time.ParseInLocation("2006-01-02", filter.StartDate, time.Local)
		if perr != nil {
			return nil, 0, errors.Newf("invalid start_date %q", filter.StartDate)
		}
		start = t
	}
	if filter.EndDate != "" {
		t, perr := time.ParseInLocation("2006-01-02", filter.EndDate, time.Local)
		if perr != nil {
			return nil, 0, errors.Newf("invalid end_date %q", filter.EndDate)
		}
		endExcl = t.AddDate(0, 0, 1) // 「次日 0 点前」开区间(末秒不漏)
	}

	var candidates []struct {
		ID        uint
		CreatedAt time.Time
	}
	if err := applyNonTime(d.db.Model(&model.OperationLog{})).
		Select("id, created_at").Order("id DESC").Find(&candidates).Error; err != nil {
		return nil, 0, err
	}
	var ids []uint
	for _, c := range candidates {
		// 零值边界:只给 StartDate ⇒ 无上界;只给 EndDate ⇒ 无下界
		// (零值 time 当界会把整个窗口滤空——stats 只传单边界的场景)。
		if !start.IsZero() && c.CreatedAt.Before(start) {
			continue
		}
		if !endExcl.IsZero() && !c.CreatedAt.Before(endExcl) {
			continue
		}
		ids = append(ids, c.ID)
	}
	total = int64(len(ids))

	// 分页:filtered ids 已按 id DESC,取当页窗口的 ID 再取行。
	if page.Offset < len(ids) {
		end := page.Offset + page.Limit
		if end > len(ids) {
			end = len(ids)
		}
		pageIDs := ids[page.Offset:end]
		if err := d.db.Where("id IN ?", pageIDs).Order("id DESC").Find(&logs).Error; err != nil {
			return nil, 0, err
		}
	}
	return logs, total, nil
}

// CountSince 统计 created_at >= t 的记录数(绑 UTC:写侧存 UTC,同口径)。
func (d *OperationLogRepository) CountSince(t time.Time) (int64, error) {
	var count int64
	err := d.db.Model(&model.OperationLog{}).Where("created_at >= ?", model.TruncateDBTime(t)).Count(&count).Error
	return count, err
}

// CountAll 统计全部审计日志数。
func (d *OperationLogRepository) CountAll() (int64, error) {
	var count int64
	err := d.db.Model(&model.OperationLog{}).Count(&count).Error
	return count, err
}

// StatsResult 审计日志统计结果。
type StatsResult struct {
	Today int64
	Week  int64
	Total int64
}

// StatsOnce 一次查询返回今日、近 7 天、总操作数(替代三次串行 COUNT)。
func (d *OperationLogRepository) StatsOnce(startOfToday time.Time) (*StatsResult, error) {
	var r StatsResult
	weekStart := startOfToday.AddDate(0, 0, -6)
	// 绑 UTC(与写侧 TruncateDBTime 同口径):本地界直接绑定会整体偏移时区。
	today := model.TruncateDBTime(startOfToday)
	week := model.TruncateDBTime(weekStart)
	err := d.db.Model(&model.OperationLog{}).
		Select(
			"COUNT(*) AS total",
			"SUM(CASE WHEN created_at >= ? THEN 1 ELSE 0 END) AS today",
			"SUM(CASE WHEN created_at >= ? THEN 1 ELSE 0 END) AS week",
			today, week,
		).
		Scan(&r).Error
	return &r, err
}

// CleanupOlderThan 审计保留期清理(R5-1):created_at 比较走 Go 侧
// (sqlite T 分隔本地偏移存储,SQL 绑定字符串比较必然错位——同 List 的坑);
// 候选走 created_at 覆盖索引,删除按主键分批。
func (d *OperationLogRepository) CleanupOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	var candidates []struct {
		ID        uint
		CreatedAt time.Time
	}
	if err := d.db.WithContext(ctx).Model(&model.OperationLog{}).
		Select("id, created_at").Find(&candidates).Error; err != nil {
		return 0, err
	}
	var ids []uint
	for _, c := range candidates {
		if c.CreatedAt.Before(cutoff) {
			ids = append(ids, c.ID)
		}
	}
	var total int64
	const batch = 500
	for start := 0; start < len(ids); start += batch {
		end := start + batch
		if end > len(ids) {
			end = len(ids)
		}
		res := d.db.WithContext(ctx).Where("id IN ?", ids[start:end]).Delete(&model.OperationLog{})
		if res.Error != nil {
			return total, res.Error
		}
		total += res.RowsAffected
	}
	return total, nil
}

// ChainAnchor 返回链尾锚(无锚返回 "")。
func (d *OperationLogRepository) ChainAnchor() (string, error) {
	var meta model.AuditChainMeta
	err := d.db.Where("id = 1").First(&meta).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil
		}
		return "", err
	}
	return meta.AnchorHash, nil
}
