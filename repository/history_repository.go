package repository

import (
	"context"
	"time"

	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
)

// HistoryChannelRepository 历史同步通道。
type HistoryChannelRepository struct {
	base[model.HistoryChannel, uint]
}

// NewHistoryChannelRepository 构造 Repo。
func NewHistoryChannelRepository(db *gorm.DB) *HistoryChannelRepository {
	return &HistoryChannelRepository{base: newBase[model.HistoryChannel, uint](db)}
}

// Create 新建通道。
func (d *HistoryChannelRepository) Create(ch *model.HistoryChannel) error {
	return d.create(context.Background(), ch)
}

// Update 更新通道(列白名单,不写回主键/审计列)。
func (d *HistoryChannelRepository) Update(ch *model.HistoryChannel) error {
	return d.update(context.Background(), ch)
}

// UpdateLastEntryHash 更新链尾锚点(只动这一列,不动整行)。
func (d *HistoryChannelRepository) UpdateLastEntryHash(id uint, hash string) error {
	return d.db.Model(&model.HistoryChannel{}).Where("id = ?", id).
		Update("last_entry_hash", hash).Error
}

// UpdateLastEntryHashInTx 同 UpdateLastEntryHash,但在调用方事务内执行
// (与 run 入链写入同事务,避免「run 已入链、锚点没更新」)。
func (d *HistoryChannelRepository) UpdateLastEntryHashInTx(tx *gorm.DB, id uint, hash string) error {
	return tx.Model(&model.HistoryChannel{}).Where("id = ?", id).
		Update("last_entry_hash", hash).Error
}

// DB 暴露底层句柄,供跨 Repo 事务使用。
func (d *HistoryChannelRepository) DB() *gorm.DB { return d.db }

// FindAll 分页列出通道。
func (d *HistoryChannelRepository) FindAll(page Pagination) ([]*model.HistoryChannel, int64, error) {
	var channels []*model.HistoryChannel
	total, err := Paginate(d.db.Model(&model.HistoryChannel{}), page, &channels)
	return channels, total, err
}

// FindByID 按 ID 取通道。
func (d *HistoryChannelRepository) FindByID(id uint) (*model.HistoryChannel, error) {
	return d.getByID(context.Background(), id)
}

// Delete 软删通道。
func (d *HistoryChannelRepository) Delete(id uint) error {
	return d.deleteByID(context.Background(), id)
}

// FindByName 按名称取通道(名称唯一)。
func (d *HistoryChannelRepository) FindByName(name string) (*model.HistoryChannel, error) {
	return d.getByCondition(context.Background(), "name = ?", name)
}

// HistoryTargetRepository 历史同步通道的推送目标。
type HistoryTargetRepository struct {
	base[model.HistoryTarget, uint]
}

// NewHistoryTargetRepository 构造 Repo。
func NewHistoryTargetRepository(db *gorm.DB) *HistoryTargetRepository {
	return &HistoryTargetRepository{base: newBase[model.HistoryTarget, uint](db)}
}

// Create 新建目标。
func (d *HistoryTargetRepository) Create(t *model.HistoryTarget) error {
	return d.create(context.Background(), t)
}

// Update 更新目标(列白名单,不写回主键/审计列)。
func (d *HistoryTargetRepository) Update(t *model.HistoryTarget) error {
	return d.update(context.Background(), t)
}

// Delete 删除目标。
func (d *HistoryTargetRepository) Delete(id uint) error {
	return d.deleteByID(context.Background(), id)
}

// FindByID 按 ID 取目标。
func (d *HistoryTargetRepository) FindByID(id uint) (*model.HistoryTarget, error) {
	return d.getByID(context.Background(), id)
}

// FindByChannel 列出通道的目标(按 ID 升序 = 推送优先级)。
func (d *HistoryTargetRepository) FindByChannel(channelID uint) ([]*model.HistoryTarget, error) {
	var targets []*model.HistoryTarget
	if err := d.db.Where("channel_id = ?", channelID).
		Order("id ASC").Find(&targets).Error; err != nil {
		return nil, err
	}
	return targets, nil
}

// FindByChannelIDs 批量列出多个通道的目标并按 channel_id 分组。
// 通道列表页原实现逐通道查询(默认 50 通道 = 51 条查询)。
func (d *HistoryTargetRepository) FindByChannelIDs(channelIDs []uint) (map[uint][]*model.HistoryTarget, error) {
	out := make(map[uint][]*model.HistoryTarget, len(channelIDs))
	if len(channelIDs) == 0 {
		return out, nil
	}
	var targets []*model.HistoryTarget
	if err := d.db.Where("channel_id IN ?", channelIDs).
		Order("id ASC").Find(&targets).Error; err != nil {
		return nil, err
	}
	for _, t := range targets {
		out[t.ChannelID] = append(out[t.ChannelID], t)
	}
	return out, nil
}

// HistoryRunRepository 历史同步执行记录。
type HistoryRunRepository struct {
	base[model.HistoryRun, uint]
}

// NewHistoryRunRepository 构造 Repo。
func NewHistoryRunRepository(db *gorm.DB) *HistoryRunRepository {
	return &HistoryRunRepository{base: newBase[model.HistoryRun, uint](db)}
}

// Create 新建执行记录。
func (d *HistoryRunRepository) Create(run *model.HistoryRun) error {
	return d.create(context.Background(), run)
}

// Update 更新执行记录(列白名单,不写回主键/审计列)。
func (d *HistoryRunRepository) Update(run *model.HistoryRun) error {
	return d.update(context.Background(), run)
}

// UpdateInTx 同 Update,但在调用方事务内执行。
func (d *HistoryRunRepository) UpdateInTx(tx *gorm.DB, run *model.HistoryRun) error {
	return d.updateInTx(context.Background(), tx, run)
}

// DB 暴露底层句柄,供跨 Repo 事务使用。
func (d *HistoryRunRepository) DB() *gorm.DB { return d.db }

// MarkStuckFailed 批量把卡住的 pending/running 执行记录置为 failed。
//
// 回归背景(P2,"审计链挂幽灵"):apply/push/rollback 三处 Create 与 finishRun
// 入链之间进程崩溃/SIGKILL ⇒ 状态永远停在 running,链校验对无哈希行只报
// inFlight,审计页永远显示"N 条执行中未入链"。回收成 failed ⇒ 审计能看出
// "这次没跑完"(可人工重试);这些行没有 EntryHash,不参与链,回收不破坏链。
//
// 单条 UPDATE(不逐行读回写,避免搬运 Commits/Files 等大字段)。
// 只回收**超过 olderThan** 的:正在跑的长任务不被误伤。
func (d *HistoryRunRepository) MarkStuckFailed(olderThan time.Duration, reason string) (int64, error) {
	// 时间比较放 Go 侧做,不进 SQL:glebarez/sqlite 存储用 RFC3339+本地偏移
	// (T 分隔),查询参数却绑定成 空格+UTC —— 两种格式 SQL 字符串比较必然
	// 错位。候选行只有 pending/running(状态索引,量小),先小列筛 ID、
	// Go 里比时间、按 ID UPDATE,sqlite/MySQL 语义一致
	// (mirror 的 MarkStuckFailed 同口径)。
	cutoff := time.Now().Add(-olderThan)
	var ids []uint
	if err := d.db.Model(&model.HistoryRun{}).
		Where("status IN ?", []string{model.HistoryRunPending, model.HistoryRunRunning}).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	var runs []*model.HistoryRun
	if err := d.db.Select("id, started_at, created_at").
		Where("id IN ?", ids).Find(&runs).Error; err != nil {
		return 0, err
	}
	var stale []uint
	for _, r := range runs {
		ts := r.CreatedAt
		if r.StartedAt != nil {
			ts = *r.StartedAt
		}
		if ts.Before(cutoff) {
			stale = append(stale, r.ID)
		}
	}
	if len(stale) == 0 {
		return 0, nil
	}
	// 终态守卫(P3):同 mirror —— Pluck 与 UPDATE 之间的正常完成不得被
	// 覆写成 failed(覆盖会连带打断 history 审计链的 entry_hash)。
	res := d.db.Model(&model.HistoryRun{}).
		Where("id IN ? AND status IN ?", stale,
			[]string{model.HistoryRunPending, model.HistoryRunRunning}).
		Updates(map[string]any{
			"status":      model.HistoryRunFailed,
			"error":       reason,
			"finished_at": time.Now(),
		})
	return res.RowsAffected, res.Error
}

// ListPendingProductDirs 返回「还没推送成功」的 apply 记录各自的产物路径。
//
// 产物清理要用它兜底:apply 与 push 是两次独立调用,中间可能隔很久
// (人工流程、值班交接)。只看「目录多旧」就删,会把**还没推送**的产物删掉
// —— 推送必然失败,而且产物不可恢复(重做 apply 也会因为基线变了而得到不同的 head)。
//
// **一条 SQL 搞定**:待推送 = apply 记录,且没有成功的 push 记录指向它。
//
// 旧实现先全表捞 apply 记录(整行都读出来),再捞一次 push 记录,在内存里做差集。
// 而 history_runs 每 apply/push 一次就涨一行,这条查询又挂在
// **每次 apply 与每次 push 的热路径上** —— 于是「待推送产物清单」这条
// 最频繁的查询恰好是全表扫描(实测 1 万行时 EXPLAIN 给出 SCAN history_runs)。
// 现在:一条带 NOT IN 子查询的 SQL + Pluck(只取需要的列)+ 复合索引。
func (d *HistoryRunRepository) ListPendingProductDirs() ([]string, error) {
	// 已推送成功的 apply 记录:有 push 记录指向它且状态为 success。
	pushed := d.db.Model(&model.HistoryRun{}).
		Select("pushed_run_id").
		Where("kind = ? AND status = ? AND pushed_run_id <> 0",
			model.HistoryRunKindPush, model.HistoryRunSuccess)

	var out []string
	if err := d.db.Model(&model.HistoryRun{}).
		Where("kind = ? AND work_repo_path <> ''", model.HistoryRunKindApply).
		Where("id NOT IN (?)", pushed).
		Pluck("work_repo_path", &out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// Delete 删除执行记录(链尾截断的模拟与运维清理用)。
func (d *HistoryRunRepository) Delete(id uint) error {
	return d.db.Delete(&model.HistoryRun{}, id).Error
}

// FindByID 按 ID 取执行记录。
func (d *HistoryRunRepository) FindByID(id uint) (*model.HistoryRun, error) {
	return d.getByID(context.Background(), id)
}

// FindByChannel 分页列出通道的执行记录(新→旧)。
func (d *HistoryRunRepository) FindByChannel(channelID uint, page Pagination) ([]*model.HistoryRun, int64, error) {
	var runs []*model.HistoryRun
	total, err := Paginate(d.db.Model(&model.HistoryRun{}).Where("channel_id = ?", channelID), page, &runs)
	return runs, total, err
}

// FindLatestByChannelKind 取通道最近一次指定类别的执行记录。
//
// push 必须找 kind=apply 的记录:apply 记录才有产物路径(WorkRepoPath),
// push/rollback 记录自己不带产物。
func (d *HistoryRunRepository) FindLatestByChannelKind(channelID uint, kind string) (*model.HistoryRun, error) {
	var run model.HistoryRun
	if err := d.db.Where("channel_id = ? AND kind = ?", channelID, kind).
		Order("id DESC").First(&run).Error; err != nil {
		if oekiterrors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &run, nil
}

// FindLatestByChannel 取通道最近一次执行记录。
// FindLastHashedByChannel 取该通道最近一条**已入链**的执行记录。
//
// 执行中的记录字段还在变,哈希尚未计算 —— 续链时必须跳过它们,
// 否则新记录会把 prev 指向一条没有哈希的记录。
func (d *HistoryRunRepository) FindLastHashedByChannel(channelID uint) (*model.HistoryRun, error) {
	var run model.HistoryRun
	if err := d.db.Where("channel_id = ? AND entry_hash <> ''", channelID).
		Order("id DESC").First(&run).Error; err != nil {
		if oekiterrors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &run, nil
}

// ListByChannelAscending 按 ID 升序列出通道的执行记录(链校验用)。
func (d *HistoryRunRepository) ListByChannelAscending(channelID uint) ([]*model.HistoryRun, error) {
	var runs []*model.HistoryRun
	if err := d.db.Where("channel_id = ?", channelID).
		Order("id ASC").Find(&runs).Error; err != nil {
		return nil, err
	}
	return runs, nil
}

// HistoryOverrideRepository 历史同步的裁决覆盖。
type HistoryOverrideRepository struct {
	base[model.HistoryOverride, uint]
}

// NewHistoryOverrideRepository 构造 Repo。
func NewHistoryOverrideRepository(db *gorm.DB) *HistoryOverrideRepository {
	return &HistoryOverrideRepository{base: newBase[model.HistoryOverride, uint](db)}
}

// Upsert 按 (channel_id, path) 覆盖写入裁决。
//
// 表上 (channel_id, path) 目前只有普通索引,没有唯一约束 ⇒ 不能用
// ON CONFLICT 表达原子 upsert,只能在「查到就按列更新 / 查不到就插入」。
// 更新分支走列白名单,避免整行覆写。
func (d *HistoryOverrideRepository) Upsert(o *model.HistoryOverride) error {
	var existing model.HistoryOverride
	err := d.db.Where("channel_id = ? AND path = ?", o.ChannelID, o.Path).First(&existing).Error
	if err == nil {
		o.ID = existing.ID
		o.CreatedAt = existing.CreatedAt
		return d.update(context.Background(), o)
	}
	if !oekiterrors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return d.create(context.Background(), o)
}

// FindByID 按 ID 取裁决。
func (d *HistoryOverrideRepository) FindByID(id uint) (*model.HistoryOverride, error) {
	return d.getByID(context.Background(), id)
}

// FindByChannel 列出通道的全部裁决。
func (d *HistoryOverrideRepository) FindByChannel(channelID uint) ([]*model.HistoryOverride, error) {
	var list []*model.HistoryOverride
	if err := d.db.Where("channel_id = ?", channelID).Order("id ASC").Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

// FindByPath 取通道对某路径的裁决。
// Delete 删除裁决。
func (d *HistoryOverrideRepository) Delete(id uint) error {
	return d.deleteByID(context.Background(), id)
}
