package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yi-nology/git-ferry-core/executor"
	"github.com/yi-nology/git-ferry-core/model"
	"github.com/yi-nology/git-ferry-core/repository"
	"gorm.io/gorm"
)

// newDeliveryTestService 造带 outbox + attempts + deliveries 的轻量服务
// (不跑真实同步;任务源仓库缺失 ⇒ Execute 快速失败,但 run/outbox/投递
// 闭环照常走完整收尾路径 finishDirectRun)。
func newDeliveryTestService(t *testing.T, key string) *Service {
	t.Helper()
	t.Setenv("ENCRYPTION_KEY", "0123456789abcdef0123456789abcdef")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.SyncTask{}, &model.SyncRun{}, &model.SyncRunStep{},
		&model.Repo{}, &model.Platform{}, &model.OutboxEvent{},
		&model.PendingTrigger{}, &model.EventDelivery{}, &model.ExecutionAttempt{},
		&model.ExecutionJob{}, &model.ExecutionTaskState{}))
	require.NoError(t, db.Exec(
		"CREATE UNIQUE INDEX IF NOT EXISTS uk_execution_jobs_active_slot ON execution_jobs (active_key)").Error)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	repoDAO, err := repository.NewRepoRepository(db)
	require.NoError(t, err)
	platformDAO, err := repository.NewPlatformRepository(db)
	require.NoError(t, err)

	outboxRepo := repository.NewOutboxEventRepository(db)
	taskSvc := NewTaskService(repository.NewSyncTaskRepository(db), repository.NewSyncRunRepository(db),
		repository.NewSyncRunStepRepository(db), repoDAO)
	taskSvc.outbox = outboxRepo

	svc := &Service{
		config:           &model.Config{Git: model.GitConfig{TempDir: t.TempDir()}},
		repos:            NewRepoService(repoDAO, platformDAO, nil),
		tasks:            taskSvc,
		outbox:           outboxRepo,
		attempts:         repository.NewExecutionAttemptRepository(db),
		deliveries:       repository.NewEventDeliveryRepository(db),
		durableConsumers: map[string]func(RunEvent) error{},
		guard:            newLocalGuard(2),
		pending:          repository.NewPendingTriggerRepository(db),
		bgCtx:            context.Background(),
	}
	exec, err := executor.NewExecutor(svc)
	require.NoError(t, err)
	svc.executor = exec

	require.NoError(t, svc.tasks.taskRepository.Create(&model.SyncTask{
		Key: key, Name: "delivery", Enabled: true,
		SourceRepoKey: "missing/src", TargetRepoKey: "missing/tgt",
		SourceBranch: "main", TargetBranch: "main",
	}))
	return svc
}

// deliveryEventByTask 取任务的完成事件(绕过 ListDue 的宽限期过滤)。
func deliveryEventByTask(t *testing.T, svc *Service, taskKey string) model.OutboxEvent {
	t.Helper()
	var ev model.OutboxEvent
	require.NoError(t, svc.outbox.DB().Where("task_key = ?", taskKey).Order("id DESC").First(&ev).Error)
	return ev
}

// deliveryUnpublishedCount 未发布事件数(事件是否闭环的事实源)。
func deliveryUnpublishedCount(t *testing.T, svc *Service) int64 {
	t.Helper()
	n, err := svc.outbox.CountUnpublished(context.Background())
	require.NoError(t, err)
	return n
}

// TestDurableConsumer_FastPathSuccess 快速路径:消费回调成功 ⇒ 确认行
// succeeded,事件闭环(全部受众终态 ⇒ published)。
func TestDurableConsumer_FastPathSuccess(t *testing.T) {
	svc := newDeliveryTestService(t, "dl-ok")
	var got atomic.Int32
	cancel := svc.SubscribeRunsDurable("notify:test", func(RunEvent) error {
		got.Add(1)
		return nil
	})
	defer cancel()

	// 无 legacy 订阅者,仅持久消费者;执行失败是预期(源仓库缺失)
	require.Error(t, svc.RunTaskWithTrigger(context.Background(), "dl-ok", model.TriggerManual, nil))
	assert.Equal(t, int32(1), got.Load(), "快速路径必须投递持久消费者")

	assert.Zero(t, deliveryUnpublishedCount(t, svc), "全受众闭环后事件必须已发布")

	ev := deliveryEventByTask(t, svc, "dl-ok")
	rows, err := svc.deliveries.ListByEvent(context.Background(), ev.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.DeliverySucceeded, rows[0].Status)
	assert.Equal(t, 1, rows[0].Attempt)
}

// TestDurableConsumer_FailureRetriesThenSucceeds 消费回调失败 ⇒ 事件留在
// outbox,确认行 pending(退避到点后由派发器重投),恢复后重投成功并闭环。
func TestDurableConsumer_FailureRetriesThenSucceeds(t *testing.T) {
	svc := newDeliveryTestService(t, "dl-retry")
	var calls atomic.Int32
	cancel := svc.SubscribeRunsDurable("notify:test", func(RunEvent) error {
		if calls.Add(1) == 1 {
			return errors.New("channel 500")
		}
		return nil
	})
	defer cancel()

	require.Error(t, svc.RunTaskWithTrigger(context.Background(), "dl-retry", model.TriggerManual, nil))
	assert.Equal(t, int32(1), calls.Load())

	// 事件不得闭环(消费者未确认)
	assert.Equal(t, int64(1), deliveryUnpublishedCount(t, svc), "投递未确认 ⇒ 事件必须留在 outbox")

	ev := deliveryEventByTask(t, svc, "dl-retry")
	rows, err := svc.deliveries.ListByEvent(context.Background(), ev.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.DeliveryPending, rows[0].Status)
	assert.Equal(t, 1, rows[0].Attempt)
	assert.Contains(t, rows[0].LastError, "channel 500")

	// 把 next_attempt_at 拨到过去,派发器一轮 ⇒ 重投成功并闭环
	require.NoError(t, svc.deliveries.DB().Model(&model.EventDelivery{}).
		Where("event_id = ?", ev.ID).Update("next_attempt_at", time.Now().Add(-time.Second)).Error)
	svc.publishDueOutbox(0)
	assert.Equal(t, int32(2), calls.Load(), "派发器应重投持久消费者")

	assert.Zero(t, deliveryUnpublishedCount(t, svc), "重投成功 ⇒ 事件闭环")
}

// TestDurableConsumer_UnregisteredNoBudget 消费者未注册不消耗预算:
// 注册前的派发轮跳过(不建行/不耗预算),注册恢复后补建并投递成功。
func TestDurableConsumer_UnregisteredNoBudget(t *testing.T) {
	svc := newDeliveryTestService(t, "dl-unreg")
	cancel := svc.SubscribeRunsDurable("notify:test", func(RunEvent) error { return nil })
	cancel() // 立即注销:模拟进程重启窗口

	require.Error(t, svc.RunTaskWithTrigger(context.Background(), "dl-unreg", model.TriggerManual, nil))

	assert.Equal(t, int64(1), deliveryUnpublishedCount(t, svc), "无受众 ⇒ 事件留 outbox")

	ev := deliveryEventByTask(t, svc, "dl-unreg")
	// 未注册期间的派发轮:跳过且不建行/不耗预算
	svc.publishDueOutbox(0)
	rows, err := svc.deliveries.ListByEvent(context.Background(), ev.ID)
	require.NoError(t, err)
	assert.Empty(t, rows, "消费者未注册 ⇒ 不补建确认行")

	// 注册恢复 ⇒ 下一轮补建并投递成功
	cancelOK := svc.SubscribeRunsDurable("notify:test", func(RunEvent) error { return nil })
	defer cancelOK()
	svc.publishDueOutbox(0)
	rows, err = svc.deliveries.ListByEvent(context.Background(), ev.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.DeliverySucceeded, rows[0].Status)
	assert.Zero(t, deliveryUnpublishedCount(t, svc))
}

// TestDurableConsumer_LegacyCoexistence legacy 订阅者与持久消费者并存:
// 持久消费者未确认时事件不发布 —— legacy 不被重复打扰;全部受众终态
// 才闭环。
func TestDurableConsumer_LegacyCoexistence(t *testing.T) {
	svc := newDeliveryTestService(t, "dl-legacy")
	var legacyGot atomic.Int32
	cancelLegacy := svc.SubscribeRuns(func(RunEvent) { legacyGot.Add(1) })
	defer cancelLegacy()
	cancelDurable := svc.SubscribeRunsDurable("notify:test", func(RunEvent) error {
		return errors.New("channel down")
	})
	defer cancelDurable()

	require.Error(t, svc.RunTaskWithTrigger(context.Background(), "dl-legacy", model.TriggerManual, nil))
	assert.Equal(t, int32(1), legacyGot.Load(), "legacy 快速路径投递一次")

	// 持久消费者未确认 ⇒ 事件不闭环
	assert.Equal(t, int64(1), deliveryUnpublishedCount(t, svc))

	// 消费者恢复后派发轮闭环事件(legacy 可能收到一次重复投递,其幂等契约吸收)
	cancelDurable()
	cancelOK := svc.SubscribeRunsDurable("notify:test", func(RunEvent) error { return nil })
	defer cancelOK()
	// 快速路径失败留下 30s 退避:拨到过去模拟退避到期
	ev := deliveryEventByTask(t, svc, "dl-legacy")
	require.NoError(t, svc.deliveries.DB().Model(&model.EventDelivery{}).
		Where("event_id = ?", ev.ID).Update("next_attempt_at", time.Now().Add(-time.Second)).Error)
	svc.publishDueOutbox(0)
	assert.Zero(t, deliveryUnpublishedCount(t, svc), "全部受众终态 ⇒ 事件发布")
}

// TestDurableConsumer_PanicSafe 消费回调 panic:按投递失败记账,
// 派发主链路存活(不 panic 逃逸)。
func TestDurableConsumer_PanicSafe(t *testing.T) {
	svc := newDeliveryTestService(t, "dl-panic")
	cancel := svc.SubscribeRunsDurable("notify:test", func(RunEvent) error {
		panic("boom")
	})
	defer cancel()

	require.Error(t, svc.RunTaskWithTrigger(context.Background(), "dl-panic", model.TriggerManual, nil))

	ev := deliveryEventByTask(t, svc, "dl-panic")
	rows, err := svc.deliveries.ListByEvent(context.Background(), ev.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.DeliveryPending, rows[0].Status)
	assert.Equal(t, 1, rows[0].Attempt)
	assert.Contains(t, rows[0].LastError, "panicked")
	assert.Equal(t, int64(1), deliveryUnpublishedCount(t, svc))
}

// TestDeliveryHealthCounts 健康观测:pending/exhausted 计数与人工重置。
func TestDeliveryHealthCounts(t *testing.T) {
	svc := newDeliveryTestService(t, "dl-health")
	cancel := svc.SubscribeRunsDurable("notify:test", func(RunEvent) error {
		return errors.New("channel down")
	})
	defer cancel()

	require.Error(t, svc.RunTaskWithTrigger(context.Background(), "dl-health", model.TriggerManual, nil))

	pending, exhausted, _, err := svc.DeliveryHealth()
	require.NoError(t, err)
	assert.Equal(t, int64(1), pending)
	assert.Equal(t, int64(0), exhausted)

	// 连续失败到预算耗尽(claim+mark 直达终态)
	ev := deliveryEventByTask(t, svc, "dl-health")
	for i := 2; i <= model.MaxDeliveryAttempts; i++ {
		claimed, err := svc.deliveries.ClaimDue(context.Background(), ev.ID, time.Now().Add(time.Hour), 0)
		require.NoError(t, err)
		require.True(t, claimed)
		require.NoError(t, svc.deliveries.MarkResult(context.Background(), ev.ID, i, false, "down"))
	}
	_, exhausted, _, err = svc.DeliveryHealth()
	require.NoError(t, err)
	assert.Equal(t, int64(1), exhausted)

	reset, err := svc.ResetExhaustedDeliveries()
	require.NoError(t, err)
	assert.Equal(t, int64(1), reset)
	pending, _, _, err = svc.DeliveryHealth()
	require.NoError(t, err)
	assert.Equal(t, int64(1), pending)
}

// TestJobAttemptHistory Service API 暴露尝试历史(#55 验收:任一 job 可
// 列出 attempt_no / worker / 起止 / 结果)。
func TestJobAttemptHistory(t *testing.T) {
	svc := newDeliveryTestService(t, "dl-att")
	require.NotNil(t, svc.attempts)

	ctx := context.Background()
	require.NoError(t, svc.attempts.Start(ctx, 42, 1, "worker-a"))
	require.NoError(t, svc.attempts.Finish(ctx, 42, 1, model.AttemptFailed, "clone timeout"))

	attempts, err := svc.ListJobAttempts(ctx, 42)
	require.NoError(t, err)
	require.Len(t, attempts, 1)
	assert.Equal(t, 1, attempts[0].AttemptNo)
	assert.Equal(t, "worker-a", attempts[0].WorkerID)
	assert.Equal(t, model.AttemptFailed, attempts[0].Result)
	assert.Contains(t, attempts[0].Note, "clone timeout")
}

// TestDurableConsumer_ConcurrentDispatch 快速路径单次投递即确认:
// 确认行恰一次尝试(attempt CAS 单胜者;跨轮重复由消费方幂等吸收)。
func TestDurableConsumer_ConcurrentDispatch(t *testing.T) {
	svc := newDeliveryTestService(t, "dl-conc")
	var calls atomic.Int32
	cancel := svc.SubscribeRunsDurable("notify:test", func(RunEvent) error {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond) // 放大投递窗口
		return nil
	})
	defer cancel()

	require.Error(t, svc.RunTaskWithTrigger(context.Background(), "dl-conc", model.TriggerManual, nil))
	ev := deliveryEventByTask(t, svc, "dl-conc")
	rows, err := svc.deliveries.ListByEvent(context.Background(), ev.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.DeliverySucceeded, rows[0].Status)
	assert.Equal(t, 1, rows[0].Attempt, "快速路径单次投递即确认")
	assert.Equal(t, int32(1), calls.Load())
	assert.Zero(t, deliveryUnpublishedCount(t, svc))
}
