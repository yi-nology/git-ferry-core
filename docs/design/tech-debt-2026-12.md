# git-ferry-core 四模块架构审查:技术债清单

> 来源:2026-11-29 外部评审收编(issue git-ferry-core#62,2026-12-01 执行)。
> 每条债都有代码实证(文件与行号),按优先级排序,可直接拆 issue。
> 审查范围:Sync Engine(executor + execution_job)/ 调度与恢复
> (scheduler/retry/runwatch)/ History Sync(mirror/history)/
> Backup-Restore(bundle_ops/manifest/dr_service)。
>
> **2026-12-06 消化进度**:TD-1 已由 `BackupRequireManifest`(#78)关闭;
> TD-12 已由 R0 的 Run 快照修复关闭;TD-5/6/7/9/11 已在 core v0.72.0 实现;
> TD-2 已在 core v0.73.0 实现(`backup_meta_dir`);TD-4 采用「直跑由 run
> 记录承担」口径并在代码声明;TD-10 已加启动告警(现实现默认落用户缓存
> 目录的专属子目录)。**仅剩 TD-3(SDK atomic push 协同)与 TD-8(公平性,
> 需生产分布观察,非缺陷)。**TD-3 已收口:第一步多 ref `--atomic`
> (core v0.74.0/SDK v1.6.0);第二步目标端条件强推 `--force-with-lease`
> (core v0.75.0/SDK v1.7.0)——已知目标 SHA 时做目标端 CAS;多分支
> 逐 ref 条件强推在 core v0.76.0/SDK v1.8.0 补齐(要求所有目标 SHA 已知
> 且后端支持多 ref lease;SDK v1.9.0 起 gogit 亦支持)。残余(首次推送/
> allow 策略未取远端导致 SHA 未知时退回 `--force`)已在 core v0.79.0
> 收口:`resolveLeaseExpectations` 推送前按分支 fetch 补齐期望值——目标端
> 存在 ⇒ lease CAS;确认不存在 ⇒ 协议级 create-CAS(old-oid=zero 由服务端
> 校验);不可达 ⇒ fail-closed 中止。强推形态只剩「逐 ref CAS」与
> 「遗留后端裸 --force + create-CAS」两种。**仅剩 TD-8(公平性,需生产
> 分布观察,非缺陷)。**

## P0(下轮优先)

### TD-1 ✅ manifest 验签门在「清单缺失」时放行 —— 删除清单即绕过验签

- **现象**:`RestoreBundle` 的恢复门(`service/backup_service.go:92` checkRestoreGate)在 `backup-manifest.json` 不存在时放行(存量兼容注释)。攻击者拿到写权限后**先删清单再换包**,验签门形同虚设;Merkle 完整性与 HMAC 签名两道防线都被同一次删除绕过。
- **位置**:`service/backup_service.go:93-101`(ErrNotExist 分支 return nil)。
- **影响面**:备份可恢复性论证(#59 验收「验签失败的备份包拒绝恢复」)依赖清单存在;清单可删 = 门的语义是「有清单才保护」。
- **重构方案**:配置开关 `BackupRequireManifest`(默认 false 过渡一个版本,下个 breaking 版默认 true)——清单缺失直接拒绝恢复;同时 manifest 落盘路径与备份目录分离(见 TD-2)后,删备份目录不再连带删证据。
- **工作量**:0.5 天。

### TD-2 ✅ 清单/演练历史/审计与备份同目录同权限

- **现象**:manifest(`executor/manifest.go` manifestFileName)、演练历史(`service/dr_service.go:258` drillHistoryPath → `<backupDir>/drill-history.jsonl`)与备份包同目录。能写备份目录的主体(无论是服务还是攻击者)同时能改写或删除完整性证据。审计哈希链(operation_logs)在 DB 侧,是唯一异位的证据面。
- **位置**:`service/dr_service.go:258`、`executor/manifest.go:39`(manifestFileName 常量所在构造)。
- **影响面**:评审「不可变备份」段的核心威胁模型(GitFerry 被攻破时备份与证据同生共死)。#59 的签名缓解了「改写」但没缓解「删除」。
- **重构方案**:manifest 与 drill-history 支持独立目录配置(`BackupMetaDir`,默认仍是 backupDir 以兼容);写入走 append-only + 远端扇出(backup_destinations 已有 s3/webdav 形态可复用,object-lock 留待存储层)。
- **工作量**:2 天。

### TD-3 ✅ 队列模式的 fencing token 未随 push 传播(#37 自留口子)

- **现象**:`executeJob`(`service/queue.go:181-195` 注释)明确声明:取消 context 是协作式停手,不构成互斥证明;push 系统调用进行中信号不保证生效。目标仓库侧的条件写入(「token 未变才放行」)超出现有 repository 层能力,两实例对同一目标 push 的脑裂窗口由 lease 过期时序兜底,而非证明性互斥。
- **位置**:`service/queue.go:181-195`(#37 边界声明)、`repository/execution_job_repository.go`(lease_version 全套 fencing)。
- **影响面**:分布式部署 + 长推送(大仓首同步)时,理论上存在旧属主与接管方先后写同一目标分支的窗口;#57 矩阵验证了 fencing 拒旧属主收尾,但 push 本身的原子性靠 git 后端。
- **重构方案**:go-git-platform SDK 层 push 带 atomic hint(ref 级 CAS,部分远端支持 atomic push);core 侧把 `LeaseVersion` 注入 push 的环境标记,接收侧(gitserve)可选校验。分两步:先 SDK atomic(1 天),再端到端 token 校验(2 天)。
- **工作量**:1-3 天。

## P1

### TD-4 ✅ 直跑路径(非队列模式)没有尝试历史

- **现象**:`execution_attempts`(#55)只在 `executeJob`(队列派发)写入;`RunTaskAsync`/`RunTaskWithTrigger` 直跑路径(service/task.go)没有 Start/Finish。durable_queue=false 的部署答不了「这个任务今天跑了几次、每次多久」——只有 run 记录(业务结果)。
- **位置**:`service/queue.go`(startAttempt/finishAttempt 仅队列路径)、`service/task.go:241-252`(直跑收尾)。
- **影响面**:单机部署的观测面窄于分布式部署;直跑与队列的执行语义可对比性下降。
- **重构方案**:直跑路径引入轻量「attempt 记录」——或明确定位:直跑是单实例模式,attempt 历史由 run 记录 + last_status 承担,文档声明口径(0.5 天);或给直跑补 attempt 写入,job_id 用 run_id 复用(1 天)。
- **工作量**:0.5-1 天。

### TD-5 ✅ RPOReport / ListBundles 每请求全量列目录

- **现象**:`RPOReport`(`service/dr_service.go:206`)每次调用 `executor.ListBundles(dir, "")` 全量列目录 + stat;DR Dashboard(#58)每次渲染都跑。10k bundle 时每请求 O(N) stat;`knownTaskPrefixes` 每次全量拉任务表(上层有 MaxPageSize 截断,任务超上限时前缀映射不完整)。
- **位置**:`service/dr_service.go:206-253`、`service/dr_service.go:288`(knownTaskPrefixes)。
- **影响面**:备份规模增长后的 API 延迟;任务数超分页上限时 RPO 归组可能不精确(已有降级注释)。
- **重构方案**:ListBundles 结果做 TTL 缓存(备份写入路径主动失效);knownTaskPrefixes 分页拉全(key 游标)。合计 1 天。
- **工作量**:1 天。

### TD-6 ✅ cleanup 三路径(BackupKeep 轮转 / retention 清理 / protected 锁定)口径分散

- **现象**:轮转在 `executor/bundle.go`(rotateBundles,按文件名时间戳排序)、retention 清理在 `service/backup_service.go`(CleanupExpiredBackups,按 ModTime)、metadata/metadata-restore 清理在同函数内另行 WalkDir。三处对「什么算旧」用了两种判据(文件名字典序 vs ModTime),且 metadata 子树没有 BackupKeep 概念。
- **位置**:`executor/bundle.go:118-168`、`service/backup_service.go:136-240`。
- **影响面**:时钟回拨/文件复制保留 mtime 时两种判据可能不一致;运维推理「这份备份为什么被删/没删」要读三处代码。
- **重构方案**:统一删除决策器(single decision function):输入 (name, modTime, keep, retention, protected, legalHold) 输出 (delete/skip+reason),三处调用同一函数,理由进审计。1.5 天。
- **工作量**:1.5 天。

### TD-7 ✅ 签名密钥与备份同权限可见(config 内)

- **现象**:`BackupSignKey`(#59)存在 config;能读 config 的主体能重签篡改后的 manifest。评审威胁模型「GitFerry 本身被攻击」下,HMAC 签名把「篡改可检测」升级为「可拒止」,但对持有 config 的攻击者仍可绕过。
- **位置**:`model/config.go`(BackupSignKey)、`service/backup_service.go`(checkRestoreGate 消费)。
- **影响面**:对抗性场景的残余风险;正常运行场景(运维误删/磁盘损坏)已足够。
- **重构方案**:签名密钥外部化(KMS/Vault 插件点;或至少支持 `BackupSignKeyFile` 挂载独立 secret,权限与 config 分离)。签名算法可平滑换 HMAC→非对称(公钥验证私钥签名),验证侧无密钥即可验。1-2 天(密钥文件形态先做)。
- **工作量**:1-2 天。

## P2

### TD-8 🟡 派发器批量语义:单轮 claim batch 串行执行,公平性未建模

- **现象**:`dispatchOnce`(`service/queue.go:110-139`)每轮取 ListPendingIDs(batch=8)逐个 Claim 后 `executeJob` 异步执行——作业间无优先级(cron/手动/webhook 同权),单任务被合并触发的追赶作业与首发作业同权。容量基准(#57)显示派发吞吐不随深度衰减,公平性未成为当前瓶颈。
- **位置**:`service/queue.go:110-139`。
- **影响面**:大规模多租户场景下的尾延迟;当前单租户部署无感。
- **重构方案**:ListPendingIDs 支持按 trigger 权重排序(SQL ORDER BY CASE);观察生产分布后再决定是否引入。0.5 天(排序)+ 持续观察。
**观察面已备(2026-12-07,core v0.77.0)**:等待时长直方图 + 退避/接管/
毒丸/完成计数已埋点,先用生产数据判断是否存在长尾等待,再决定是否引入
优先级(避免无数据改调度)。
- **工作量**:0.5 天。

### TD-9 ✅ execution_attempts 与作业清理的生命周期错位

- **现象**:作业本体 7 天清理(`jobFinishedRetention`),尝试历史 30 天(`jobAttemptRetention`)——**孤儿尝试行**:作业删除后 ListJobAttempts 仍可查(按 job_id),但 job 本体(结果、代次)已不可查,「这次尝试属于哪次同步」需要靠 run_id 反查,而毒丸路径 run_id 为空。
- **位置**:`service/queue.go`(两个 retention 常量)、`repository/execution_attempt_repository.go`。
- **影响面**:审计窗口与作业窗口错位的可解释性;表大小可控(30 天线性)。
- **重构方案**:口径二选一——同生命周期(审计要求 30 天时作业也留 30 天);或 attempts 增加 task_key 冗余列,作业删除后仍可按任务聚合查询。后者 0.5 天。
- **工作量**:0.5 天。

### TD-10 ✅ History Sync 的 apply 工作目录默认临时目录

- **现象**:`HistoryWorkDir` 为空时落到系统临时目录(`service/history_channel_service.go:1344`);文档已建议持久目录,但默认值下系统清理临时文件会删掉「apply 之后待 push」的产物(代码注释自己声明了这个风险)。
- **位置**:`service/history_channel_service.go:1344`。
- **影响面**:默认配置下的产物丢失窗口;显式配置的用户不受影响。
- **重构方案**:默认值改为工作目录下子目录(如 `<dataDir>/history-work`),或启动时检测临时目录配置并告警。0.5 天。
- **工作量**:0.5 天。

### TD-11 ✅ 时钟源单点:lease/调度全依赖 DB 服务器时钟

- **现象**:lease_until / next_fire_at / retry not-before 全部以 **DB 服务器时钟**为唯一时间基准(各实例把本地 now 写入 DB)。#57 验证了 ±30s 偏差安全,但 DB 时钟本身漂移(VM 暂停/NTP 失步)没有监控面——所有实体会一致地做出错误判断。
- **位置**:全租赁面(lease/CAS 调度/退避)。
- **影响面**:低概率高影响;当前靠基础设施 NTP 保障。
- **重构方案**:健康检查加 DB-vs-local 时钟偏差探测(>5s 告警);1 天。
- **工作量**:1 天。

### TD-12 ✅ outbox 快速路径投递与派发器重复投递窗口

- **现象**:finishDirectRun 快速路径投递成功后标记 published;崩溃在「投递后、标记前」⇒ 派发器 30s 宽限期后重投(at-least-once 契约)。#55 的 consumer 级确认把重投语义做得更细,但 legacy 订阅者(SubscribeRuns)在重投时会收到**无 Run 快照**的事件(派发器路径 Run=nil),快速路径有快照——同事件两次投递形态不一致,订阅方必须按 run_id 自取。
- **位置**:`service/events.go`(deliverOutboxEvent 重投路径注释已声明)、`service/delivery.go`。
- **影响面**:消费方契约理解成本;无正确性问题(重投契约文档化)。
- **重构方案**:派发器重投时也加载 Run(仅 run.completed 主题;现有 legacy 路径已加载,差异只剩 durable consumer payload)——统一为「始终带快照」。0.5 天。
- **工作量**:0.5 天。

## 已确认不是债(评审项的裁定)

| 评审疑点 | 裁定 | 证据 |
|---|---|---|
| 队列实现正确性 | 已闭环:#36 generation coalescing / #37 lease fencing / 毒丸预算分账(defer/attempt) | repository/execution_job_repository.go 全套 CAS;#57 矩阵 5 注入 |
| 事务边界 | run+outbox 同事务;queue 收尾单事务代次结算 | service/task_service.go CompleteRun;execution_job settleCompletedGeneration |
| 锁竞争 | 进程内 KeyedGate + 分布式 distlock 双层;良性繁忙退避不烧毒丸预算 | service/concurrency.go;queue.go Reschedule |
| 错误路径 | 四值语义(#56)把「不知道」与「失败」分离;fail-closed 纪律贯穿(policy/lock/verify) | executor/outcome.go;policy_engine.go |
| outbox 闭环 | #38 直跑闭环 + #55 consumer 级确认 | service/events.go;delivery.go |
| AI 裁决边界 | 无 AI 自动解决路径;scrub 规则确定性 + mandatory 强制人工 + 全程留痕 | mirror/scrub.go;残留中止(mirror.go) |

## 建议拆单顺序

P0 三条各立单(TD-1/TD-2 一个安全系列,TD-3 归 SDK 协同);P1 里 TD-6(删除决策器统一)与 TD-5(缓存)合并成一个「备份操作面收敛」单;其余按迭代消化。每单验收 = 本清单对应条目的「重构方案」落地 + 回归测试。

## 2026-12-20 深扫新增留档(有意保留,非缺陷)

> 来源:2026-12-19/20 两轮深度改进扫描(core 未覆盖区:credential/DR/queue
> 深层/repository/model/tpl/config)。均已核实并裁定,按"风险 vs 改动面"
> 有意保留,非遗漏:

| 项 | 现状与风险 | 保留理由与再启动条件 |
|---|---|---|
| 冷备加密/上传流式化 | `EncryptFileWithSuffix`/`FanoutUpload`/`putViaHTTPJSON` 整文件读内存(GB 级 bundle OOM 尖峰;`fileSHA256` 已流式,同链其余面未跟) | HTTP-JSON 是**信封协议**(内容整体进 JSON)、S3 SigV4 整 body hash —— 流式需分片/预读方案,半改更危险;触发条件:单 bundle 实际 ≥1GB 出现 OOM/尖峰告警时专项做 |
| 元数据迁移 CR 通道幂等 | `migrateCRs` 无 migration_mapping/无 pending 占位 —— 每次非 dry-run 全量重建目标侧 CR;与 Issue 通道(身份键+映射+绝不静默再建)分叉 | feature 级;触发条件:CR 迁移进入实际使用、或迁移中途崩溃重跑出现重复建单时,复用 `migrationMappingStore`(object_type=cr)对齐三件套 |
| outbox 公平性(=TD-8) | 维持 🟡:无受众老化闭环(7 天)已加,队头永久占位消除,但单轮 claim batch 串行的公平性仍需生产分布数据 | 不变 |
