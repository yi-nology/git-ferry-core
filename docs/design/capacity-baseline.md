# 容量基准(R4.4 验收)

> issue git-ferry-core#57:100 / 1,000 / 10,000 任务三档,记录吞吐、
> 队列延迟、续租开销、DB 增长;基线单独成文,可复现(脚本、数据、版本号齐备)。
> 实测日期:2026-12-01。

## 一、实测数据

```
===== 容量基准(go test,sqlite 单写者替身,run 1201-011949)=====
档位       | 入队吞吐/s    | 派发吞吐/s    | claim p50  | claim p99  | 续租均值  | DB 增长
100        | 8947          | 7871          | 11.754ms   | 12.642ms   | 15µs      | 44.0 KiB
1000       | 18505         | 11817         | 70.961ms   | 84.534ms   | 15µs      | 516.0 KiB
10000      | 21738         | 11832         | 646.112ms  | 840.981ms  | 10µs      | 5136.0 KiB
```

环境:

| 项 | 值 |
|---|---|
| 版本 | v0.66.0+(#57 分支,79b5c43 基) |
| Go | go1.27.4 darwin/arm64(Apple Silicon,本机) |
| 存储 | sqlite(glebarez,:memory:,单写者,`SetMaxOpenConns(1)`) |
| 队列配置 | 逐条 Enqueue(不同 task key,活动槽唯一索引生效);派发循环 ListPendingIDs(batch=8)→ Claim → Complete |

## 二、口径

- **入队吞吐**:连续 Enqueue 不同任务,solo 阶段计时(含每条的代次
  upsert + 活动槽占用,即最重的入队路径)。
- **派发吞吐**:ListPendingIDs(batch=8) → Claim → FindByID → Complete
  全流程计时(模拟派发器一轮的完整成本)。
- **claim p50/p99**:enqueue→claim 的时延分布。注意派发循环按批处理,
  队尾作业的时延包含「排在前面的作业的派发耗时」——这是**队列等待
  时延**而非单语句耗时,与生产派发器的行为同构。
- **续租均值**:RenewLease 单次(条件更新,status+owner+lease_until+
  lease_version 四条件),200 次均值。
- **DB 增长**:sqlite `PRAGMA page_count × page_size` 差值(含全部
  索引;行数=作业表 N 行 + 状态行 N 行)。

## 三、解读(诚实边界)

1. **sqlite 单写者是吞吐下界**:所有写串行化;MySQL 多写者下入队/派发
   吞吐只高不低。单实例语义(语句条数、索引路径)与生产一致,故
   相对关系可外推:10k 档派发吞吐持平于 1k 档(≈11.8k/s),说明
   ListPendingIDs/Claim/Complete 的成本不随队列深度增长
   (`idx_execution_jobs_status_lease` 复合索引生效,无全表扫描)。
2. **claim p99 随档位线性增长是批处理时延,不是索引退化**:p99≈p50
   (~1.3×),分布紧;绝对值由「前面的作业派发耗时」决定。生产语义下
   队列延迟 ≈ 前置批次处理时间,10k 队列深度下 <1s(sqlite 下界)。
3. **续租开销恒定 ~10-15µs**:续租是四条件单行 UPDATE,与队列深度
   无关;派发器/worker 的续租周期(90s)下,每作业每轮续租成本可忽略。
4. **DB 增长线性且小**:10k 作业 ≈ 5 MiB(含索引与状态行);
   `CleanupFinished`(7 天保留)防无限增长。

## 四、复现

```bash
scripts/capacity_baseline.sh          # 默认 30m 超时
# 或直接:
GITFERRY_CAPACITY_BASELINE=1 go test ./service/ -run TestCapacityBaseline -count=1 -v
```

输出表头与本文一致,替换 run 时间戳后可直接更新本文第一节数据。
环境变化(Go 版本/机器/存储引擎)时请同时更新「环境」表。

## 关联

- ROADMAP R4.4;issue git-ferry-core#57;矩阵验收见
  [multi-instance-verification.md](multi-instance-verification.md)
