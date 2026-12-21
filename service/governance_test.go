package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func setupOpLogSvc(t *testing.T) (*OperationLogService, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.OperationLog{}, &model.AuditChainMeta{}))
	return NewOperationLogService(repository.NewOperationLogRepository(db)), db
}

func TestAuditHashChain(t *testing.T) {
	svc, db := setupOpLogSvc(t)

	e1 := &model.OperationLog{Action: "create", ResourceType: "repo", ResourceKey: "r1", Actor: "a"}
	require.NoError(t, svc.Record(t.Context(), e1))
	assert.NotEmpty(t, e1.EntryHash)
	assert.Empty(t, e1.PrevHash)

	e2 := &model.OperationLog{Action: "update", ResourceType: "repo", ResourceKey: "r1", Actor: "a"}
	require.NoError(t, svc.Record(t.Context(), e2))
	assert.Equal(t, e1.EntryHash, e2.PrevHash)

	res, err := svc.VerifyAuditChain()
	require.NoError(t, err)
	assert.True(t, res.OK, res.Message)
	assert.Equal(t, 2, res.Checked)

	// 篡改 e2
	require.NoError(t, db.Model(&model.OperationLog{}).
		Where("id = ?", e2.ID).Update("resource", "hacked").Error)
	res, err = svc.VerifyAuditChain()
	require.NoError(t, err)
	assert.False(t, res.OK)
}

func TestResolveForcePushPolicy(t *testing.T) {
	// 空策略 ⇒ block(最安全)。旧的 keep_divergent 布尔字段已删除,不再参与解析。
	assert.Equal(t, ForcePushBlock, ResolveForcePushPolicy(&model.SyncTask{}))
	assert.Equal(t, ForcePushAllow, ResolveForcePushPolicy(&model.SyncTask{ForcePushPolicy: "allow"}))
	// 非法策略同样按最安全处理,不静默放行。
	assert.Equal(t, ForcePushBlock, ResolveForcePushPolicy(&model.SyncTask{ForcePushPolicy: "nope"}))
	assert.Equal(t, ForcePushBackupOnDemand,
		ResolveForcePushPolicy(&model.SyncTask{ForcePushPolicy: "backup_on_demand"}))
	assert.Equal(t, ForcePushBlock, ResolveForcePushPolicy(nil))
	assert.True(t, ValidForcePushPolicy("allow"))
	assert.False(t, ValidForcePushPolicy("nope"))
}

func TestRPOMetricHuman(t *testing.T) {
	assert.Equal(t, "45s", humanSeconds(45))
	assert.Equal(t, "5m", humanSeconds(300))
	assert.Equal(t, "2h", humanSeconds(7200))
	assert.Equal(t, "3d", humanSeconds(3*86400))
}

func TestComputeEntryHashStable(t *testing.T) {
	e := &model.OperationLog{
		Action: "run", ResourceType: "task", ResourceKey: "t",
		Actor: "x", CreatedAt: time.Unix(1700000000, 0).UTC(),
	}
	h1 := model.ComputeEntryHash("prev", e)
	h2 := model.ComputeEntryHash("prev", e)
	assert.Equal(t, h1, h2)
	h3 := model.ComputeEntryHash("other", e)
	assert.NotEqual(t, h1, h3)
}

// TestAuditChain_RetentionPruneHead P2 回归(2026-12-21 core 深扫):保留期
// 清理物理删链头后,链校验必须按「链头裁剪」降级为 OK+说明(旧行为:
// 永久误报 prev_hash mismatch);剩余链的内部连续性仍要校验;锚存在时
// 删光全部行必须报 broken(证据丢失),而不是 OK+Checked=0。
func TestAuditChain_RetentionPruneHead(t *testing.T) {
	svc, db := setupOpLogSvc(t)

	var lastID uint
	for i := 0; i < 3; i++ {
		e := &model.OperationLog{Action: "create", ResourceType: "repo", ResourceKey: "r", Actor: "a"}
		require.NoError(t, svc.Record(t.Context(), e))
		lastID = e.ID
	}
	// 保留期裁剪:删掉前两条(链头)
	require.NoError(t, db.Where("id < ?", lastID).Delete(&model.OperationLog{}).Error)
	res, err := svc.VerifyAuditChain()
	require.NoError(t, err)
	assert.True(t, res.OK, "链头被保留期裁剪不是篡改: %s", res.Message)
	assert.Contains(t, res.Message, "head trimmed", "必须给出裁剪说明")
	assert.Equal(t, 1, res.Checked, "剩余 1 行仍要校验")

	// 中间行篡改仍能检出(裁剪不放松剩余链)
	mid := &model.OperationLog{}
	require.NoError(t, db.Where("id = ?", lastID).First(mid).Error)
	require.NoError(t, db.Model(&model.OperationLog{}).Where("id = ?", mid.ID).
		Update("resource", "hacked").Error)
	res, err = svc.VerifyAuditChain()
	require.NoError(t, err)
	assert.False(t, res.OK, "剩余链内部的篡改必须检出")

	// 重建干净链后删光全部行:锚仍在 ⇒ broken(证据丢失可检出)
	require.NoError(t, svc.Record(t.Context(), &model.OperationLog{Action: "create", ResourceType: "repo", ResourceKey: "r2", Actor: "a"}))
	require.NoError(t, db.Where("1 = 1").Delete(&model.OperationLog{}).Error)
	res, err = svc.VerifyAuditChain()
	require.NoError(t, err)
	assert.False(t, res.OK, "记录删光但锚仍在 ⇒ 必须报 broken")
	assert.Contains(t, res.Message, "deleted")
}
