package repository

import (
	"context"
	"time"

	"github.com/oekit/pkg/errors"
	"github.com/yi-nology/git-ferry-core/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// isRecordNotFound gorm 未命中统一判定。
func isRecordNotFound(err error) bool {
	return err != nil && errors.Is(err, gorm.ErrRecordNotFound)
}

// PolicySetRepository 策略集存储(见 model.PolicySet)。
// Version 在仓库层递增(同一事务内读旧值 +1),评估留痕可按版本回放。
type PolicySetRepository struct {
	base[model.PolicySet, uint]
}

func NewPolicySetRepository(db *gorm.DB) *PolicySetRepository {
	return &PolicySetRepository{base: newBase[model.PolicySet, uint](db)}
}

// UpsertWithVersion 创建或更新策略集:version 单调递增(首版 1)。
// 返回落库后的版本号。变更记录(谁/何时)由调用方经审计链另行留痕。
func (d *PolicySetRepository) UpsertWithVersion(ctx context.Context, p *model.PolicySet) (int, error) {
	var version int
	err := d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing model.PolicySet
		err := tx.Where("scope = ?", p.Scope).First(&existing).Error
		switch {
		case err == nil:
			version = existing.Version + 1
			p.ID = existing.ID
			p.Version = version
			p.CreatedAt = existing.CreatedAt
			return tx.Model(&model.PolicySet{}).Where("id = ?", existing.ID).Updates(map[string]any{
				"version":    version,
				"enabled":    p.Enabled,
				"rules_json": p.RulesJSON,
				"updated_by": p.UpdatedBy,
				"updated_at": time.Now(),
			}).Error
		case isRecordNotFound(err):
			version = 1
			p.Version = 1
			return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(p).Error
		default:
			return err
		}
	})
	if err != nil {
		return 0, err
	}
	return version, nil
}

// FindByScope 按 scope 取现行策略(nil = 该层无策略)。
func (d *PolicySetRepository) FindByScope(ctx context.Context, scope string) (*model.PolicySet, error) {
	var p model.PolicySet
	err := d.db.WithContext(ctx).Where("scope = ?", scope).First(&p).Error
	if err != nil {
		if isRecordNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &p, nil
}

// FindByScopes 批量取继承链三层(单查询)。
func (d *PolicySetRepository) FindByScopes(ctx context.Context, scopes []string) ([]model.PolicySet, error) {
	if len(scopes) == 0 {
		return nil, nil
	}
	var rows []model.PolicySet
	err := d.db.WithContext(ctx).Where("scope IN ?", scopes).Find(&rows).Error
	return rows, err
}

// List 全部策略集(管理面)。
func (d *PolicySetRepository) List(ctx context.Context) ([]model.PolicySet, error) {
	var rows []model.PolicySet
	err := d.db.WithContext(ctx).Order("scope").Find(&rows).Error
	return rows, err
}

// DeleteByScope 删除策略层(继承链回落到更上层)。
func (d *PolicySetRepository) DeleteByScope(ctx context.Context, scope string) error {
	return d.db.WithContext(ctx).Where("scope = ?", scope).Delete(&model.PolicySet{}).Error
}

// PolicyEvaluationRepository 评估留痕存储(见 model.PolicyEvaluation)。
type PolicyEvaluationRepository struct {
	base[model.PolicyEvaluation, uint]
}

func NewPolicyEvaluationRepository(db *gorm.DB) *PolicyEvaluationRepository {
	return &PolicyEvaluationRepository{base: newBase[model.PolicyEvaluation, uint](db)}
}

// Record 落一条评估留痕(失败不阻塞操作,调用方只告警 —— 留痕面不得
// 反向阻断主链路;deny 的留痕丢失由操作本身的错误返回兜底可见)。
func (d *PolicyEvaluationRepository) Record(ctx context.Context, ev *model.PolicyEvaluation) error {
	return d.db.WithContext(ctx).Create(ev).Error
}

// ListEvaluations 审计查询(按域/决策过滤,倒序)。
func (d *PolicyEvaluationRepository) ListEvaluations(ctx context.Context, domain, decision string, limit int) ([]model.PolicyEvaluation, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	q := d.db.WithContext(ctx).Model(&model.PolicyEvaluation{}).Order("id DESC").Limit(limit)
	if domain != "" {
		q = q.Where("domain = ?", domain)
	}
	if decision != "" {
		q = q.Where("decision = ?", decision)
	}
	var rows []model.PolicyEvaluation
	err := q.Find(&rows).Error
	return rows, err
}

// CleanupOlderThan 保留期清理(评估量大,默认 7 天,审计另有导出面)。
func (d *PolicyEvaluationRepository) CleanupOlderThan(ctx context.Context, olderThan time.Duration) (int64, error) {
	cutoff := time.Now().Add(-olderThan)
	res := d.db.WithContext(ctx).Where("created_at < ?", cutoff).Limit(1000).
		Delete(&model.PolicyEvaluation{})
	return res.RowsAffected, res.Error
}
