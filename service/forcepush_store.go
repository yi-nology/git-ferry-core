package service

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
)

// ErrForcePushSelfApproval 申请人不能批准自己的强推申请（E3 职责分离）。
var ErrForcePushSelfApproval = errors.New("requester cannot approve their own force-push request")

// ===== force-push 审批（gitea-mirror block-and-approve 模式） =====
//
// force_push_policy=block 时，目标分歧触发的覆盖请求进入 pending 列表，
// Admin 一次性放行后允许本次 force。持久化在 force_push_approvals 表；
// 历史 <backup_dir>/force-push-approvals.json 在表为空时一次性导入（幂等）。

// ForcePushApproval 一条审批记录（JSON 契约与历史文件逐字兼容）。
type ForcePushApproval = model.ForcePushApproval

// ForcePushStore 审批存储，满足 executor.ForcePushApprover。
type ForcePushStore struct {
	repo *repository.ForcePushApprovalRepository
	// mu 序列化本实例内的读-改-写（RequestApproval 幂等判定）。
	mu sync.Mutex
}

// NewForcePushStore 打开审批存储。
func NewForcePushStore(d *repository.ForcePushApprovalRepository) *ForcePushStore {
	return &ForcePushStore{repo: d}
}

// ForcePushApprovals 返回 force-push 审批存储。
func (s *Service) ForcePushApprovals() *ForcePushStore { return s.approvals }

// List 返回全部审批（按创建时间升序，与历史文件 append 顺序一致）。
func (st *ForcePushStore) List() []ForcePushApproval {
	list, err := st.repo.All()
	if err != nil {
		logx.Error("list force-push approvals failed", "error", err)
		return []ForcePushApproval{}
	}
	return list
}

// PendingCount 未放行条数。
func (st *ForcePushStore) PendingCount() int {
	n, err := st.repo.PendingCount()
	if err != nil {
		return 0
	}
	return int(n)
}

// Request 追加一条 pending 审批（HTTP 端点语义：不幂等，调用方校验入参）。
func (st *ForcePushStore) Request(taskKey, branch, reason, targetRef, requestedBy string) (ForcePushApproval, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	item := ForcePushApproval{
		ID:          fmt.Sprintf("fp-%d", time.Now().UnixNano()),
		TaskKey:     taskKey,
		Branch:      branch,
		Reason:      reason,
		TargetRef:   targetRef,
		RequestedBy: requestedBy,
		CreatedAt:   time.Now().UTC(),
	}
	if err := st.repo.Create(&item); err != nil {
		return ForcePushApproval{}, err
	}
	return item, nil
}

// RequestApproval 满足 executor.ForcePushApprover：同 task+branch 已有 pending 则跳过，
// 写失败 best-effort（不影响同步主流程）。
func (st *ForcePushStore) RequestApproval(taskKey, branch, reason, targetRef string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	// 已有 pending 时**刷新**它(reason / target_ref / created_at),而不是跳过。
	//
	// 跳过会有个隐蔽的后果:pending 是"针对目标某个状态"的申请,
	// 目标侧此后又变了(独有提交从 1 个变成 50 个)时,旧的 pending 仍挂着、
	// 绑的还是**旧状态** ⇒ 运维批的是一份过期的描述。
	// 刷新后,待批的永远是"当前这一次分歧"。
	existing, err := st.repo.FindPending(taskKey, branch)
	if err == nil && existing != nil {
		// 只刷新展示字段:整行 Update 会把并发放行的 approved/consumed_at
		// 用旧快照覆盖回未审批(多实例下真实存在)。
		if _, rerr := st.repo.RefreshPending(existing.ID, reason, targetRef, time.Now().UTC()); rerr != nil {
			logx.Warn("force-push: 刷新 pending 审批失败", "id", existing.ID, "error", rerr)
		}
		return
	}
	if err != nil && !isRepositoryNotFound(err) {
		// 查询失败时不要盲目插入:可能已有 pending,插入会制造重复审批。
		logx.Warn("force-push: 查询 pending 审批失败,跳过本次刷新", "task", taskKey, "error", err)
		return
	}
	_ = st.repo.Create(&ForcePushApproval{
		ID:          fmt.Sprintf("fp-%d", time.Now().UnixNano()),
		TaskKey:     taskKey,
		Branch:      branch,
		Reason:      reason,
		TargetRef:   targetRef,
		RequestedBy: "system:executor",
		CreatedAt:   time.Now().UTC(),
	})
}

// Approve 放行指定审批；未找到返回 found=false。
func (st *ForcePushStore) Approve(id, actor string) (found bool, err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	a, gerr := st.repo.Get(id)
	if gerr != nil {
		if isRepositoryNotFound(gerr) {
			return false, nil
		}
		return false, gerr
	}
	if a.Approved {
		return true, nil
	}
	if a.RequestedBy != "" && actor != "" && a.RequestedBy == actor {
		return true, ErrForcePushSelfApproval
	}
	now := time.Now().UTC()
	a.Approved = true
	a.ApprovedBy = actor
	a.ApprovedAt = &now
	if err := st.repo.Update(a); err != nil {
		return true, err
	}
	return true, nil
}

// IsForcePushApproved 查询任务+分支是否已放行**且尚未被用掉**（executor 分歧保护回调）。
func (st *ForcePushStore) IsForcePushApproved(taskKey, branch, targetRef string) bool {
	ok, err := st.repo.IsApproved(taskKey, branch, targetRef)
	if err != nil {
		logx.Error("query force-push approval failed", "error", err)
		return false
	}
	return ok
}

// ConsumeForcePushApproval 消费掉一次放行（放行是一次性的）。
//
// 契约:"Admin 一次性放行后允许**本次** force" —— 用掉之后,同一任务同一分支
// 再出现分歧必须重新审批。记录保留（标 consumed_at）,留住审计线索。
//
// **targetRef 必须与判定时用的那个一致**:消费要精确落在"判定通过的那条"上,
// 否则被消费掉的可能是另一条放行,真正授权的那条仍可反复用(一次性形同常驻)。
func (st *ForcePushStore) ConsumeForcePushApproval(taskKey, branch, targetRef string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	found, err := st.repo.ConsumeApproved(taskKey, branch, targetRef, time.Now().UTC())
	if err != nil {
		logx.Error("consume force-push approval failed", "error", err, "taskKey", taskKey, "branch", branch, "targetRef", targetRef)
		return
	}
	if found {
		logx.Info("force-push approval consumed", "taskKey", taskKey, "branch", branch, "targetRef", targetRef)
	}
}

// Revoke 撤销一条放行(放行不再生效)。
//
// 为什么需要:放行是"人工授权覆盖目标侧独有提交",批错了要在**兑现之前**收回;
// 而且已经放行、但因为别的原因还没推成功时,授权也不该继续挂着。
// 没有撤销口子的话,唯一的"取消"手段是等它被用掉 —— 那正是最不该覆盖的时刻。
func (st *ForcePushStore) Revoke(id, actor string) (found bool, err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	found, err = st.repo.Revoke(id, actor, time.Now().UTC())
	if err != nil {
		return false, err
	}
	if found {
		logx.Info("force-push approval revoked", "id", id, "actor", actor)
	}
	return found, nil
}
