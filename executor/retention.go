package executor

import "time"

// RetentionPolicy 备份删除的统一判据(TD-6)。
//
// 轮转(backup_keep)、保留期清理(retention_days)、保留期锁定
// (protected_days)与合规冻结(legal_hold)此前分散在三处、用两种时间判据
// (文件名字典序 vs ModTime),运维推理「这份备份为什么被删/没删」要读三处
// 代码。现在三处调用同一个 Decision。
//
// 语义(与配置文档一致):
//   - LegalHold 最高优先:任何候选都不删;
//   - ProtectedSince 非 nil 且 ModTime 晚于它 ⇒ 保留(宁可超 keep);
//   - Keep>0 且排名 < Keep ⇒ 保留(最新 N 份);
//   - Retention>0 且未过期 ⇒ 保留;
//   - **Keep 与 Retention 同时配置时取更严者**:只有既超出 keep 又超出
//     retention 才删;
//   - 两者都未配置 ⇒ 不删(no_policy)。
type RetentionPolicy struct {
	// Keep 每组保留的最新份数(0=不按数量保留)。
	Keep int
	// Retention 保留时长(<=0=不按时间清理)。
	Retention time.Duration
	// ProtectedSince 非 nil:ModTime 晚于该时刻的文件不可删。
	ProtectedSince *time.Time
	// LegalHold 合规冻结:禁止一切自动删除。
	LegalHold bool
}

// DeleteDecision 对单个候选给出是否删除与理由。
// rank 是同组候选按 ModTime 降序的序号(0 = 最新);不做数量保留的调用方
// (清理路径)传 0 且 Keep=0。
func (p RetentionPolicy) DeleteDecision(rank int, modTime, now time.Time) (delete bool, reason string) {
	if p.LegalHold {
		return false, "legal_hold"
	}
	if p.ProtectedSince != nil && modTime.After(*p.ProtectedSince) {
		return false, "protected"
	}
	if p.Keep > 0 && rank < p.Keep {
		return false, "within_keep"
	}
	if p.Retention > 0 && !modTime.Before(now.Add(-p.Retention)) {
		return false, "within_retention"
	}
	if p.Keep <= 0 && p.Retention <= 0 {
		return false, "no_policy"
	}
	return true, "expired"
}
