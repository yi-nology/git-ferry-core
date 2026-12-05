package model

import "time"

// ForcePushApproval force-push 审批记录（block-and-approve 模式）。
// JSON 字段与历史文件 <backup_dir>/force-push-approvals.json 逐字兼容，
// 供既有部署迁移导入与 HTTP 响应复用。
type ForcePushApproval struct {
	ID      string `gorm:"primaryKey;size:64" json:"id"`
	TaskKey string `gorm:"size:128;index" json:"task_key"`
	Branch  string `gorm:"size:255" json:"branch"`
	Reason  string `gorm:"size:512" json:"reason"`
	// RequestedBy 申请发起人（E3 职责分离）；空=早期记录。
	RequestedBy string     `gorm:"size:128" json:"requested_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	Approved    bool       `json:"approved"`
	ApprovedBy  string     `gorm:"size:128" json:"approved_by,omitempty"`
	ApprovedAt  *time.Time `json:"approved_at,omitempty"`
	// TargetRef 申请审批时**目标分支的 HEAD SHA**。
	//
	// 放行必须绑定到它被批准时的目标状态:审批是"针对这一次分歧"的授权,
	// 目标侧若在此之后又前进/后退(独有提交从 1 个变成 50 个),
	// 旧审批就不该继续适用 —— 否则一次"批 1 个独有提交"会变成
	// "授权覆盖此后的一切"。
	// 空 = 早期版本创建的审批(未绑定),按未绑定处理(仍是一次性)。
	TargetRef string `gorm:"size:64;index" json:"target_ref,omitempty"`
	// RevokedAt / RevokedBy 放行被**撤销**的时间与操作者。
	//
	// 撤销是"我批错了/情况变了,这条放行作废"——与"用掉"不同:
	// 用掉 = 放行已经兑现过一次;撤销 = 放行还没兑现就被收回。
	// 两者都会让放行不再生效(IsApproved 判两者)。
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	RevokedBy string     `gorm:"size:128" json:"revoked_by,omitempty"`
	// ConsumedAt 放行被**用掉**的时间。
	//
	// 放行是**一次性**的(契约:"Admin 一次性放行后允许本次 force"):
	// 用掉之后,同一任务同一分支再出现分歧必须**重新审批** ——
	// 否则一次人工放行会变成该分支上的常驻后门,之后每次覆盖都无人复核。
	// 保留记录(而不是删掉)是为了留住审计线索:谁批的、什么时候批的、什么时候用的。
	ConsumedAt *time.Time `json:"consumed_at,omitempty"`
}
