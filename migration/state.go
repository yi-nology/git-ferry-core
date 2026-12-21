package migration

import "github.com/yi-nology/git-ferry-core/model"

// allowedTransitions 阶段转换白名单(设计 §6.1)。
var allowedTransitions = map[string][]string{
	model.MigrationPhasePrepare:   {model.MigrationPhaseDualWrite, model.MigrationPhaseFailed, model.MigrationPhaseRolledBack},
	model.MigrationPhaseDualWrite: {model.MigrationPhaseVerifying, model.MigrationPhaseFailed, model.MigrationPhaseRolledBack},
	model.MigrationPhaseVerifying: {model.MigrationPhaseCutover, model.MigrationPhaseDualWrite, model.MigrationPhaseFailed, model.MigrationPhaseRolledBack},
	model.MigrationPhaseCutover: {
		model.MigrationPhaseCompleted, model.MigrationPhaseDualWrite,
		model.MigrationPhaseVerifying, // 归档冻结前失败/中止:源仓未被改动,回到 verifying 可重试
		model.MigrationPhaseFailed, model.MigrationPhaseRolledBack,
	},
	model.MigrationPhaseFailed:     {model.MigrationPhaseRolledBack},
	model.MigrationPhaseRolledBack: {model.MigrationPhasePrepare},
}

// CanTransition 判断阶段转换是否合法;同态转换不合法(由调用方判等跳过)。
func CanTransition(from, to string) bool {
	for _, next := range allowedTransitions[from] {
		if next == to {
			return true
		}
	}
	return false
}
