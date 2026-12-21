package model

import "time"

// AuditChainMeta 审计哈希链的链尾锚(单行,id=1)。
//
// 为什么要有锚(P2,2026-12-21 core 深扫):保留期清理物理删链头后,剩余
// 首行 PrevHash 非空,VerifyAuditChain 从 prev="" 起步必然报
// prev_hash mismatch(且永不恢复,告警疲劳);若清理删光全部行,校验循环
// 不执行反而显示 OK——证据删光却显示完好。锚与 history 通道的
// last_entry_hash、演练链的 .anchor 文件同一设计:让「截断」可检出。
type AuditChainMeta struct {
	ID         uint      `gorm:"primaryKey"`
	AnchorHash string    `gorm:"size:64;not null;default:''"`
	UpdatedAt  time.Time `gorm:"not null"`
}

func (AuditChainMeta) TableName() string { return "audit_chain_meta" }
