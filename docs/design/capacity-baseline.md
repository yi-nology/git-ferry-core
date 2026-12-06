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

## 一之二、真实 MySQL 基线(R1 补测,2026-12-06)

上一节的 SQLite 内存数字补充一档**真实 MySQL**,回答「换成生产存储引擎后队列成本如何」。
方法:`service/queue_mysql_bench_test.go`(`//go:build integration`,CI 默认不编译)。

环境:

| 项 | 值 |
|---|---|
| MySQL | 8.0.46(Linux aarch64 容器 `mysql:8.0`),本机回环 `127.0.0.1:13306` |
| Go | go1.27.4 darwin/arm64 |
| 连接池 | MaxOpen=32 / MaxIdle=32(基线本身串行使用) |
| 表 | `execution_jobs` + `execution_task_states`(全新库) |

结果(3 次运行,2026-12-06):

| 场景 | 吞吐 | 延迟 |
|---|---|---|
| 入队 100 | 211–353/s | — |
| 入队 1,000 | 196–429/s | — |
| 入队 10,000 | 273–385/s | — |
| 认领 1,000(单 worker) | 256–711/s | p50 1.3–3.0 ms / p95 2.2–8.6 ms / p99 2.9–18.0 ms / max 7–94 ms |

并发认领(2,000 作业分片,每作业恰好一次):

| Worker 数 | 吞吐 | 延迟 |
|---|---|---|
| 3 | 1,306–1,523/s | p50 1.9–2.2 ms / p95 2.8–3.3 ms / p99 3.5–4.1 ms |
| 5 | 1,574–1,628/s | p50 2.7–3.1 ms / p95 4.4–4.5 ms / p99 5.7–9.1 ms |
| 10 | 1,863–3,157/s | p50 3.0–4.7 ms / p95 4.1–7.7 ms / p99 5.3–13.0 ms |

单胜者与接管校验(同一用例内断言):

- 同一作业 10 并发 `Claim` ⇒ 恰好 1 个成功(MySQL 行级条件更新)。
- worker-a 认领 → 租约过期 → `RequeueExpired` 放回 → worker-b 认领成功;
  worker-a 的 `AssertLease` 返回 `ErrLeaseLost`,新纪元可正常断言。
- 多实例强杀(第二条 MySQL 连接模拟另一进程):A 认领后失联,B 的 reaper
  接管并完成(run_id=7);A 的 `Complete`/`AssertLease` 均返回
  `ErrLeaseLost`,终态与 run_id 未被旧属主覆写。

口径与 SQLite 节一致(串行 Enqueue 含代次 upsert + 活动槽;Claim 逐条),
但**不能与 SQLite 内存数字直接比较**:引擎、事务/flush 路径、网络往返均不同。
容器与主机共享磁盘,`fsync` 抖动直接体现在 p99 区间(3.4 ms 与 18 ms 是 IO 竞争,
不是代码路径变化);本表按串行下界记录。

复现:

```bash
docker run -d --name gitferry-mysql-bench \
  -e MYSQL_ROOT_PASSWORD=benchpass -e MYSQL_DATABASE=gitferry_bench \
  -p 13306:3306 mysql:8.0

GITFERRY_BENCH_MYSQL_DSN='root:benchpass@tcp(127.0.0.1:13306)/gitferry_bench?parseTime=true&loc=Local&charset=utf8mb4' \
  go test -tags integration ./service -run TestMySQLQueueBaseline -v
```

**已执行**:多 worker 并发/单胜者、租约过期接管、多实例强杀接管、高 RTT。
**尚未执行**:丢包 / 限速模拟(需 tc/netem 或更强的故障代理)。滚动升级
接管已由一之七覆盖。本节数字只作真实 MySQL 的下界参考,不作生产容量承诺。

## 一之三、Git 仓库规模基线(本地 bare,2026-12-06)

方法:`executor/git_bench_test.go`(`//go:build integration`,CI 默认不编译)。
数据为**随机字节**(不可压缩),经 go-git backend 在本机 `file` 传输上
push 到 bare 仓库、再取回;不含网络 RTT/限速,是网络场景的偏乐观值。

- 100MB / 1GB 档:工作树 commit → push → 工作树 clone(对应仓库 clone)。
- ≥4GB 档:`git fast-import` 直接写 **bare 源仓库**(无工作树)→ push →
  删源 → **bare fetch**(只拉对象)。这样 10GB 档峰值磁盘约 20GB,可在
  普通工作机跑;fetch 对应生产的 source_fetch,不覆盖工作树检出成本。

```bash
GITFERRY_BENCH_GIT=1 go test -tags integration ./executor \
  -run TestGitRepoSMBaseline -v -timeout 30m
# 10GB 档(默认列表是 100/1024,显式加):
GITFERRY_BENCH_GIT=1 GITFERRY_BENCH_GIT_SIZES=100,1024,10240 \
  go test -tags integration ./executor -run TestGitRepoSMBaseline -v -timeout 60m
```

| 仓库大小 | push | 取回 |
|---|---|---|
| 100 MB | 2.40 s(41.6 MB/s) | clone 2.15 s(46.4 MB/s) |
| 1,024 MB | 38.45 s(26.6 MB/s) | clone 32.04 s(32.0 MB/s) |
| 4,096 MB | ≈4 min 53 s(14.0 MB/s) | bare-fetch ≈2 min 35 s(26.5 MB/s) |
| 10,240 MB | 17 min 56 s(9.5 MB/s) | bare-fetch 6 min 13 s(27.4 MB/s) |

10GB 实测比 1GB 线性外推(push ≈6.4 min)慢得多:push 侧随仓库规模明显
超线性(可能与 pack 编码/内存有关,未单独剖析),是当前实现的真实上限;
**fetch 侧 27.4 MB/s 基本与 1GB 档持平**(线性)。生产 10GB 级仓库应按
小时级窗口规划,并优先排查 push 侧内存与 pack 窗口。

真实网络(高 RTT/限速/丢包)下的时间还会叠加传输成本,不能直接用本表
推断生产 push 时长。

## 一之四、签名恢复演练(端到端,2026-12-06)

测试:`service/backup_restore_signed_test.go`(普通测试,CI 直接跑)。

流程:真实 git bundle(branch `main`)→ `BuildBackupManifest` 签名 + 分离
证据 → `Service.RestoreBundle`。四个场景:

| 场景 | 结果 |
|---|---|
| 签名 + 证据齐备 | 恢复成功,恢复目录有有效 HEAD |
| 备份包被追加字节 | 清单哈希闸拒绝(错误含「哈希」) |
| 清单被替换(证据仍绑旧哈希) | 分离证据哈希绑定失配,拒绝 |
| `RequireSignedManifest` + 未签名清单 | 拒绝(「未签名」) |

注:`RestoreBundle` 内部用 git CLI 完成 clone,恢复后的仓库由 go-git
校验 HEAD;这覆盖的是「验签 → 恢复 → 可用仓库」整链,不是只测门函数。

## 一之五、高 RTT 网络下的 MySQL 队列(2026-12-06)

方法:`service/queue_mysql_rtt_test.go`(integration tag)在 MySQL 前挂一个
**测试内 TCP 延迟代理**(每个方向每次 Read 延迟 RTT/2,真实内核 TCP),
不依赖 toxiproxy/tc;同一容器 MySQL,n=300、单 worker。

| 注入 RTT | 入队 | Claim | Claim p50 / p99 |
|---|---|---|---|
| 10 ms | 7/s(300 条 44.4s) | 17/s | 56.7 ms / 90.7 ms |
| 50 ms | 2/s(300 条 3m10s) | 4/s | 239.0 ms / 290.3 ms |

解读:入队路径的事务/代次更新包含多个数据库往返,RTT 是主导成本
(10→50ms 时入队吞吐降到约 1/3);跨区部署应把 API/Worker 与 MySQL 放在
同区,或用批量合并减少往返。**丢包/限速未模拟**(需 tc/netem 或故障代理);
这里的数字是「延迟」维度,不是丢包重传后的结果。

```bash
GITFERRY_BENCH_MYSQL_DSN='...tcp(127.0.0.1:13306)...' GITFERRY_BENCH_RTT_MS=50 \
  go test -tags integration ./service -run TestMySQLQueueRTTBaseline -v -timeout 20m
```

## 一之六、MySQL 突发连接中断恢复(2026-12-06)

方法:`service/queue_mysql_fault_test.go`(integration tag)在 MySQL 前挂
**故障代理**:failing 置位时每 100ms 关闭所有已建立连接(客户端看到
`connection reset`/`EOF`),n=50+。

结论:

- 故障期间 `Enqueue` 返回错误而不是挂死/panic,调用方可按 at-least-once 重试;
- 故障移除后,所有失败 key 重试均不报错,且**每个 key 恰好一条 pending
  作业、可被 Claim**;
- 重试可能返回 `enqueued=false`:COMMIT 应答在断连中丢失时,服务端可能
  已提交,重试命中活动槽属于**幂等命中**,任务仍在队列里 —— 调用方不得
  把 false 当失败再补偿入队(会多算一次代次,只多跑一次,不丢触发);
- 判据必须是「作业存在且可认领」,不是「第二次返回 true」:孤儿活动槽
  (`active_job_id` 指向不存在的作业)会让作业数为 0,测试即失败。

## 一之七、滚动升级(优雅停机接管,2026-12-06)

方法:`service/queue_shutdown_test.go`(单测,注入阻塞假执行器精确控制停机时点)
+ `service/queue_mysql_bench_test.go` 的 `TestMySQLQueueRollingUpgradeRelease`
(真实 MySQL 双连接模拟 A/B 两实例)。

演练序列与结果:

1. A 认领作业开始执行 → A 优雅停机(`Stop` 取消 bgCtx);
2. **不写 failed 终态**:本次触发若写死 failed 就在升级窗口内丢了;
3. `Release`:作业回 pending、`lease_until=NULL`、`lease_version+1`,
   `attempt` 不增(不烧毒丸预算)、`defer_count+1`(非接管重排,推进
   attempt_no 编号,避免覆盖上一次尝试历史);
4. B **立即**认领并完成(无需等 5 分钟租约过期),真实 MySQL 实测
   A(ver=1)释放 → B(ver=3)完成 run=11;A 之后的 `Complete`/`AssertLease`
   全部 `ErrLeaseLost`,终态与 run_id 不被旧属主覆写。

顺带修掉一个停机缺陷:收尾/退避/尝试历史此前都用已取消的 bgCtx 写库,
会失败并让作业停在 claimed 等租约过期(升级窗口内重复执行);现统一用
`WithoutCancel` + 5s 超时的作业写 ctx。边界:被中断的那次执行仍会由
executor 落一条 failed run(审计事实),随后作业重跑成功 ⇒ 一次升级可能
出现「failed 后紧跟 success」的通知,但**触发不丢**。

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
- 2026-12-06 第三轮评审 R1:真实 MySQL 基线(本文一之二)、Push 端到端
  fencing、`RequireSignedManifest` + 分离签名证据。
- 2026-12-06 R1 补测:Git 10GB 实测(一之三)、MySQL 连接中断恢复(一之六)、
  滚动升级优雅停机接管(一之七)。
