# 多实例故障验证(R3 验收)

> ROADMAP R3:「把分布式能力具备」变成「分布式故障已验证」。
> 本文是多实例故障注入矩阵的验收记录(issue git-ferry-core#57),
> 每一项都是**可重复的集成测试**,随 `go test ./...` 常态执行(不等同于
> 一次性演练)。实测日期:2026-12-01。

## 一、故障注入矩阵

| # | 注入 | 期望 | 集成测试 | 实测结果 |
|---|------|------|----------|----------|
| 1 | Worker SIGKILL | lease 过期后自动接管并完成 | `service/multiinstance_verification_test.go: TestFaultMatrix_WorkerKill_LeaseTakeover` | ✅ 认领后无收尾(模拟杀进程),lease 过期 reaper 放回 pending(attempt+1),worker-B 接管并 succeeded |
| 2 | Redis 抖动/不可用 | 发布类操作 fail-closed;队列不受影响 | `TestFaultMatrix_RedisOutage_FailClosedQueueAlive` | ✅ miniredis 关停后:redisGuard.Acquire 报错(互斥不放行)、镜像跨实例锁 TryLock 报错(调用方按 `mirror_lock_fail_closed` 拒绝);队列 Enqueue/Claim/Complete 全程纯 DB 正常走完 |
| 3 | MySQL 主从切换/瞬断 | 作业不丢、不重复执行;重试后收敛 | `TestFaultMatrix_DBTransientOutage_NoLossNoDup` | ✅ 收尾丢失(瞬断窗口)→ 作业停 claimed 不丢;恢复后 reaper 接管(attempt+1);旧属主重放收尾被纪元 fencing 拒(ErrLeaseLost);接管方收敛 succeeded,run 恰一条 |
| 4 | 时钟偏移 ±30s | lease 与 reaper 不误判 | `TestFaultMatrix_ClockSkew30s_LeaseAndReaper` | ✅ 四个子场景:慢钟 reaper 不提前接管;有效租约内续租不误报失锁;慢钟 worker 过期后来收尾被纪元拒绝;快钟 reaper 最多提前 30s 接管,旧属主收尾被纪元拒绝(无双写) |
| 5 | 网络分区 Worker↔MySQL | 旧 Worker 停手,不产生双写 | `TestFaultMatrix_NetworkPartition_OldWorkerStops` | ✅ 分区恢复后旧属主三条写路径(续租/收尾/退避重排)全部 ErrLeaseLost 停手;接管方终态唯一,run 只能是接管方的 |

## 二、判据与实现基础

- **接管判据**:单语句条件更新 `status=claimed AND lease_until < now`(#37),
  UPDATE 自带重新复核——候选选出后 worker 续租成功的作业不会被误接管。
- **fencing token**:`lease_version` 纪元,Claim/Reschedule/RequeueExpired
  各 +1;Complete/RenewLease/Reschedule 条件更新带 `lease_version=?`,
  旧属主(同 owner 字符串先后两次认领、失而复得)按纪元排除。
- **毒丸预算**:接管次数超 `MaxJobAttempts=5` 判 failed;良性繁忙退避
  (Reschedule)不烧预算(DeferCount 分账)。
- **fail-closed**:Redis 不可用时分布式互斥失败即拒绝执行;
  `mirror_lock_fail_closed=true` 时镜像跨实例锁不可用拒绝发布
  (降级只允许显式配置的单实例场景)。

## 三、替身与环境边界(如实声明)

- 存储替身:sqlite(glebarez,`:memory:`,单写者连接)承担 MySQL;
  miniredis 承担 Redis。单写者使时序确定化,便于把「竞态窗口」钉成
  确定性断言;MySQL 的多写者并发形态由条件更新/唯一索引的数据库级
  语义保证(活动槽唯一索引、CAS 条件更新的行为两种后端一致)。
- 真实基础设施的差异点:连接池行为、RR 隔离级别快照读、GET_LOCK 咨询锁
  (gormx.RunWithAdvisoryLock 已钉连接,见 model/migrate.go 注)。
  这些路径的验收由迁移测试(`model/migrate_test.go` 的 advisory-lock
  契约测试)与生产演练覆盖,不在本矩阵替身范围内。
- SIGKILL 的替身语义:「认领后无任何收尾」+ 租约拨快过 TTL;进程级
  真杀由 K8s 驱逐场景等价(执行体消失,状态留在 DB)。

## 四、复现

```bash
# 全矩阵(日常 CI 随 go test ./... 执行)
go test ./service/ -run 'TestFaultMatrix' -v

# 带竞态检测
go test -race ./service/ -run 'TestFaultMatrix' -v
```

## 五、容量基准

三档实测数字单独成文:[capacity-baseline.md](capacity-baseline.md)
(复现:`scripts/capacity_baseline.sh`)。

## 关联

- ROADMAP R3 / R4.4;issue git-ferry-core#57
- 前置闭环:#36 generation coalescing、#37 lease fencing、#38 outbox 直跑闭环、#39 延迟重跑、#55 尝试历史(R2 收尾)
