package repository

import (
	"context"
	"time"

	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
)

// MirrorChannelRepository 镜像通道与目标。
type MirrorChannelRepository struct {
	base[model.MirrorChannel, uint]
	targets base[model.MirrorTarget, uint]
}

func NewMirrorChannelRepository(db *gorm.DB) *MirrorChannelRepository {
	return &MirrorChannelRepository{
		base:    newBase[model.MirrorChannel, uint](db),
		targets: newBase[model.MirrorTarget, uint](db),
	}
}

func (d *MirrorChannelRepository) Create(ch *model.MirrorChannel) error {
	return d.create(context.Background(), ch)
}

func (d *MirrorChannelRepository) Update(ch *model.MirrorChannel) error {
	return d.update(context.Background(), ch)
}

func (d *MirrorChannelRepository) FindAll(page Pagination) ([]*model.MirrorChannel, int64, error) {
	var channels []*model.MirrorChannel
	total, err := Paginate(d.db.Model(&model.MirrorChannel{}), page, &channels)
	return channels, total, err
}

func (d *MirrorChannelRepository) FindByID(id uint) (*model.MirrorChannel, error) {
	return d.getByID(context.Background(), id)
}

// Delete 软删通道及其目标。
func (d *MirrorChannelRepository) Delete(id uint) error {
	return d.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(&model.MirrorChannel{}, id).Error; err != nil {
			return err
		}
		return tx.Where("channel_id = ?", id).Delete(&model.MirrorTarget{}).Error
	})
}

func (d *MirrorChannelRepository) CreateTarget(t *model.MirrorTarget) error {
	return d.targets.create(context.Background(), t)
}

func (d *MirrorChannelRepository) UpdateTarget(t *model.MirrorTarget) error {
	return d.targets.update(context.Background(), t)
}

func (d *MirrorChannelRepository) DeleteTarget(id uint) error {
	return d.targets.deleteByID(context.Background(), id)
}

func (d *MirrorChannelRepository) FindTargetByID(id uint) (*model.MirrorTarget, error) {
	return d.targets.getByID(context.Background(), id)
}

func (d *MirrorChannelRepository) FindTargets(channelID uint) ([]*model.MirrorTarget, error) {
	var targets []*model.MirrorTarget
	err := d.db.Where("channel_id = ?", channelID).Order("id").Find(&targets).Error
	return targets, err
}

// MirrorRunRepository 镜像执行记录。
type MirrorRunRepository struct {
	base[model.MirrorRun, uint]
}

func NewMirrorRunRepository(db *gorm.DB) *MirrorRunRepository {
	return &MirrorRunRepository{base: newBase[model.MirrorRun, uint](db)}
}

func (d *MirrorRunRepository) Create(run *model.MirrorRun) error {
	return d.create(context.Background(), run)
}

func (d *MirrorRunRepository) Update(run *model.MirrorRun) error {
	return d.update(context.Background(), run)
}

func (d *MirrorRunRepository) FindByID(id uint) (*model.MirrorRun, error) {
	return d.getByID(context.Background(), id)
}

func (d *MirrorRunRepository) FindByChannel(channelID uint, page Pagination) ([]*model.MirrorRun, int64, error) {
	var runs []*model.MirrorRun
	total, err := Paginate(d.db.Model(&model.MirrorRun{}).Where("channel_id = ?", channelID), page, &runs)
	return runs, total, err
}

// FindRecentByChannelLite 版本矩阵专用:只取构建矩阵需要的列,
// 不加载 Steps/Report 大 JSON(长通道历史里这两列可能占绝大部分体积);
// 按 id 倒序限制条数(矩阵只取每 tag×target 的最新一条,不需要全量历史)。
func (d *MirrorRunRepository) FindRecentByChannelLite(channelID uint, limit int) ([]*model.MirrorRun, error) {
	if limit <= 0 {
		limit = 500
	}
	var runs []*model.MirrorRun
	err := d.db.Select(
		"id, channel_id, target_id, kind, tags, status, tag_statuses, started_at, created_at",
	).Where("channel_id = ?", channelID).Order("id DESC").Limit(limit).Find(&runs).Error
	return runs, err
}

// MarkStuckFailed 批量把卡住的 pending/running 置为 failed。
// 单条 UPDATE 替代逐行读取+回写(旧实现会搬运 Steps/Report 大字段)。
func (d *MirrorRunRepository) MarkStuckFailed(olderThan time.Duration, reason string) (int64, error) {
	// 时间比较放在 Go 侧做,不进 SQL:glebarez/sqlite 存储用 RFC3339+本地偏移
	// (T 分隔),查询参数却绑定成 空格+UTC —— 两种格式 SQL 字符串比较必然
	// 错位(实测:本地 cutoff 匹配 1 条,UTC cutoff 匹配 0 条)。候选行只有
	// pending/running(状态索引,量小),先小列筛 ID、Go 里比时间、按 ID UPDATE,
	// sqlite/MySQL 语义一致。
	cutoff := time.Now().Add(-olderThan)
	var ids []uint
	if err := d.db.Model(&model.MirrorRun{}).
		Where("status IN ?", []string{model.MirrorRunPending, model.MirrorRunRunning}).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	var runs []*model.MirrorRun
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
	// 终态守卫(P3,2026-12-21 core 深扫):Pluck 与 UPDATE 之间该 run 可能
	// 已正常完成 —— 盲按 id 写会把 success 覆盖成 failed(history 变体还会
	// 打断审计链哈希)。status 谓词与 webhook 的单语句版同口径,0 行命中
	// 属正常竞态。
	res := d.db.Model(&model.MirrorRun{}).
		Where("id IN ? AND status IN ?", stale,
			[]string{model.MirrorRunPending, model.MirrorRunRunning}).
		Updates(map[string]any{
			"status":      model.MirrorRunFailed,
			"error":       reason,
			"finished_at": time.Now(),
		})
	return res.RowsAffected, res.Error
}

// HasRunningByChannel 是否存在进行中的执行(同通道互斥)。
func (d *MirrorRunRepository) HasRunningByChannel(channelID uint) (bool, error) {
	var count int64
	err := d.db.Model(&model.MirrorRun{}).
		Where("channel_id = ? AND status IN ?", channelID,
			[]string{model.MirrorRunPending, model.MirrorRunRunning}).
		Count(&count).Error
	if err != nil {
		return false, oekiterrors.Wrap(err, "query running mirror run failed")
	}
	return count > 0, nil
}
