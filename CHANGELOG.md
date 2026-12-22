# Changelog

本项目遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/) 与 [Semantic Versioning](https://semver.org/lang/zh-CN/)。

## [v0.87.1] - 2026-12-22

### Fixed

- **平台 API URL 推导兼容带 scheme 的实例地址**：`GetAPIURL` 现在会先拆分
  `instance_url` 中的 `scheme://` 并清理末尾 `/`，裸主机仍默认补 `https://`；
  显式 `http://` 自建实例保留原 scheme。修复传入 `https://gitlab.example.com`
  时拼出 `https://https://gitlab.example.com/api/v4` 的坏 API URL，并补全
  SaaS 实例/带 scheme/带尾斜杠/HTTP 实例的回归测试。

## [v0.87.0] - 2026-12-22

### Improved

- **回扫目标漂移告警补全**：sweep/convergence 对已映射对象（label / milestone /
  issue / issue_comment / pull_request / cr_comment / release / protected_branch /
  member）检测「源自上次收敛未变（mapping 指纹一致）但目标内容已偏离」的真实目标侧
  漂移，产出 `target_drift <type>/<key>: ...` 告警并随 `migration.drift` outbox 外发，
  随后仍按源收敛修复；第二次无漂移回扫不重复告警/不重复发 outbox。
  （项目设置 `setting` 普通字段漂移仍按源直接修复并计数，不单独产出告警行。）
- 新增/更新 sweep 漂移回归测试（目标篡改 -> 告警并修复 -> 幂等二次回扫写零告警）。

## [v0.86.0] - 2026-12-22

### Changed

- **三方依赖全量升级到最新兼容版**：`github.com/oekit/pkg` v0.85.0 → v0.87.0、
  `github.com/oekit/concurrency` v0.52.0 → v0.54.0、`github.com/oekit/logx`
  v0.16.0 → v0.18.0、`github.com/oekit/gormx` v0.19.0 → v0.21.1、
  `github.com/oekit/redisx` v0.24.0 → v0.26.0、`github.com/oekit/metrics`
  v0.5.0 → v0.7.0、`github.com/oekit/core` v0.23.1 → v0.24.0、
  `github.com/yi-nology/go-git-platform` v1.18.1 → v1.20.0、
  `github.com/yi-nology/go-gongfeng` v0.7.3 → v0.7.4、
  `gitlab.com/gitlab-org/api/client-go/v3` v3.70.0 → v3.70.1。
- **适配 oekit/pkg v0.86 移除 API**：`mirror/history/merge.go` 的
  `stringx.Contains` 改用标准库 `slices.Contains`（行为不变）。

### Improved

- **触发窗 LocalStore 关停**：采用 oekit/pkg v0.87 `kv.LocalStore.Close(ctx)`
  （幂等、等待清扫 goroutine 退出），注册进 Service lifecycle shutdown——单机
  `Service.Stop()` 不再遗留常驻 sweep goroutine。
- **Parity 源 Release 列表缓存**：`checkSourceMissingObjects` 与
  `checkReleases` 共用一次 `ListReleases`（Parity 热路径少一次外部 API 往返）。
- 随 SDK v1.20.0 获得 ETag 回放头净化与 `HmacValidator` 算法白名单（sha384 支持，
  sha1/sha224 fail-closed）等上游修复。

## [v0.85.1] - 2026-12-21

### Fixed

- **修复 v0.85.0 CI lint 失败**：迁移元数据 parity 去掉多余的 `fmt.Sprintf("body mismatch")`（S1039）；
  `fakeMigrationMetadata` 删除未使用的 `callCount` / `releaseCount` 测试 helper（unused）。

### Changed

- **三方依赖全量升级到最新兼容版**：`github.com/yi-nology/go-git-platform`
  v1.18.0 → v1.18.1、`github.com/yi-nology/go-gongfeng` v0.7.2 → v0.7.3、
  `github.com/go-openapi/go-yaml` v0.0.7 → v0.0.8、`github.com/go-viper/mapstructure/v2`
  v2.5.0 → v2.6.0；`GOWORK=off go test ./...` / `go vet ./...` 全绿。

## [v0.85.0] - 2026-12-21

### Added

- **仓库搬迁双写 M2 元数据双写**（设计 `git-ferry/docs/design/migration-dual-write-design.md`）：
  - **模型与 schema v27/v28**：新增 `migration_waivers`（唯一键 `(repo_id, category, key)`）
    与 `migration_repos.event_watermark`；v28 将 `campaign_id` 纳入 `migration_mappings`
    身份唯一键（五元组，重迁移/跨源实例同名仓库互不复用旧映射）并移除冗余单列索引；
    `migration_mappings` 对象类型扩至元数据对象
    （`issue_comment` / `cr_comment` / `release` / `wiki_page` / `label` / `milestone` /
    `protected_branch` / `member`）；`ValidateMigrationMetadataTypes` 校验 11 类及依赖
    （`issue_comment`→`issue`、`cr_comment`→`pull_request`；空列表仍为纯 Git 双写）。
  - **元数据种子/收敛引擎**：按依赖顺序种子 label / milestone / issue+评论 / MR+评论 /
    release / settings / protected_branch / member（issue 与 MR 按源 IID 交错）；
    `pending → converged` 映射断点续跑与目标对象收养；merged MR 映射为 closed 并补
    幂等镜像说明；draft MR 降级为非草稿、系统备注跳过、release assets 不复制、
    description 无法清空等降级说明入 run 摘要/报告；`wiki_page` 经托管任务
    `SyncTask.SyncWiki` 承载；成员按 `member_map`/同名兜底在双写期设 `read`，目标
    查无用户降级跳过且不留失败映射。
  - **持久事件流水线**：webhook 接收 hook 入队 `migration_event_jobs`（`(repo_id,
    event_id)` 唯一）+ 按 `event_watermark` 的补偿扫描器；worker CAS 认领/租约/退避
    重试/耗尽（`exhausted`，单作业事件 2m、回扫 30m 超时与租约；停机归还认领且不扣
    尝试次数）；`WithMigrationWorkerEnabled` 生命周期选项（默认随 `NewService` 启动，
    随 `bgCtx`/`wg` 停机回收）。
  - **周期回扫与删除传播**：`SweepMigrationRepo` / `scheduleDueMigrationSweeps`
    （活动锁串行、跳过已有活跃回扫）；修复目标侧人工漂移、推进 `metadata_watermark`；
    源删除按 `propagate_deletes` 关闭目标 issue/MR、删除评论/备注/release，其余对象
    （label/milestone/protected_branch/member）仅告警；sweep 摘要区分 drift `warnings`
    与 `degraded`（degraded 不触发 drift outbox）。
  - **元数据 Parity 与豁免**：逐类型内容/指纹/映射对齐检查与 issue/MR IID 对齐
    （`iid` 不可豁免）；`unsupported` 警告（`system_notes`、`draft/*`、
    `release_assets/*`、`wiki/refs`）；`Add/List/DeleteMigrationWaiver` 将可豁免类
    `fail` 转 `warn`（`mapping/iid/refs` 禁止豁免），verify 与 cutover 最终门禁共用
    同一校验入口。
  - **cutover 元数据闭环**：冻结后重跑完整 Parity（含豁免）作为最终门禁；启用目标前按
    已收敛 `member` 映射恢复源当前角色（两阶段计划、失败确定性补偿回 `read`、映射
    成员缺失时 fail-closed 回滚）；仅在角色恢复与 `target_writable` 持久化均成功后
    发布 `migration.parity_passed`；cutover 中最终 Parity 异常/未通过、成员角色恢复
    失败、`target_writable` 持久化失败时发布 `migration.parity_failed`（归档失败、
    `source_frozen_at` 持久化失败、最终同步失败仅回滚，不发布 outbox）。
  - **Outbox**：新增 `migration.parity_passed` / `migration.parity_failed` /
    `migration.drift` 主题并持久化 `outbox_events`（`TaskKey="migration:<campaign_key>"`、
    `RunID=0`）。边界：core 分发器尚无迁移主题分支、壳层通知未接线，当前仅落库。
  - **Service 与错误分类**：新增 `ListMigrationRepos` / `GetMigrationRepo`、
    `SweepMigrationRepo`、豁免方法与 `ErrMigrationConflict` 分类；`AddMigrationRepo` /
    `PrepareMigration` 拒绝同一源仓被多个非终态活动绑定；prepare 在 Git 种子前初始化
    `event_watermark`（首次创建 webhook 时与 `source_webhook_id` 原子初始化；重试保留
    含合法 0 在内的已初始化水位，历史事件不回放，种子期间事件由扫描补齐）。
  - **依赖与测试**：依赖 `go-git-platform v1.18.0`（`IssueComment.System`；发版时升级
    `go.mod`，开发期经 `go.work` 联调）。新增 schema v27、 waiver/event-job 仓储、
    元数据指纹/Parity、种子/事件/回扫/worker/豁免/cutover 角色恢复测试。

### Fixed

- **最终评审修复波**：cutover 改为活动级两阶段启用（全部仓库冻结收敛并通过门禁后，
  先统一恢复成员角色再统一持久化 `target_writable`；任一失败用脱钩 ctx 把已提升成员
  降回 `read`、撤销可写标记后再回滚，补偿失败标 `failed` 并保持源仓冻结），人工
  `RollbackMigration` 同样先把目标成员重置为只读；冻结后最终门禁前执行全量元数据
  收敛与删除传播；Parity 新增 source-missing 映射目标状态检查、`exhausted` 作业门禁；
  事件 worker 改为逐条 just-in-time 认领并加 `owner+attempt` 认领围栏，事件作业按活动
  锁与 sweep/cutover 串行；模糊失败收养排除已被其它映射占用的目标编号；merged/closed
  MR 的 source branch 已删除时降级 `iid_mismatch` 而不是让 prepare 永久失败；
  `callback_url` 支持 `{repo_key}` 占位符替换，多仓活动缺占位符在 prepare 拒绝。

### Changed

- **移除 M1 `metadata_types` 拒绝闸门**：非空列表经 `ValidateMigrationMetadataTypes`
  校验后启用 M2 元数据双写；非法类型或缺依赖仍按校验错误（400）拒绝。

## [v0.84.0] - 2026-12-21

### Added

- **仓库搬迁双写 M1 基座**（设计 `git-ferry/docs/design/migration-dual-write-design.md`）：
  活动/仓库对/运行/元数据事件作业模型与 schema v25；`migration` 包阶段状态机与
  Git refs Parity；Service 活动 CRUD、prepare（预检 + 建目标仓 + 托管 SyncTask +
  源仓 webhook/规则接线）、verify、cutover（冻结/最终追平/门禁/回滚）。
  M1 仅支持 Git 双写：`metadata_types` 非空时 Prepare 明确报错（M2 启用元数据）。
- **搬迁错误分类与幂等/回滚不变量**：新增 `ErrMigrationInvalid` 校验类哨兵，
  `Classify` 归入 validation（壳层回 400），not-found 分类对齐；prepare 重试
  幂等（复用同一 SyncTask / 源仓 webhook / 规则，不产生重复）；cutover 归档
  失败 fail-closed 终止、最终门禁失败自动回滚、回滚失败标 `failed` 不静默。

### Fixed

- **审计哈希链尾锚**（core 深扫 P2）：保留期清理物理删链头后
  `VerifyAuditChain` 会永久误报 prev_hash mismatch（清理删光全部行反而
  显示完好）——新增 `audit_chain_meta` 链尾锚（migration v26，
  `CreateChained` 同事务更新），校验改三段判定：链头被保留期裁剪降级为
  OK+说明、剩余链仍验内部连续性、空表+锚报 broken（证据丢失可检出，
  与 history 通道/演练链同口径）。
- **MarkStuckFailed 终态守卫**（P3）：mirror/history 的两段式收尾 UPDATE
  缺 status 复核——Pluck 与 UPDATE 之间正常完成的 run 会被覆盖成 failed
  （history 变体还会打断审计链 entry_hash）；谓词补
  `status IN (pending, running)`，与 webhook 单语句版同口径。
- **reconcile-once 纳入优雅停机**（P3）：`TriggerReconcileOnce` 的异步
  goroutine 落库面纳入 `wg`——此前不在停机等待面里，可在 DB 关闭后继续写。

## [v0.83.0] - 2026-12-20

### Added

- **登录限流新增仅用户名维度**（P2b，安全深扫）：`user` scope 与
  `user_ip` 同款指数退避（1s→60s 封顶）——`user_ip` 的键含 IP，而 IP 可
  被 `X-Forwarded-For` 伪造（缺省信任 0.0.0.0/0），攻击者每次换 XFF 即
  重置计数；仅用户名维度不受 IP 轮换影响，对已知用户名的爆破在用户名
  维度就被拦住。成功登录同时清 `user` 与 `user_ip` 两行。
- **`server.trusted_proxies` 可信代理网段**（P2b）：CIDR 列表，由壳层
  解析后注入 hertz `SetClientIPFunc`——配置了才解析 `X-Forwarded-For`/
  `X-Real-IP`；空 = 只信直连对端（安全默认，不再沿用 trust-all）。
  非法 CIDR 拒绝启动。反代/Ingress 部署必须配置，否则限流与审计看到的
  全是代理 IP。
- **审计日志保留期清理**（R5-1）：`operation_logs` 此前无任何保留期，
  表无界增长；随 `sync.history_retention_days` 同口径清理（legal_hold
  时跳过）。清理走 created_at 覆盖索引 + Go 侧比较 + 按主键分批删。

### Fixed

- **审计日期过滤补 created_at 索引**（R5-1）：两段式过滤的候选扫描与
  保留期 DELETE 此前都是全表扫描。

## [v0.82.1] - 2026-12-20

### Fixed

- **单边界日期窗口滤空回归**：只传 StartDate 或只传 EndDate 时另一半为
  零值 time，零值当界把整个窗口滤空（shell audit-stats `days=1` 场景
  实测抓到）；零值边界改为无界。

## [v0.82.0] - 2026-12-20

### Added

- **webhook min_interval 触发窗共享化**：新增 `service.TriggerWindow`（单机 =
  进程内 `kv.LocalStore` TTL+LRU 上界；配 redis = `SET NX EX` 原子占窗，跨
  副本共享同一窗口）——旧实现 `lastTriggerTime sync.Map` 是每副本独立的，
  N 副本部署下同一 repo:task 的窗口被复制 N 份，实际触发频率 = 配置值的
  N 倍；共享后语义回到「全局 MinInterval」。受理失败走 `Release` 回滚窗口
  （同窗口内下一次 webhook 仍可立即重试，旧语义保持）。redis 故障 fail-open
  放行 + 告警留痕（限流是尽力而为的节流，事件丢失代价高于偶发双触发）。
  故障注入矩阵新增第 6 条：双副本各自独立 redis 客户端共享同一窗口。

### Changed

- **占窗原子化**：旧「先查再记」两步在并发 webhook 下有竞态（两请求同时
  过窗），收敛为原子占窗（redis 单命令；进程内互斥锁合成原子）。
- **触发窗清理收敛**：旧 `cleanupTriggerTimes` 周期 janitor（10 分钟全扫）
  职责并入实现内部（LocalStore 自带清扫 / redis TTL 自动过期）。

### Fixed

- **审计日期过滤时区错位**（真实生产缺陷，TZ 矩阵实测）：日期窗口在
  Go 侧换算 UTC 绝对界后仍绑回 SQL 字符串比较——sqlite 存储=T 分隔本地
  偏移，绑参数=UTC 空格格式，非 UTC 时区下午起「当天」过滤恒查空
  （TZ=UTC 绿 / TZ=Asia/Shanghai 红的判别性复现）。修复走既定稳健模式：
  非时间谓词 SQL 筛候选（ID+created_at），窗口比较 Go 侧真实时刻，
  当页按 ID 取行；日期仍按本地墙钟日界（用户语义）。非法日期参数
  fail-fast 报错（旧实现静默当无过滤）。

## [v0.81.0] - 2026-12-20

### Added

- **用户角色批量查询**:`AuthService.EffectiveRoles(userIDs)`(配套
  `RoleBindingRepository.GetGlobalByUsers`)——列表页一条 IN 查询,
  逐人 EffectiveRole 的 N+1(上限 200 行 × 每行 1-2 条)收口;
  语义与单条版一致(无绑定或 rank 0 ⇒ readonly)。

### Changed

- **冷备加密 fail-closed**:密钥已配置但加密失败 ⇒ 中止扇出上传——
  旧实现只记错误后继续,把**明文** bundle 推上 S3/WebDAV/Azure
  (fail-open),违背「配置了保护却拿不出保护 ⇒ 中止」的签名同款口径。
  附判别性测试(不可读源文件触发,加密路径失败不得进入上传环节)。
- **审计日志时间窗口对齐 UTC**:日期过滤在 Go 侧换算成 UTC 绝对界再绑定
  (写侧 TruncateDBTime 存 UTC)——裸日期字符串按本地墙钟比较会把
  00:00-08:00(CST)的记录错记到前一天;today/week 统计与 CountSince
  同口径;终点改「次日 0 点前」开区间(`<= 23:59:59` 会漏末秒记录)。
- **LIKE 搜索转义补全**:审计/仓库搜索的 `ESCAPE '\\'` 子句补上
  (sqlite 的 LIKE 无缺省转义符,`\%` 变成字面反斜杠+通配符);用户搜索
  的通配符注入(搜 `%` 全表命中)一并堵上。
- **演练哈希链追加互斥**:API 单次演练与 cron 计划演练并发(或多实例
  各领不同计划)时,「读链尾→追加→写锚点」跨调用序列会让两条记录共用
  同一 PrevHash ⇒ 链校验误报篡改;进程内 mutex 序列化。批量演练的
  落链错误聚合浮出(cron 路径此前静默丢报告)。
- **模板库原子写**:templates.json 改 tmp+rename(对齐壳层同款)——
  直写覆写在中途崩溃留半截 JSON ⇒ 模板库变砖(NewService 起不来)。
- **outbox 无受众事件老化闭环**:待发布超 7 天仍无受众 ⇒ 按无订阅者
  闭环留痕——无人订阅的部署里告警事件(演练失败/RPO 违约/对账漂移)
  永久滞留,表无界增长,且最老 100 条按 id 序永久占满扫描窗口
  (ListDue ORDER BY id LIMIT 100),后续事件(含崩溃恢复重投)全量饥饿。

## [v0.80.0] - 2026-12-19

### Added

- **历史同步执行记录回收（reaper）**：新增 `HistoryService.RecoverStuckHistoryRuns`
  与周期任务（10 分钟间隔、1 小时阈值，仿 mirror/webhook 同类）——apply/
  push/rollback 受理行在崩溃/SIGKILL 后卡在 running，审计页永远显示
  「N 条执行中未入链」；回收成 failed 后可人工重试。这些行没有 EntryHash、
  入链前本就在链外，回收零链破坏。`MarkStuckFailed` 的时间比较在 Go 侧做：
  sqlite 存储用 RFC3339+本地偏移（`T` 分隔），查询参数却绑定成 空格+UTC，
  SQL 字符串比较必然错位（实测：本地 cutoff 匹配 1 条、UTC cutoff 匹配
  0 条）；候选行按状态索引小列筛 ID、内存比时间、按 ID UPDATE，
  sqlite/MySQL 口径一致。mirror 的 `MarkStuckFailed` 同款隐患一并收口。
- **通道锁无限续期**：`lock.NewChannelLocker`（mirror/history 跨实例互斥
  统一构造）取消缺省 10×TTL 续期上限——超长操作（超大仓镜像/多 tag 批量
  移植）中途上限一到 watchdog 静默停续，锁过期，另一实例 TryLock 成功 →
  同通道并发执行（哈希链分叉/互相覆盖远端/产物互踩）。TTL 30 分钟只是
  崩溃兜底；附判别性测试（TTL 300ms 缩比窗口，上限选项被删即红）。

### Changed

- **多分支人工放行逐条兑现**：`Executor.push` 返回 `[]PushApproval`
  （Branch+TargetRef），推送成功后逐条消费——旧实现多分支分歧循环里逐支
  覆盖，一次 push 用掉 N 放行只兑现最后一支，其余残留 `force_push_approvals`
  未消费（目标侧 SHA 巧合回退时可被复用，「一次性放行」契约被破坏）。
- **分支列举故障如实传播**：多分支 push 在列本地分支失败（仓损坏/目录缺失/
  超时）时返回 `list local branches failed`；旧实现静默吞掉后误报
  "no local branches match"，真实故障被伪装成配置问题，pushStage 按可重试
  错误白烧重试。`listLocalBranches` 同时透传调用方 ctx（旧实现硬编码
  `context.Background()` 脱离取消面，失锁/停机后仍可独跑最长 15s）。
- **webhook min_interval 触发闸门**：受理**成功**才记时间戳——旧实现
  Store 先于 runTaskFn，入队失败（DB 抖动/队列未接线）也占掉窗口，
  同 rule 后续正常触发在窗口内被静默 skip。
- **投递退避单源**：`deliveryBackoff` 收敛到 `retry.SaturatedBackoff`
  （30s 起指数、封顶 10 分钟，attempt 口径与手写版逐位一致）。
- **auth janitor 并入统一告警面**：裸 `go func` 改 `async.GoSafe`
  （panic 走 recover+告警，与 Service 其余后台 goroutine 同口径，
  CleanupExpiredSessions 一次 panic 就击穿进程的口子补上）。
- **历史移植内容管线去重**：计划索引用 map（O(1) 查，替代逐文件线性扫，
  千文件级 plan O(N²)→O(N)）；planApplyGroups 与 Apply 主循环对同一文件
  各跑一遍完整内容管线（读 blob+身份改写+gofmt+痕迹清理）的旧实现改为
  算一次、缓存复用。
- **依赖**：go-git-platform v1.13.2→v1.15.1（GitLab client v3.70 的
  Error() nil panic 修复——GitLab 同步路径真实受益；go-git v5.19.5 packfile
  流式修复——大仓镜像/克隆受益；oekit/pkg v0.83.0、gitea sdk v1.6.0、
  go-gongfeng v0.7.1、x/crypto v0.62.0 随 MVS 带入）。

## [v0.79.1] - 2026-12-14

### Changed

- **收敛到 oekit 现成实现**：健康建议的排序与截断改用 `slicex.TopK`
  （优先级升序、名称升序的判据单源，全局最多 8 条）；作业状态写入与失锁
  断言使用的「Detached + 有界超时」ctx 改用 `async.DetachedWithTimeout`
  （与手写的 `WithoutCancel`+`WithTimeout` 等价，语义单源）。

## [v0.79.0] - 2026-12-14

### Added

- **强推 lease 期望值补齐（TD-3 残余收口）**：新增
  `resolveLeaseExpectations`——`git_force` 推送前对期望值缺失的 ref 按分支
  `fetch` 目标端补齐：目标端存在 ⇒ 逐 ref lease CAS；确认不存在 ⇒ 协议级
  create-CAS（old-oid=zero 由服务端校验）；目标端不可达 ⇒ fail-closed 中止。
  「SHA 未知 ⇒ 裸 `--force`」路径不再存在。附集成测试
  （`executor/lease_resolve_test.go`）与 tech-debt 文档收口。

### Changed

- **结构化推送判决（SDK v1.11+ PushReport）**：推送失败错误上携带逐 ref
  判决——策略/hook/受保护分支拒收（rejected）与目标已前进（conflict）分开，
  `ClassifyError` 不再把受保护分支拒收误判为分歧（诊断不再引导开启 force）；
  多 ref 失败优先用推送当时的逐 ref 快照判定 partial（up-to-date 计入达成），
  报告不可用时回退目标端探测；wiki 分支的非快进判定同源。
- **字符串工具单源化**：`truncate`/`firstLine` 收敛到 `pkg/strutil` 与
  `oekit/pkg/stringx`（截断回退到 rune 边界，不再产生非法 UTF-8 尾字节）；
  镜像标签拆分改用 `stringx.SplitCSVNonEmpty`（引号内逗号不再拆错）。
- **组织/星标分页口径**：两处手写「短页即末页」改 `sdkrt.EachBounded`，
  服务端压小页大小时不再静默漏数据；无进展/预算保护与全仓分页单源一致。
- 多 ref `--force-with-lease` 不再做后端能力断言（SDK v1.13.2 两后端恒
  支持），旧的「能力不足整体退回裸 force」兜底删除。

### Fixed

- **大 bundle 哈希内存尖峰**：`fileSHA256` 改为 `encoding.Sha256Tee` 流式
  单遍哈希，冷备清单扫描/恢复验签不再把整个文件读入内存（GB 级 bundle
  从 O(文件大小) 降为常量缓冲）；摘要值不变。

## [v0.78.1] - 2026-12-14

### Changed

- **依赖全量升级（一轮）**：oekit 系列全线前移——pkg v0.71.0→v0.82.0、
  concurrency v0.44.0→v0.51.0、core v0.22.0→v0.23.1、gormx v0.16.2→v0.17.1、
  redisx v0.19.0→v0.20.2、logx/metrics/tracing 子模块同步；
  go-git-platform v1.9.0→v1.13.2（平台 client 认证/分页/限流修复）；
  golang.org/x/{crypto,net,tools,mod,text} 与 otel v1.48 前移。
- **依赖全量升级（二轮）**：modernc sqlite v1.62.0→v1.64.0（C 引擎仍 3.54.1）、
  libc v1.82.10→v1.83.2、memory v1.13.0→v1.13.2；go-openapi 生态 v0.30 重组；
  mattn/go-sqlite3 v1.14.22→v1.14.55；gitlab client v3.65.0；x/exp 前移。
- go 指令升至 1.27.5（go-git-platform v1.13.2 的最低要求）。

### Fixed

- 账本状态判定跟随内核弃用指引：`invocation.Known` 调整为 `State.Valid`
  （行为与词表逐字一致，issue #697）。

## [v0.78.0] - 2026-12-07

### Added

- **按任务的尝试历史查询（TD-9 收尾）**：新增
  `Service.ListTaskAttempts(taskKey, limit)`（`attempts == nil` / 空 key
  空集安全）。作业本体 7 天清理后仍可按任务看尝试历史，毒丸路径
  `run_id` 为空也能查；壳层对应 `/api/v1/ops/task-attempts`。

### Fixed

- **RPO 缓存及时生效**：`RecordRecoveryPoint`（冷备成功回调）现在立即
  `invalidateRPOCache` —— 新 bundle 在下一次 RPO 调用就可见，不必等 10s
  TTL；索引落库失败也失效（文件事实优先）。

## [v0.77.0] - 2026-12-07

### Added

- **执行队列可观测指标（TD-8 观察面）**：新增
  `gitferry_execution_job_wait_seconds`（入队→认领等待时长直方图）、
  `gitferry_execution_jobs_deferred_total`（执行权被占退避）、
  `gitferry_execution_jobs_requeued_total`（租约过期接管）、
  `gitferry_execution_jobs_poisoned_total`（毒丸）、
  `gitferry_execution_jobs_completed_total{status}`（succeeded/failed）。
  这些是判断派发公平性是否需要优先级的数据基础，不改变调度行为。

### Changed

- **gogit 多 ref 条件强推**：SDK v1.9.0 把 gogit 的 `SupportsMultiRefForceWithLease`
  改为 true（经 go-git `RequireRemoteRefs` 实现多 ref 旧值期望）——多分支
  条件强推在 native 与 gogit 两个后端都生效。仅 SHA-1；64 位期望值仍
  fail-fast。core 无需改逻辑（能力探测自动生效）。

## [v0.76.0] - 2026-12-07

### Added

- **多分支逐 ref 条件强推**：强推路径现在为每个目标分支收集推送前 SHA，
  当**所有**目标 ref 都有期望值且后端支持多 ref lease（native）时，
  一次 push 携带逐 ref `--force-with-lease` —— 任一远端 ref 期间被推进
  即整体拒绝。gogit（go-git 结构只带一个 lease）或任一 SHA 未知时退回
  `--force`（保护降级为 non-fast-forward/事后探测）。
- 依赖 `go-git-platform` `v1.7.0` → `v1.8.0`（`SupportsMultiRefForceWithLease`
  能力探测）。

## [v0.75.0] - 2026-12-07

### Added

- **目标端条件强推（TD-3 第二步）**：单分支强推且已知推送前目标 SHA 时，
  改用 `PushOptions.ForceWithLease`（等价 `git push --force-with-lease`）——
  检查后到 push 前目标被他人推进 ⇒ 目标侧拒绝覆盖，不再无条件 `--force`。
  目标 SHA 取自分歧检查（无分歧路径与 backup_on_demand 现在也返回目标 SHA）。
- 依赖 `go-git-platform` `v1.6.0` → `v1.7.0`（`ForceWithLease` 能力 +
  oekit/concurrency v0.44.0 传递升级）。

### Fixed

- 远端不认识 `--atomic` 时（native 返回 `ErrAtomicPushUnsupported`）降级
  为非原子推送重试一次，不把能力缺失当业务失败；多 ref 失败后的逐 ref
  探测逻辑保持不变（半推仍会被识别）。

### 边界

- 多分支强推 / 目标 SHA 未知（首次推送、`force_push_policy=allow` 未取远端）
  仍退回 `--force`：只有一个 `approvalTargetRef` 可用，逐 ref 期望值待后续。

## [v0.74.0] - 2026-12-07

### Added

- **多 ref 推送原子化（TD-3 第一步）**：`pushRefs` 在「多 ref + 后端支持」
  时自动请求 `PushOptions.Atomic`（native ⇒ `git push --atomic`）——
  一次推送里的所有 ref 全成功或全失败，消除「A 分支已更新、B 分支被拒」
  的部分成功窗口。gogit 后端无跨 ref 事务：通过可选接口
  `SupportsAtomicPush()` 探测后不请求（避免 SDK fail-fast），保持逐条更新。
- 依赖 `go-git-platform` `v1.3.0` → `v1.6.0`（原子推送 + 能力探测，含
  GitLab client 传递升级）。

### 边界

- 目标端 token CAS 仍不存在：`--atomic` 保证一次请求的多 ref 全有或全无，
  但「旧属主与接管方先后两次 push」的目标端互斥仍需服务端配合（TD-3
  第二步：fencing token 随 push 传播 + 接收侧校验）。

## [v0.73.0] - 2026-12-06

### Added

- **备份元数据目录（TD-2）**：新增 `backup_meta_dir`
  （`GIT_SYNC_BACKUP_META_DIR`）。清单 `backup-manifest.json` 与演练历史
  `drill-history.jsonl` 写到该目录，与备份包分离（能写备份目录的主体不能
  连带改写/删除完整性证据）；配合 `backup_signature_dir` 形成三层异位证据。
  空 = 仍写 `backup_dir`（存量兼容）；启动时自动创建目录。
- 恢复/校验从元数据目录读清单（`VerifyManifestAt` / `SaveManifestTo`），
  条目哈希校验仍对备份目录现场重算；异地恢复需同时提供两个目录。

### Changed

- **TD-10**：`sync.history_work_dir` 未配置时启动告警 —— 历史同步产物落
  用户缓存目录，系统清理可能删除待推送产物；生产建议配持久目录。
- **TD-4 口径声明**：直跑路径不写 `execution_attempts`，单实例观测由 run
  记录 + `task.last_status` 承担；逐次尝试历史是队列（多实例）语义。
- `docs/design/tech-debt-2026-12.md`：TD-2/4/10 标记关闭，仅剩 TD-3
  （SDK atomic push 协同）与 TD-8（公平性观察，非缺陷）。

## [v0.72.0] - 2026-12-06

### Added

- **签名密钥文件（TD-7）**：新增 `backup_sign_key_file`
  （`GIT_SYNC_BACKUP_SIGN_KEY_FILE`），优先于内联 `backup_sign_key`，便于用
  secret 挂载并与 config 权限分离。文件不可读/为空 ⇒ 生成与恢复都
  fail-closed，不静默降级为未签名。
- **DB 时钟偏差观测（TD-11）**：健康检查新增 `gitferry_db_clock_skew_seconds`
  指标（DB 时钟 − 本机时钟），偏差 >5s 记 Warn。只观测，不改变 `/health`
  结果（时钟漂移不是重启能修复的状态）。
- **尝试历史按任务聚合（TD-9，migration v24）**：`execution_attempts` 新增
  `task_key` 冗余列，迁移从 `execution_jobs` 回填；新增
  `ListByTask`，作业本体清理后仍可按任务查询（毒丸路径 run_id 为空也能查）。

### Changed

- **备份删除判据统一（TD-6）**：轮转 / 保留期清理 / protected 锁定 /
  legal_hold 共用 `executor.RetentionPolicy.DeleteDecision`，统一按
  ModTime 排名（文件名只作 tie-break）。Keep 与 Retention 同时配置时
  取更严者（只有既超 keep 又超 retention 才删），与配置文档口径一致。
- **RPO 报告 bundle 列表缓存（TD-5）**：`RPOReport` 的 `ListBundles`
  结果按目录做 10s TTL 快照（并发请求共用、防击穿），清理路径主动失效；
  10k bundle 时 Dashboard 不再每请求全量 stat。
- `docs/design/tech-debt-2026-12.md`：标记 TD-1/5/6/7/9/11/12 已关闭。

## [v0.71.0] - 2026-12-06

### Added

- **跨副本共享登录限流（migration v23）**：新增 `login_throttles` 表与
  `AuthService.LoginAllowed/LoginFailed/LoginSucceeded`。进程内 map 在多副本
  部署下可被按副本分摊绕过；改为 DB 共享 IP 分钟失败窗口 + username|ip
  指数退避（1s→…→60s），不需要额外引入 Redis。键只存 SHA256，不落明文
  用户名/IP；MySQL 用 `FOR UPDATE` 串行化同键并发失败。失败行由 auth
  janitor 按 24h 清理。

## [v0.70.1] - 2026-12-06

### Added

- **10GB 仓库基线（实测，R1 补测）**：`executor/git_bench_test.go` 的 ≥4GB
  档改为 `git fast-import` 直写 bare 源仓库（无工作树）+ push 后 bare fetch，
  峰值磁盘约 20GB。10GB 实测 push 17m56s（9.5 MB/s，明显超线性）、
  bare-fetch 6m13s（27.4 MB/s，线性）；4GB push ≈14.0 MB/s / fetch ≈26.5 MB/s。
- **MySQL 突发连接中断恢复测试**：`service/queue_mysql_fault_test.go` 在
  MySQL 前挂故障代理，每 100ms 关闭全部连接；验证故障期 Enqueue 报错不挂死，
  故障移除后每个失败 key 恰好一条 pending 作业且可 Claim。重试
  `enqueued=false` 是 COMMIT 应答丢失后的幂等命中，判据改为「作业存在且可认领」。
- **优雅停机释放（滚动升级）**：`ExecutionJobRepository.Release` 把仍持租约的
  claimed 作业放回 pending 且立即可认领（不增 attempt、不烧毒丸预算，
  defer_count+1 推进 attempt_no）；`executeJob` 在 bgCtx 已取消的中断路径
  改走释放，不再把本次触发写成 failed 终态。真实 MySQL 双实例演练：
  A(ver=1) 停机释放 → B(ver=3) 立即可认领并完成 run=11，A 的
  `Complete`/`AssertLease` 全部 `ErrLeaseLost`。

### Fixed

- **停机时作业收尾写库失败**：`Complete`/`Reschedule`/尝试历史此前使用已被
  `Stop()` 取消的 bgCtx，写入报 `context canceled`，作业停在 claimed 等 5 分钟
  租约过期（升级窗口内重复执行）。现统一用 `WithoutCancel` + 5s 超时的作业
  写 ctx，停机期间收尾/释放/退避都能落库。

### Changed

- `docs/design/capacity-baseline.md`：10GB 由外推改为实测；新增「一之六、
  MySQL 突发连接中断恢复」「一之七、滚动升级（优雅停机接管）」；「尚未执行」
  收敛为仅丢包/限速模拟。

## [v0.70.0] - 2026-12-06

### Added

- **Push 端到端 fencing（R1）**：`ExecutionJobRepository.AssertLease` 只读校验
  owner/status/lease_until/lease_version；队列 worker 把租约断言注入执行 ctx，
  executor 在所有远端 ref/tag 写入前后各断言一次。写前失锁不触碰远端；写后
  失锁即使 push 成功也判本次执行失败，由新属主重跑收敛。非队列直跑无租约 ⇒
  fence 为 no-op。残余边界：go-git 无 force-with-lease，pre 断言到 push 完成
  之间不存在目标端原子 CAS。
- **RequireSignedManifest + 分离签名证据（R1）**：新增
  `backup_require_signed_manifest` 与 `backup_signature_dir`；开启后恢复要求
  清单已签名、密钥已配置、证据目录已配置且「清单哈希 + 签名块」绑定校验通过。
  备份包与清单被同时替换时证据哈希失配即拒绝；配了证据目录但未配签名密钥时
  清单生成 fail-closed。
- **真实 MySQL 与 Git 仓库基线**：integration 用例 + 容量文档实测——
  MySQL 入队 196–429/s；单 worker Claim p50 1.3–3.0ms / p99 2.9–18ms；
  3/5/10 worker 并发 Claim 1,306–3,157/s；同一作业 10 并发恰好 1 胜者；
  租约过期接管与多实例强杀后旧属主 `Complete`/`AssertLease` 双双失锁；
  Push 中断(context 取消)原样上抛。高 RTT 注入（10/50ms）：入队 7→2/s、
  Claim p99 90.7→290.3ms（测试内 TCP 延迟代理）。Git 本地 bare：100MB
  push 41.6MB/s / clone 46.4MB/s，1GB push 26.6MB/s / clone 32.0MB/s
  （10GB 未实测，复现命令已写入文档）。
- **签名恢复演练（端到端）**：真实 bundle + 签名清单 + 分离证据 →
  `RestoreBundle` 成功并校验恢复仓库 HEAD；篡改包/替换清单/未签名清单
  三种路径均拒绝。

### Fixed

- `RecordOperation` 对未装配审计仓储（测试/精简组合）nil 安全：恢复被拒绝
  等 best-effort 审计旁路不再 panic 主流程。

### Compatibility

- 两个开关默认关闭，存量行为不变；`backup_signature_dir` 为可选项。

## [v0.69.0] - 2026-12-06

### Added

- **项目作用域与授权（企业化 E2-P1/P2，migration v21）**：
  - 新表 `projects` / `groups` / `group_members`；迁移保证 `default`（ID=1）存在。
  - `sync_tasks` / `repos` / `mirror_channels` / `history_channels` / `webhook_rules`
    增加 `project_id`（旧数据归入 default）。
  - `ProjectService`：项目/用户组/项目授权 CRUD；默认项目不可归档、key 保留。
  - `AuthService.EffectiveAccess`：全局角色 + 用户直授 + 用户组绑定聚合（同项目取最高）。
  - 任务/仓库/镜像通道/历史通道/Webhook 规则创建默认归属 default；
    任务/仓库列表支持按 `project_id` 过滤。
  - `HistoryChannelDTO` 下发 `project_id`；新增 `GetHistoryTarget` / `GetMirrorTarget` /
    `GetHistoryOverride` 读取器，供壳层/MCP 工具按资源解析项目归属。
  - `ProjectService.MoveResource`：资源搬迁（源项目条件更新 + 目标项目必须 active）；
    `Service.GetProject` 供壳层/工具做归档写冻结检查。

- **审批职责分离（企业化 E3，migration v22）**：
  - `force_push_approvals` 新增 `requested_by`；强推审批记录申请人。
  - `ForcePushStore.Request` 接收申请人；执行器自动请求记为 `system:executor`。
  - `ForcePushStore.Approve` 拒绝申请人自批（`ErrForcePushSelfApproval`），
    已批准请求的幂等短路保持原语义。

### Fixed

- **投递确认改用 `event_deliveries.id`**：此前把 outbox 事件 id 传给
  `MarkResult`，多事件/多消费者交错时确认会落到错误的行（或静默更新
  0 行），事件永远停在 pending。结果写入的 CAS 增加 `attempt` 相等性，
  拦截过期回调覆盖新一轮认领；未命中返回 `ErrDeliveryResultConflict`，
  不再静默成功。
- **outbox 重投携带完整 run 快照**：持久消费者重投此前 `Run=nil`，崩溃
  恢复后的通知缺 run_id/status/error。现在按 RunID 从库恢复；run 记录已过
  保留期时用 outbox 行的 `run_id/status/error_message` 构造最小快照。
- **RPO 统计纳入零恢复点任务**：统计全集改为启用备份（`GitBundle`）的
  任务 ∪ 已有 bundle 的任务；从未产出 bundle 的任务标记
  `no_recovery_point`，以任务创建至今为 RPO 下界参与违约判定，不再从报告
  与告警中消失。RPO 违约告警 payload 同步带该标记。

### Changed

- 依赖升级：oekit 矩阵（core v0.22、pkg v0.70、concurrency v0.43.1、
  gormx v0.16.2、logx v0.14.0、redisx v0.19.0、tracing v0.5.1 及拆分出的
  `tracing/gormotel` / `tracing/redisotel` 子模块）；`go-git-platform`
  v1.3.0。

### Compatibility

- 全部为加法；未指定项目的旧调用方仍落到 default，行为不变。
- v22 为加列迁移，存量强推审批记录 `requested_by` 为空，不追溯。

## [v0.68.0] - 2026-12-05

### Added

- **身份与会话（企业化 E1）**：`users` / `role_bindings` / `auth_sessions` /
  `api_keys` 四张表与 `AuthService`（migration v20）。
  - 本地密码 Argon2id（PHC）、全局角色绑定、bootstrap 首管理员。
  - 服务端会话：32B token 只存 SHA-256、滑动/绝对过期、单条/全量吊销、
    每日 janitor 清理。
  - API Key：归属用户、role 钳制（不高于 owner）、过期/吊销/last-used。
  - OIDC JIT：按 `issuer|sub` 幂等建/查用户（issuer 可空），角色以本地绑定为准。
- 审计真实身份：`operation_logs` 增加 `actor_user_id` / `actor_source` /
  `request_id`；`ComputeEntryHash` 条件扩展，旧行哈希链仍可验证。

### Compatibility

- 全部为加法；旧壳不读写新表，可先升级 core。
- 环境变量 API Key / scoped key / 内网自定义鉴权不受影响。

## [v0.67.1] - 2026-12-01

### Fixed

- **策略闸门补 RunTaskAsync 入口(#60 收口,真机 E2E 抓出)**:sync 域闸门
  此前只接 RunTaskWithTrigger(cron/webhook),壳层 TaskRun/Retry/Rebuild
  全走 RunTaskAsync ⇒ 全局 deny run 照常受理且零评估留痕。现两条入口
  统一过闸(不变量:任何受理入口都过闸);deny 的触发在入队分支前拦截,
  不得进队列;auto_retry 双路此前只有一路过闸的不一致一并消除
  (冻结窗口内 retry 停手,排程行留痕)。

## [v0.67.0] - 2026-12-01

外部评审收编系列(2026-11-29)第一批四阶段中前三阶段全部落地:
P0 可靠性收口 + P1 差异化 + P2 企业级,含 migration v16-v19。

### Added

- **execution_attempts 尝试历史 + event_deliveries 消费者确认(#55,R2 收尾,
  migration v16)**:
  - 逐次尝试历史:`Claim` 记 Start(running),每条出口收尾 Finish——
    Complete→succeeded/failed、繁忙退避→deferred、失锁→lost、
    reaper 补收→lost/poisoned;`ListJobAttempts` 任一作业可列完整
    尝试历史(attempt_no/worker/起止/结果)。
  - outbox「已投递」升级 consumer 级:`SubscribeRunsDurable(name, fn)`
    具名持久消费者,两步 CAS 重试协议(claim 单胜者→投递→MarkResult),
    30s 指数退避封顶 10min,8 次预算耗尽⇒exhausted 人工可见终态;
    行落库⇒进程重启后延迟重试仍生效;事件级发布语义升级为
    「全部受众闭环才发布」(#38 契约不变)。
  - 观测:gitferry_event_deliveries_pending/exhausted 指标、
    OpsTodo delivery:stuck、DeliveryHealth/ResetExhaustedDeliveries API。
- **R3 故障注入矩阵验收 + 容量基准(#57)**:
  - 五条注入做成可重复集成测试(`TestFaultMatrix_*`):Worker SIGKILL/
    Redis 不可用(fail-closed+队列纯 DB)/DB 瞬断(不丢不重)/时钟偏移
    ±30s(四子场景)/网络分区(旧 Worker 三写路径全拒)。
  - `docs/design/multi-instance-verification.md`(矩阵+判据+替身边界);
    容量基准三档实测(100/1k/10k:入队 8.9k→21.7k/s、派发 ~11.8k/s
    不随深度衰减、续租 ~15µs、10k 作业 DB 增长 ~5MiB),
    `docs/design/capacity-baseline.md` + `scripts/capacity_baseline.sh`。
- **DR 演练周期化 + DR 指标一次取回(#58,migration v17)**:
  - `drill_schedules`:任务级/全局级演练计划,调度复用 next_fire_at
    CAS 抢占(#40 同型);`Sync.DrillCron` 配置驱动全局计划;
    结果三态落排程行(success/failed/skipped)。
  - 失败告警:outbox `dr.drill_failed` + `SubscribeDrillFailures`
    (壳层接 octopus,与对账漂移同构)。
  - `DRDashboard()` 一次调用取回恢复就绪度六面:Protection Coverage/
    RPO 实测/Restore Verification(含哈希链校验)/实测 RTO
    (只取成功演练耗时,无成功演练显式为空)/Schedules 状态。
- **统一策略引擎(#60,migration v18)**:
  - `policy_sets`:scope 唯一(global/platform:<key>/task:<key>)+
    递增版本;继承链解析确定性(task > platform > global,exact > 通配)。
  - `EvaluatePolicy`/`EnforcePolicy` 单源入口:allow/deny/require_approval
    三态;`policy_evaluations` 留痕可回放(谁在何时以什么策略版本批准/拒绝);
    评估失败与规则损坏 fail-closed;变更入审计哈希链。
  - 三域接线:sync=RunTaskWithTrigger / publish=executePublish /
    restore=RestoreMetadata;RBAC 管身份、策略管操作条件。
- **发布流水线验证型步骤(#61)**:
  - Dependency Validation:改写后 go.mod 声明/import 路径/require 与
    新身份的一致性校验,不一致清单带文件:行号,非空即中止;
  - Build Validation 结果进报告(`BuildValidated`;TypeCheckGate 语义级
    门禁继续阻断);
  - License/SBOM 报告附加项(DetectLicense 关键词识别 + git-ferry-sbom/1
    模块清单);`Options.RequireLicense` 可配置阻断(默认报告不阻断)。
- **备份安全强化(#59)**:
  - manifest v2 签名(HMAC-SHA256,`Sync.BackupSignKey` 独立于加密密钥,
    覆盖不含签名字段的规范化 JSON——篡改可自洽但造不出合法签名);
  - 恢复验签门:RestoreBundle 前签名验证(验不了=fail-closed)/清单条目
    与 SHA256 比对/拒绝入审计哈希链;
  - 保留期锁定 `Sync.BackupProtectedDays`:窗口内文件轮转与过期清理
    都拒删并留痕(与 LegalHold 全量冻结互补);
  - VerifyBackupManifest 报告带 SignatureVerified。
- **四模块架构审查技术债清单(#62)**:`docs/design/tech-debt-2026-12.md`
  ——12 条债(P0×3/P1×5/P2×4)每条带文件:行号实证与重构方案;
  附「已确认不是债」裁定表防下轮重报。

- **分发组——一源多目标的一等实体(#54 core 数据层,migration v19)**:
  - `distribution_groups` + `sync_tasks.distribution_group_id`:组是
    拓扑声明与状态聚合视图,成员任务仍是普通 SyncTask(可独立触发);
  - 组创建一次操作展开 N 个成员任务(任一成员失败整体回滚);
  - `GetDistributionGroupStatus` 一次查询聚合全组(last_status/漂移/
    目标平台/healthy-degraded-disabled-unrun 计数/成功率);
  - 组删除 = 成员解绑保留;`AddDistributionTarget` 增量扩拓扑。

### Changed

- `RequeueExpired` 返回值扩展:`(requeued, poisoned int64, expiredIDs,
  poisonedIDs []uint, err)`(尝试历史补收;调用方需对齐签名)。
- `RotateBundles`/`rotateBundles` 增加 protectedBefore 参数(保留期锁定)。
- `RestoreRequest` 新增 `Operator` 字段(恢复域策略留痕)。
- `RestoreBundle` 恢复前置清单门(无清单存量库放行,缺席可见)。
- go.mod:`golang.org/x/mod` 转 direct(modfile 解析)。

### Migration

- v16:`execution_attempts` + `event_deliveries`(全新表)。
- v17:`drill_schedules`(全新表)。
- v18:`policy_sets` + `policy_evaluations`(全新表)。

## [v0.66.0] - 2026-11-30

### Added

- **run 结果四值语义(#56)**：`partial` / `unknown` 落 run 记录并与对账联动。
  - **聚合单源** `executor/outcome.go`：`AggregateRunStatus`——nil→success、
    `ambiguousError`→unknown、`partialPushError`→partial、其余→failed；
    标记可穿透 oekit Wrap 链（双层嵌套单测钉住）。
  - **push 阶段两类标记**：连接层中断（reset/broken pipe/EOF/timeout/ctx
    掐断）→ ambiguous；多 refSpec 被拒后**逐 ref 探测**目标端（复用
    remote tracking ref 比对）证实 `0<pushed<total` → partial。
  - **unknown 自动对账**：落库时经可选接口 `ReconcileTriggerer` 触发
    `TriggerReconcileOnce`（入队即返，复用 `ReconcileTask+recordReconcile`
    的 upsert/outbox 事实链，60s 超时）——不盲目重试。
  - **重试决策**只放行真 failed：unknown=先对账不盲重试，
    partial=不整体重跑（失败步骤细粒度重放另行走步骤级入口）。
  - **统计口径**：health 新增 `run_partial`/`run_unknown` 计数，
    `fail_streak` 只数 failed（partial/unknown 冻结既不累加也不洗白）；
    `OpsTrends` 按日与汇总两层加 Partial/Unknown，不进 Failed。

### Changed

- `model.StatusPartial` / `model.StatusUnknown` 常量（string 列，无 migration）。
- `RetryTracker.ShouldRetry` 对 unknown/partial 返回明确 reason。

## [v0.65.0] - 2026-11-30

### Added

- **任务列表 `search` 关键字过滤**：`FindFiltered` 新增 `search` 参数，
  按任务名 LIKE 子串匹配（`escapeLikePattern` 转义 `%`/`_`/`\`，用户输入的
  通配符按字面处理，不会变成全匹配）；`TaskService`/`Service` 两层透传，
  空串 = 该维度不过滤。对齐壳层契约——同步任务页搜索框一直在发
  `?search=`，此前因契约缺失被 hertz 静默忽略、搜索形同虚设
  （与 `status` 当年的契约漂移同款）。测试覆盖命中/叠加/空串/通配符
  字面量四路反向验证。

## [v0.64.0] - 2026-11-28

### Changed（第三轮升级红利收编）

- **semaphore watchdog 收编 distlock 单源**：并发闸的槽位续期改由上游
  `distlock.WithSemaphoreAutoRenew` 承担（瞬时错误重试、槽丢即退并告警），
  删掉仓内自写的续期循环；`MaxAutoRenew(-1)` 不设上限——长任务的槽不得
  在任务中途因安全网到期被放弃，生命周期由 release 对称收口。
- **锁/槽收尾的 ctx 解耦解锁**：依赖 redisx ≥ v0.16.7 的 Unlock/Release
  内部自解耦取消 ctx（WithoutCancel + 3s 有界），调用方直接透传请求 ctx
  即可，删掉仓内 `normalizeCtx` 等 WithoutCancel/超时外包 workaround。
- **后台域裸 goroutine 收编 `async.OrBackground`**：与 oekit/concurrency
  的 panic 收编口径对齐，自写 recover 模板删除。
- **分页查询 tiebreaker**：仓库分页加稳定次序键，深翻页不再受并发写入
  扰动（同 offset 重复/漏行）。

## [v0.63.0] - 2026-11-19

### Changed（查询窗口与批量化）

- **`RepoRepository.BatchUpdateRepoMeta` 改分块 CASE WHEN 单语句更新**：
  此前事务内逐行 UPDATE，盘点几百个仓库会发几百条语句；现在每 100 个仓库
  一条 UPDATE，仍走列白名单，密钥/加密列不受影响。
- **版本矩阵执行历史加窗口上限**：`MirrorRunRepository.FindAllByChannelLite`
  改为 `FindRecentByChannelLite(channelID, limit)`，`GetMirrorVersions` 只归并
  最近 2000 条执行记录（矩阵只取每 tag×target 的最新状态），避免长通道历史
  把整表读进内存；抵达窗口时打告警日志。
- **新增跨任务最近运行查询**：`SyncRunRepository.FindRecentTerminalLite` /
  `TaskService.ListRecentRuns` / `Service.ListRecentRuns`，一次查询取回最近一批
  已结束 run 的轻量列，供轮询型观察器替代「逐任务查历史」的 N+1。

## [v0.62.0] - 2026-11-19

### Changed（Repository ctx 传播，第二轮：后台域）

- **队列/outbox/待补跑/延迟重试/对账/恢复点 Repository 全部接收
  `context.Context`**：
  - `ExecutionJobRepository`：Enqueue/ListPendingIDs/FindByID/Claim/
    RenewLease/Reschedule/Complete/RequeueExpired/CountPending 及内部
    代次结算/追赶作业 helper。
  - `OutboxEventRepository`：CreateInTx/ListDue/MarkPublished/
    MarkPublishedByRun/CountUnpublished。
  - `PendingTriggerRepository`：Upsert/Claim/ClaimAll/List。
  - `RetryScheduleRepository`：Create/ClaimDue/MarkDispatched/Reschedule/
    Cancel/CancelForTask。
  - `ReconcileRepository`：Upsert/Get/ListDrift/ListUnknown/ListAll。
  - `RecoveryPointRepository`：Create/ListByTask/GetLatest/DeleteByIDs/
    DeleteByFileName/CleanupOlderThan。
- **服务层统一传 `s.bgCtx`**：后台循环/队列/outbox 在进程关停时（bgCtx
  取消）会真正中断进行中的 DB 操作，不再等语句自然结束。
- **破坏性变更（v0.x 允许）**：上述 repository 方法新增首参
  `context.Context`；外部直接调用方需同步。

### Migration

- 无 schema 变更。

## [v0.61.0] - 2026-11-19

### Fixed

- **任务结束后续租不再误报失锁**：`executeJob` 关闭续租信号后等待
  `renewLeaseLoop` 真正退出，再 `finishRun/Complete`。否则 Complete 把状态
  改成 succeeded 后，正在进行的 `RenewLease` 会因条件不满足返回
  `ErrLeaseLost`，误报「续租发现已失锁」并取消一个已完成的执行。
- **非 durable_queue 模式的延迟重试不再有丢失窗口**：`retryDispatchOnce`
  在非队列模式改为独立 goroutine 内**同步执行** `RunTaskWithTrigger`，
  执行结束/确认受理后才关闭排程；此前 `RunTaskAsync` 返回即 `MarkDispatched`，
  进程在 goroutine 创建 run 前崩溃会让排程已关闭、重试永久丢失。预检失败
  （任务不存在/禁用/忙）仍按原语义取消或退避；真正执行失败视为重试已发生，
  交给 runwatch 按 run 链继续。
- **镜像通道锁释放顺序**：先释放远端锁、再释放本地 gate，消除「本地已可进、
  远端锁仍在本实例手里」导致新请求被误报「另一实例正在执行」的窗口。

## [v0.60.0] - 2026-11-19

### Changed（Repository ctx 传播，第一轮）

- **`repository.base` 的通用 CRUD 全部接收 `context.Context`**：
  `create/batchCreate/getByID/getByCondition/update/updateInTx/updateFields/
  deleteByID`；nil ctx 统一归一为 `context.Background()`。
- **主读路径已接请求 ctx**（请求取消/超时会真正中断 DB 查询）：
  - `SyncTaskRepository.FindByKey/FindAll/FindByKey/FindFiltered/FindAllForExport`
  - `SyncRunRepository.FindByTaskKey/FindByTaskKeyAndRunID/FindRunSummary/
    FindRecentLimit/FindRecentByTaskKey/FindLatestByTaskKeys/
    FindLastBackupSuccessBatch`
  - `RepoRepository.FindAll/FindByKey/ListWithFilter`
  - `PlatformRepository.FindByKey/FindByID/FindAll`
  - 对应服务：任务列表/详情/历史、仓库列表/详情、平台详情/列表、健康评分、
    趋势聚合、策略导出。
- **`DetectDrift` 预算耗尽快速返回**：ctx 已过期时直接返回「未检查」报告，
  不再先查库等 deadline exceeded（repository 开始尊重 ctx 后的必要行为对齐）。
- **破坏性变更（v0.x 允许）**：上述 repository 读方法新增首参
  `context.Context`；外部直接调用方需同步。

### Migration

- 无 schema 变更。

## [v0.59.0] - 2026-11-19

### Changed

- **卡死恢复改批量 UPDATE**：webhook `MarkStuckProcessingFailed` 与 mirror
  `MarkStuckFailed` 单条 UPDATE 替代「读整行（payload/Steps/Report 大字段）→
  逐行回写」，恢复路径不再搬运大 JSON。
- **版本矩阵瘦查询**：`FindAllByChannelLite` 只取矩阵需要的列，不加载
  `Steps`/`Report`；长通道历史的矩阵视图内存占用显著下降。
- **漂移检测解析复用**：`resolveDriftRepos` 一次解析源仓/目标仓与两端平台，
  `prepareDriftRepo` / `fetchDriftBothSides` 不再各自重复查询（单任务最多
  5 次重复 repo/platform 查询）。
- **批量删仓**：新增 `RepoService.DeleteRepos` / `Service.DeleteRepos`——一次
  查询 + 一次 DELETE + 每个受影响平台只刷一次计数，返回删除数与被忽略的
  不存在 key；壳层 `BatchRepos` 改走该入口。

### Removed（零引用清理；v0.x 允许）

- `ForcePushApprovalRepository.Count` / `PendingExists`
- `TemplateRepository.Count`
- `RecoveryPointRepository.ListAll`
- `MirrorRunRepository.FindAllByChannel` / `FindByChannelAndTargetAndTags` /
  `FindStuckRuns`
- `WebhookEventRepository.FindStuckProcessing`
- `model.NormalizeAuditHashInput`

## [v0.58.0] - 2026-11-18

### Fixed

- **组织镜像重跑幂等**：`BulkMirrorOrg` 建仓前按 `clone_url` 复用已有目标仓
  （新增 `RepoRepository.FindByCloneURL`），建任务前按
  `(source_repo_key, source_branch, target_repo_key, target_branch)` 去重
  （新增 `SyncTaskRepository.FindByRoute`）；重跑返回 `existing` /
  `task_exists`，不再重复造仓造任务。新增回归测试钉住。

### Changed

- **辅助表清理接线**：`cleanupAuxTables` 把此前零调用的
  `RetryScheduleRepository.CleanupTerminal` 与 `ReconcileRepository.Cleanup`
  接进历史清理循环，按 1000 行/批循环到不足一批，避免 `retry_schedules` /
  `reconcile_results` 只增不减。
- **镜像发布按轮预计算**：新增 `mirrorPublishPlan`，把凭据解密、目标平台
  TLS 查找（`ListPlatforms` + 全部 token 解密）、scrub 规则编译、源仓自毁
  校验从「每 tag 一次」降到「每轮一次」；`ensureTargetRemote` 也只在
  prepare 阶段执行，N 个 tag 不再重复全表加载与 AES 解密。

## [v0.57.0] - 2026-11-18

### Changed（最后一批升级红利）

- **provider 缓存可观测**：新增
  `gitferry_provider_cache_hits_total` / `_misses_total` /
  `_evictions_total` / `gitferry_provider_cache_size`，健康检查顺带刷新
  `sdkrt.Manager.Stats()`（无需额外后台循环）。
- WebDAV 上传 URL 改用 `pathx.JoinURL`（统一 base/path 拼接规则）。
- 标注 SDK `GetCommitsBetween` 的 **newest-first** 契约（错误详情取最近 5 条
  依赖该顺序），并修正 divergence 测试里过时的 gogit 共同祖先说明。

## [v0.56.0] - 2026-11-18

### Changed（吃掉升级红利）

- **元数据回灌 overwrite 真正生效**：同名 issue/PR-as-issue 不再只是跳过，
  改为 `UpdateIssue`（标题/正文/标签三态 patch）+ `sdkrt.EnsureIssueState`
  收敛开闭状态；`ErrClearNotSupported` 时退化为保留原标签再更新其余字段。
- **主键列从 schema 取**：`repository/base.go` 用 `gormx.PrimaryKeyColumn`
  替代硬编码 `"id"`，非 `id` 主键模型（ReconcileResult/SchemaMigration）
  不会再被写进 Update 列白名单。
- **UUID/随机令牌收编 oekit/pkg/stringx**：`UUIDv4` / `RandomToken` 替代
  `google/uuid` 与手写 `crypto/rand`+hex；`google/uuid` 直接依赖移除。
- **ctx/sleep helper 收编**：`contextx.OrBackground`、`timex.SleepContext`
  替代手写 nil-ctx 兜底与 `time.After` select。
- **日志凭据脱敏启用 logx v0.12 Filter**：`proclog.Setup` 默认给
  authorization/token/password/private_key 等字段加掩码，新增
  `proclog.ApplySecretFilter` 供宿主二次 SetDefault 后重挂。
- 历史 URL 脱敏补齐 `apikey` / `key` 查询参数。

## [v0.55.0] - 2026-11-18

### Changed（依赖全量升级）

- **oekit**：core v0.15.3 → v0.17.0、pkg v0.52.0 → v0.54.0、
  gormx v0.12.1 → v0.13.1、redisx v0.16.0 → v0.16.4、
  logx v0.11.0 → v0.12.0、concurrency v0.36.0 → v0.39.1、
  metrics v0.4.1 → v0.4.2、tracing v0.4.7 → v0.4.8。
- **yi-nology**：go-git-platform v1.0.0 → v1.0.3、
  go-gitcode v0.17.0 → v0.18.0、go-gongfeng v0.5.0 → v0.6.0。
- 其余可升级依赖（prometheus、x/net、x/tools、modernc、mysql driver 等）
  一并升级；全量 test + golangci-lint 绿。

## [v0.54.0] - 2026-11-18

### Fixed（并发分叉 / 锚点一致性）

- **审计哈希链并发写入不再分叉**：`OperationLogRepository.CreateChained`
  在事务内对链尾做锁定读（MySQL `SELECT ... FOR UPDATE`），进程内再加
  互斥兜底 sqlite；并发写不再各自读到同一链尾产生同 `prev_hash` 的两条
  记录（此前会被 `VerifyAuditChain` 误报篡改）。
- **历史通道链尾锚点与 run 入链同事务提交**：`finishRun` 的
  `UpdateInTx + UpdateLastEntryHashInTx` 原子提交，消除「run 已入链、
  锚点仍旧」导致完好链被误报不匹配的窗口。

### Changed（查询与安全收口）

- **outbox 重投改轻量 run 摘要**：`FindRunSummary` 不再 `Preload Steps`，
  每条事件少一次查询，且不再搬运未使用的步骤明细。
- **通道列表目标批量加载**：`FindByChannelIDs` 一次 `IN` 查询替代逐通道
  查询（默认 50 通道从 51 条降到 2 条）。
- **漂移检测任务上限修正**：显式传 `repository.MaxPageSize(200)`，不再
  因 `DefaultPageSize(50)` 少扫 3/4 的任务。
- **本地 git 回落加正向白名单**：只有 bundle/lfs/for-each-ref/update-ref/
  reset/rev-parse/rev-list/fsck 才允许在 SDK「未列出」时回落；不再仅凭
  SDK 错误文案授权回落。
- **Webhook 规则更新不再无脑重建任务关联**：请求未带 `task_keys` 时走
  `UpdateRuleOnly`，避免改 enabled 也全删重插 rule_task。
- **清单不再猜 TaskKey**：`BuildManifest` 移除按 '-' 切第一段的
  `inferTaskKey`（taskKey 允许含 '-'，必然截错）；归属由 service 用
  最长前缀匹配回填。

## [v0.53.0] - 2026-11-17

### Fixed（数据不丢 / 不误判）

- **outbox 重投不再把 DB 瞬断当「run 已清理」闭环**：`FindByTaskKeyAndRunID`
  统一返回 `repository.ErrNotFound`；`deliverOutboxEvent` 只有该哨兵才判
  abandoned，其它查询错误保留事件下一轮重试（此前任何错误都会永久丢通知）。
- **force-push pending 刷新改条件更新**：新增 `RefreshPending`，只写
  reason/target_ref/created_at 且限定未放行/未消费/未撤销；不再用整行
  `Update` 把并发放行的 approved/consumed_at 覆盖回未审批。
- **历史通道查找失败不再回落 main**：push/rollback 读取通道失败直接
  fail-closed，避免把内容误推到默认分支；仅在通道存在且 TargetBranch
  为空时才用 `model.DefaultBranch`。
- **retry_schedules 条件更新 0 行命中返回 `ErrScheduleLost`**：取消/派发
  竞态不再被日志伪装成「已派发」。
- **schema 迁移顺序不变；无新增迁移**。

### Changed（查询与执行路径收敛）

- `ListPendingIDs` 过滤 pending 态的 `lease_until` not-before：退避中的
  作业不再阻塞队头，派发器不再每轮空试 Claim。
- `RequeueExpired` 只加载毒丸候选（`attempt >= MaxJobAttempts`），重排
  分支仍为单条集合更新，避免大面积故障时把全部过期作业读进内存。
- 策略导出改用 `FindAllForExport`（不分页），不再被列表 200 条上限
  静默截断；`OpsTrends` 改用 `FindRecentLimit`，真正扫描声明的 2000 条。
- `HealthCheck` 在 `sql.DB` 不可用时显式降级，不再 panic。
- git 命令收口去重：service 的 `runGitQuiet` 复用
  `executor.RunGitThroughBackend`，RunRaw 白名单/参数加固不回落规则
  只保留一份实现。
- **健康评分与仓库盘点批量化**：健康评分不再逐任务 Preload steps，
  改为 run 本体并行拉取 + 1 条 `run_id IN (...)` 批量取步骤；
  RPO 最近备份成功改为 `FindLastBackupSuccessBatch`（分组 MAX(id)）。
  仓库盘点改用 `FindLatestByTaskKeys` 一次取全部任务最新 run，
  去掉逐任务 `ListHistory(COUNT+SELECT+Preload)`。
- **Clone Cache 淘汰从 O(N²) 降为 O(N)**：候选条目只按 mtime 排序一次，
  逐条持锁删除并扣减已知条目大小，不再每次删除后重走整棵缓存目录。

### Migration

- v14 热路径复合索引：`execution_jobs(status,lease_until)` /
  `execution_jobs(status,finished_at)` / `outbox_events(published_at,created_at)` /
  `outbox_events(run_id)` / `retry_schedules(status,next_attempt_at)` /
  `webhook_events(status,created_at)` / `recovery_points(task_key,created_at)` /
  `sync_runs(task_key,backup_status)`。
- v15 任务 key 列宽 36 → 64（MySQL `MODIFY`；sqlite 无长度约束）：
  `sync_tasks.key` / `sync_runs.task_key` / `webhook_rule_tasks.task_key`，
  与校验器允许的 64 字符对齐，避免严格模式写入失败或截断碰撞。

## [v0.52.0] - 2026-11-17

### Changed（完整替换：repository 全量 gormrepo 化 + SDK RunRaw 收口）

- **23 个 Repository 全部嵌入 `gormrepo` 基座**：原 7 个遗留 DAO 式
  （execution_job / sync_task / reconcile / migration_mapping /
  retry_schedule / outbox_event / pending_trigger）改用 `base[T, ID]`；
  删除各自的 `db` 字段与手写单条 CRUD / `Save`。
  - `SyncTaskRepository.Update` 由 `Omit("next_fire_at").Save` 改为
    列白名单 `gormrepo.Update`（白名单继续排除 `next_fire_at`）；
  - `ReconcileRepository.Get` / `ExecutionJobRepository.FindByID` /
    `MigrationMappingRepository.Find` 统一走 `getByID` / `getByCondition`
    （查无此条 = `repository.ErrNotFound`）。
- **`ExecutionJobRepository.Enqueue` 删除手写入队 SQL**：改为事务内锁定读
  状态行 + `clause.OnConflict{DoNothing}` 抢占 `active_key` 唯一槽位
  （与 #36 的 generation 合并语义配套）；`AutoRetryChainStats` 的
  `COALESCE(MAX/MIN(id), 0)` 改用 GORM `Order + Limit + Scan`。
- **git 执行收口到 SDK `RunRaw`**：`runGitThroughBackend` / `runGitQuiet`
  以 `gitbackend.NativeGitBackend.RunRaw` 为唯一主路径；仅当 SDK 明确
  返回「子命令不在白名单」时回落本地 git（bundle / fsck / reset /
  update-ref / lfs 等内部命令）。**安全修复**：参数加固拒绝
  （`-c` / `--exec` / `ext::` / 控制字符 / 以 `-` 开头的 ref）不再回落
  ——旧实现会把 SDK 刚拒掉的参数原样交给裸 git 执行。
- 有意保留：`repository.Paginate`（offset 契约，gormx.Paginate 是 page
  制）；`pathx.MatchGlob` 分支匹配（`*` 跨 `/` 的本仓口径，与 SDK
  `branchfilter` 的 path 语义不同）。

### Changed（依赖：go-git-platform v1.0.0 GA）

- **SDK v0.143.0 → v1.0.0**：统一七平台 Git SDK 正式版——四层分层
  （model ← provider ← runtime ← adapter）+ **22 包 / 4216 符号金样冻结**
  （v1 起公共面增删改即红）+ 四域覆盖率门 + 七平台只读巡检矩阵 +
  MCP 六目标分发。版本承诺：v1 起 breaking = major、minor = 能力、
  patch = 修复（见 SDK `docs/VERSIONING.md`）。
- v1.0.0 唯一生产行为修复 `FileOptions.Content` 统一为明文语义
  （gitea/forgejo adapter 内部 base64）——本仓未使用平台文件写 API，
  无消费面变更；本轮仅升版 + 全量回归。

### Fixed（P1 六单：#39/#40/#41/#42/#43/#44）

- **#39 [retry] 冷却期不再吞预算**:`RetryTracker.Decision` 新增
  `Deferred`/`RetryAfter`/`AttemptLimit`——冷却未到返回「可延后 + 剩余
  等待时间」而不是模糊的 `Retry=false`;新增 `retry_schedules` 表
  （`run_id` 唯一、`root_run_id`/`attempt`/`attempt_limit`/`retry_reason`
  落库），冷却期判定先持久化排程，再由 core 延迟重跑派发器按
  `next_attempt_at` 条件认领并触发 `RunTaskAsync(trigger=auto_retry)`。
  重启后延迟重试仍生效，多实例单胜者；预算仍按 `sync_runs` 的
  auto_retry 链计数，排程本身不消耗预算。迁移 v12。
- **#40 [cron] 调度表改为数据库共享视图**:`sync_tasks.next_fire_at` 成为
  唯一事实源；各实例不再维护本地 robfig 表，周期扫描后以单条条件更新
  `UPDATE ... SET next_fire_at=? WHERE key=? AND next_fire_at<=now` 抢占，
  跨实例配置一致，持有者退出后任意实例下一轮接手。配置更新不会用旧快照
  回写 `next_fire_at`（`SyncTaskRepository.Update` 列白名单显式排除）。迁移 v11。
- **#41 [migrate] Issue 迁移身份键改为源编号**:新增 `migration_mappings`
  表，身份键 `(source_platform, source_repo, object_type, source_number)`，
  标题只作展示字段——同标题的多个源 Issue 不再归并。迁移前先查映射：
  命中回填编号 ⇒ 幂等收敛；未命中 ⇒ 先写 pending 占位再创建并回填，
  中断残留的 pending 映射在报告中显式列为未闭环（不静默重建），
  支持断点续迁。迁移 v13。
- **#42 [config] 部署模式 fail-fast**:新增 `mode`（`standalone` 缺省 /
  `distributed` / `worker`）与 `ValidateDeploymentMode`——distributed 必须
  MySQL + `durable_queue=true` + Redis + `mirror_lock_fail_closed=true`；
  worker 必须 `durable_queue=true` 且不得 `execute_jobs=false`；
  非法组合在 `LoadConfig`/`NewService` 启动时报错并指名缺项，同时输出
  启动自检日志。修复 `execute_jobs` 的 envconfig 指针被物化为 false
  （`noinit`），保证「未配置 = 默认执行」。
- **#43 [schema] 迁移锁全 DDL 同连接**:MySQL 路径统一走
  `gormx.RunWithAdvisoryLock`（`db.Connection()` 把 GET_LOCK→迁移→
  RELEASE_LOCK 钉在同一条 `*sql.Conn`），版本表 AutoMigrate 也移入互斥区；
  不再存在连接池换连接导致 RELEASE_LOCK 落空/锁泄漏的形态。补回归测试
  钉住「全部 DDL 在锁回调内」。
- **#44 [reconcile] 错误分类收敛**:新增 `unknown`（401/403/429/5xx/
  超时/解析失败）与 `unsupported`（平台无 CompareCommits）状态；只有
  平台明确 404/410 才归 `source_missing`/`target_missing`，
  CompareCommits 失败不再伪造成 `drift`。`unknown/unsupported` 单独计数、
  单独 outbox 主题 `reconcile.unknown`、`ListReconcileUnknown`，
  不计入漂移率。

### Migration

- v11 `sync_tasks.next_fire_at`（含索引）
- v12 `retry_schedules`
- v13 `migration_mappings`

### Changed（repository 层收编 gormrepo + Save 丢更新防护）

- **`dao` 包 → `repository` 包**：类型 `XxxDAO` → `XxxRepository`
  （Repo 实体为 `RepoRepository`）、构造 `NewXxxRepository`、文件
  `*_dao.go` → `*_repository.go`；服务层局部变量同步
  （`taskRepository` / `repoRepository` 等）。壳层 `internal/corebridge`
  已同步，随 core 升版提交。**破坏性变更**：所有
  `github.com/yi-nology/git-ferry-core/dao` 引用改为 `.../repository`。
- **23 个 Repository 全部嵌入 `base[T, ID]`（内嵌 `gormrepo`）**：通用
  按主键建/读/改/删走 `gormrepo.GormRepository[T, ID]`；按业务键取单条走
  `getByCondition`（查无此条统一 `repository.ErrNotFound`）。
- **全部 `db.Save` 替换**（`grep '\.Save('` 已清零）：
  - 配置实体 Update 走**列白名单**：不写回 `id/created_at/updated_at/
    deleted_at`，且 0 行命中即结束（不再触发 Save 的 upsert 旁路）；
  - `ForcePushApproval.ConsumeApproved` 改「候选行 + `consumed_at IS NULL`
    条件更新」的 CAS：同一条放行不会被并发消费两次；`Revoke` 只写
    `revoked_at/revoked_by`，不会把并发的消费状态覆盖回未消费；
  - `HistoryOverride.Upsert` 更新分支走列白名单；`Template.Save` 改
    `ON CONFLICT` 业务列 upsert；`WebhookRule.Update` 关联替换后按列
    白名单回写；`SyncRunRepository.UpdateInTx` 供「run 终态 + outbox
    同事务」路径使用。
  - 四个特殊语义 Repository（execution_job 的 CAS/原语队列、outbox_event
    的批标记、pending_trigger 的 upsert、reconcile 的复合主键 upsert）
    同样嵌入基座承担单条 CRUD，特化 SQL 保留手写。
- 回归测试：`repository/save_protection_test.go`（不 upsert /
  `created_at` 不被覆写 / 放行只消费一次 / 撤销不覆盖消费状态）。

### Changed（删除兼容层——统一 ErrNotFound + 清理死代码）

- **Repository 查无此条统一返回 `repository.ErrNotFound`**：删除
  `notFoundAsNil` 的 `(nil, nil)` 兼容映射；`service.Classify` 把该哨兵
  归入 404。服务层公开 Get/Find 归一化为领域哨兵（`ErrTaskNotFound` /
  `ErrRepoNotFound` / `ErrPlatformNotFound` / `ErrRuleNotFound` /
  `ErrEventNotFound` / `tpl.ErrNotFound`）。**破坏性变更**：调用方不得
  再用 `obj == nil` 判断缺失，统一
  `errors.Is(err, repository.ErrNotFound)`。
- 删除 `model.InitDB` 旧入口（统一 `InitDBWithPool`，连接池在 Open 时下发）。
- 删除 repository 层已无调用方的冗余查询及其测试：`FindByCloneURL` /
  `FindByPlatformAndRepo` / `FindDefault` / `FindByPath` /
  `FindLatestByChannel`。
- `WebhookRuleRepository.FindByID` 改用 gormrepo `GetOne + Preload`
  查询构建器。
- 保留的**数据格式**兼容（需要数据迁移而非删代码，不属本轮）：
  平台/仓库密文解密失败按存量明文读取、`executor/crypt.go` 旧密文格式、
  schema baseline 存量收敛。

### Changed（深度收编 oekit——配置加载 + 子进程治理 + 小工具）

- **配置加载改 `oekit/core/config`**：`model.LoadConfig` 用
  `config.LoadFile`（YAML → tag 接线）+ `config.ApplyEnvOverlay`
  （env 覆盖 YAML，含显式零值 false/0），删除
  `sethvargo/go-envconfig` 与手写 `yaml.Unmarshal` 分支；新增 YAML 内
  `${VAR}` / `${VAR:default}` 展开能力。
- **子进程治理改 `oekit/pkg/procx`**：3 处 `exec.CommandContext` 全部替换为
  `procx.Command`——ctx 取消/超时时**整棵进程树**终止（含跨组逃逸后代）。
  修复 `post_exec` 脚本 fork 孙子进程时，`WaitDelay` 只能关管道、杀不掉树
  的缺口；git 回落与 lifecycle 漂移检测同轨升级。
- `derefStr` / `containsLine` 手写工具删除，改用
  `oekit/pkg/ptrx.Deref` / `oekit/pkg/stringx.Contains`。
- 依赖变化：+`github.com/oekit/core v0.15.2`；
  −`sethvargo/go-envconfig`（`gopkg.in/yaml.v3` 降为 indirect）。

### Changed（业务日志统一走 oekit/logx）

- 36 个文件的 `log/slog` 调用（Info/Warn/Error/Debug，共 **173 处**）
  改为 `github.com/oekit/logx` 门面；`pkg/proclog` 仍保留 slog ↔ logx
  桥接（`SetDefault` / `Handler` 由宿主进程配置）。
- 生产输出不变：`proclog.Setup` 已把 logx 接到同一个 `slog.Handler`；
  core 单独运行（未调 proclog）时走 logx 默认 std logger（`LOG_LEVEL`
  控级），不再依赖宿主先配置 slog。

### Changed（五件收编——timex/cron / tarx / lifecycle / metrics / tracing / httpjson）

- **cron 表达式解析**：`robfig/cron` → **`oekit/pkg/timex/cron`**。
  调度本身沿用 v0.51.0 的 **DB 共享调度**（`sync_tasks.next_fire_at` +
  条件更新抢占，#40）——`timertask/local` 是单实例本地调度器，与
  「DB 是唯一事实源」的目标冲突，本轮明确不引入。
- **冷备归档**：`archive/zip` → **`oekit/pkg/tarx`**；`sync.backup_format`
  取值 `zip` → `tar`，产物后缀 `.tar` / `.tar.enc`。**破坏性变更**：
  存量 `.zip` 冷备与 `backup_format=zip` 配置不再识别（启动校验直接拒绝）。
- **优雅关停**：`Service.doStop` 改用 **`oekit/core/lifecycle.Manager`**：
  后台 goroutine 先收敛，再按注册顺序关闭 Redis 锁 / 并发器 / DB
  （逐资源超时 + 错误聚合）。
- **指标**：**`oekit/metrics`** 注册 `gitferry_sync_runs_total`、
  `gitferry_sync_run_duration_seconds`、`gitferry_execution_queue_pending`。
- **追踪**：**`gormotel`**（SQL span）+ **`redisotel`**（Redis span）；
  未调用 `tracing.Init` 时 Span 为 noop。
- **出站上传**：手写 `http.NewRequest` + `DefaultClient` →
  **`oekit/pkg/httpjson.DoRaw`**（S3 / WebDAV / Azure；V4/SharedKey 签名
  在 header 钩子内完成，统一 5 分钟超时与限容读体）。
- 依赖变化：+`tracing v0.4.7` / `metrics v0.4.1`；`oekit/core` **v0.15.3**；
  `oekit/pkg` v0.48 → **v0.52**。

## [v0.51.0] - 2026-11-17

### Fixed（durable_queue 数据丢失面之三单，本段随 #36/#37/#38 分 commit 追加）

- **#36 [durable_queue] 执行中到达的触发被合并丢弃**（generation-based
  coalescing）:旧入队 `INSERT ... WHERE NOT EXISTS` 把作业 claimed 期间的
  新提交当作「重复触发」合并丢弃且不记任何待办 ⇒ 作业收尾后同步空窗无上限
  （低频仓库/纯手动触发场景新提交只能等下一次 webhook/cron）。修复:新增
  任务级状态行 `execution_task_states`（每 task_key 一行:desired/completed
  代次 + active_job_id 活动槽），每次触发在**同一事务**里递增
  `desired_generation`——被合并 ≠ 丢弃，代次即待办承接标记；作业携带
  `generation`，收尾在同一事务里 CAS 上推 `completed_generation`、释放活动槽，
  `completed < desired` 时**必须**再入追赶作业（继承 task_key/trigger，携带
  最新代次）——执行中连发 N 次 webhook 全部被承接，最后一次触发对应的提交
  一定被执行，且合并语义保持（N 次执行中触发合并为 1 次追赶，不放大执行
  次数）。活动槽另由 `execution_jobs.active_key` 唯一索引
  （`uk_execution_jobs_active_slot`）表达数据库级硬保证（MySQL RR 下
  `WHERE NOT EXISTS` 不保证严格单胜出）；入队对状态行做锁定读
  （MySQL `FOR UPDATE`，sqlite 单写者天然串行）串行化同任务并发入队。
  **与 pending_triggers 的关系**（非两套待办机制）:pending_triggers 服务
  直跑模式（guard 撞忙补偿），状态行代次服务队列模式（入队合并）——
  `durable_queue=true` 时触发走 enqueueTaskRun，到不了 guard 撞忙分支,
  两路径互斥各管一种模式。
  **迁移要求（v7，向后兼容）**:存量库升级自动执行——同任务重复活动作业
  去重（多余判 failed，保留 claimed 优先）、补
  `execution_task_states` 表与 `execution_jobs.generation/active_key` 列、
  建活动槽唯一索引、回填存量活动作业（generation=1、active_key=task_key、
  状态行 desired=1/活动槽指向存活作业）。唯一索引**不挂在模型 tag**（必须
  晚于去重建立，否则存量重复会让迁移失败）;新装库经 baseline+v7 同样生效。
  升级前已被旧实现丢弃的触发无从恢复。

- **#37 [durable_queue] Lease 缺 fencing**（lease_version 租约纪元）:三处缺口
  ——Complete 不校验 status/lease(毒丸终态可被旧属主覆写:reaper 已判 failed,
  旧 worker 按 id+owner 仍能把终态改成 succeeded)、RequeueExpired 先查后改
  窗口(SELECT 与 UPDATE 之间 worker 续租成功,UPDATE 仍把租约有效的作业放回
  pending ⇒ 第三实例认领后同一任务双属主并发推送)、同 owner 字符串先后两次
  认领无法靠 owner 判据区分。修复:新增 `execution_jobs.lease_version`
  (fencing token)——Claim/Reschedule/接管重排每次 +1(开启新纪元),续租不换
  纪元(同一租约的延长);Complete/RenewLease/Reschedule 条件统一补
  `status=claimed AND lease_until > now AND lease_version = ?`,0 行命中返回
  ErrLeaseLost;RequeueExpired 改**单语句条件更新**(UPDATE 自带
  `lease_until < now` 重新复核,续租胜出的作业不再被重放),毒丸分支逐条条件
  更新并在同事务里做 #36 的代次善后,重排/毒丸各自 +1 纪元。
  **边界声明(留口子)**:对已进入 git push 的执行者,context 取消只是协作式
  停手,不构成互斥证明;目标仓库侧条件保护(push 前校验远端 ref 仍是预期值 /
  fencing token 随 push 传播)属 executor/目标平台侧后续工作,本仓在
  executeJob 留有注释声明,`job.LeaseVersion` 即现成的传播 token。
  **迁移要求(v10,向后兼容)**:存量库自动显式 `ALTER TABLE ... ADD
  lease_version integer NOT NULL DEFAULT 0`,无需回填。
  **迁移机制加固**:v7/v8/v9/#36 的迁移路径实测发现 glebarez sqlite 的
  AutoMigrate 对已有数据的表走「建 __temp → INSERT...SELECT → DROP → RENAME」
  整表重建,且拷贝列清单可能取自加列前的缓存快照 ⇒ 新加列的数据被静默重置
  为默认值(v9 回填曾被 v10 的 AutoMigrate 这样回滚)。因此迁移中对
  execution_jobs 的加列一律改为显式 `ALTER TABLE ... ADD COLUMN`(纯增量,
  HasColumn 幂等守卫,MySQL/sqlite 语法一致);sqlite 的 schema 收敛整体包进
  单事务单连接(与 MySQL 的持锁连接口径一致,DDL 可事务化,收敛原子提交)。
  存量库升级已落库的 v2..v6 不改写(只追加纪律)。

- **#38 [outbox] RunTaskWithTrigger 直跑路径丢弃 delivered 后无条件闭环**
  (#15 在该入口未修完):直跑路径此前把 emitRunCompleted 的返回值丢弃并
  无条件 markOutboxPublishedByRun —— 无订阅者(壳层未注册 runwatch /
  进程刚启动 / 纯 CLI 模式)时完成事件被标记已发布却从未投递 ⇒ 通知与
  自动补偿永久丢失,且事件已标记 published 在 outbox 里不可见,运维无法
  事后补偿。修复:抽 `finishDirectRun` 共用收尾(广播完成事件 + 真投递才
  闭环 outbox + 消费待补跑触发),finishRun(异步路径)与其共用同一实现
  —— 两条路径不分叉;与 #15 的既有回归(service/outbox_test.go)同型补
  直跑路径回归(无订阅者保留事件 → 订阅者注册后派发器重投闭环;有订阅者
  正常闭环两条对照)。schema 无变更。

### Changed（oekit 基础设施收编第一轮——gormx / redisx）

- **gormx v0.12.1 接管 DB 基础设施**:
  - `model.InitDBWithPool` 用 `gormx.Open` + `WithConnectionPool` /
    `WithConnMaxIdleTime` 打开 MySQL/sqlite，连接池在 Open 时一次下发
    （此前由 `service.initDB` 在 open 之后补设，存在中间态）。
  - **schema 迁移互斥改用 `gormx.RunWithAdvisoryLock`**：GET_LOCK /
    RELEASE_LOCK 与迁移语句钉在同一条连接上，修复连接池导致的释放落空 /
    锁泄漏（#43）。**破坏性变更**：锁键从命名锁
    `gitferry_schema_migrate` 改为 int64 咨询锁（MySQL 侧即十进制串），
    滚动升级窗口内新旧版本不互斥——升级时先停旧副本再启新副本。
    版本化 `schema_migrations` 机制不变。
  - `isDuplicateKeyErr` 换 `gormx.IsUniqueViolation`（方言化判据，
    替代 `Duplicate entry` / `UNIQUE constraint failed` 字符串匹配）。
- **redisx v0.15.0 → v0.16.0**：`lock.NewRedisClient` 改用
  `redisx.NewClient`（统一 key 前缀、`Close(ctx)`、`Ping`），返回
  `*redisx.Client`；distlock / Semaphore 的 key 布局不变（滚动升级兼容）。
- 依赖地板：logx v0.10.0 → v0.11.0、concurrency v0.35.0 → v0.36.0
  （gormx / redisx 传递抬升）。
- 有意不迁：`dao.Paginate` 保持 offset 契约（gormx.Paginate 是 page 制）。

## [v0.50.0] - 2026-11-17

### Changed（go-git-platform v0.143.0——四层布局重构全量迁移）

- **依赖升级**:go-git-platform v0.138.0 → **v0.143.0**。v0.141.0 为
  **BREAKING** 文件排布重构（`provider` 拆为 `model` ← `provider` ←
  `runtime` ← `adapter` 四层，无 shim、无别名过渡），本仓按
  `docs/MIGRATION.md` 一次性迁移 42 文件:
  - 实体 → `model`:Platform/Issue/ChangeRequest/IssueComment/IssueState/
    CRState/Label/Milestone/ReleaseInfo/ReleaseAsset/Gist/CompareResult/
    CommitInfo/TagInfo/PlatformRepo/PlatformWebhook/TestConnectionResult;
  - 机器与哨兵 → `runtime`:Manager/NewManager/WithMaxSize/CollectBounded/
    EachBounded/SplitFullName/DetectPlatform/EnsureIssueState/
    EnsureIssueLabels/MutationOutcome(含 Outcome* 常量)/ErrStopIteration;
  - 契约与全部 `XxxOptions`/`Hooks`/`CapabilitySet`/错误面留守 `provider`;
  - 路径:`backends/all`→`adapter/all`、`pkg/credential`→`auth/credential`、
    `pkg/branchfilter`→`filter/branchfilter`、`githubapp`→`auth/githubapp`。
- **零行为变化**:仅包路径与符号归属调整，wire shape/API 语义不动;
  v0.139/v0.140/v0.142/v0.143 的红利集中在 SDK 自身测试工程化
  （四域覆盖门/巡检矩阵/异常注入/沙箱 E2E），消费面经 MVS 统一抬到
  v0.143.0。
- **验证**:`GOWORK=off GOFLAGS=-mod=readonly go build/vet`、
  `go test -race ./...`、golangci-lint 全绿。

## [v0.49.0] - 2026-11-15

### Changed（SDK v0.138.0 升级 + draft 透传——迁移保真补全）

- **依赖升级**:go-git-platform v0.137→**v0.138.0**,四单红利按消费面筛选:
  - **#163 `EnsureIssueLabels` 收敛改批量单次**(Add/Remove 各一次调用)——
    元数据迁移的收敛路径自动受益,标签收敛 API 调用数从 O(n) 降到 O(1);
  - **#160 `CreateCROptions.Draft` 写侧落地**——迁移的 draft 状态从
    「静默丢弃」变为「按平台能力透传」(GitHub/Gitee/GitCode 原样下发);
  - #162 导出 `AllOperations` 全集(消费方能力矩阵去硬编码;本地暂无消费点);
  - #161 `GetBranchProtection` 契约钉死 nil⇒ErrNotFound(本地无直连消费点,
    Ensure* 内部自动受益)。
- **迁移 draft 保真**:新增 `createTargetCR` 透传源 draft;目标平台创建面
  表达不了 draft(`ErrDraftNotSupported`)⇒ 降级为非 draft 并计入
  `draftDegraded`——如实计数,绝不静默产出"看起来成功"的非 draft CR;
  保真边界 Notes 同步声明。测试 2 条(透传/降级)钉住。

### Fixed（dry-run 盘点看不见收敛面——计划失真修复 + 卫生化）

- **dry-run 也读目标 issue 索引**:此前目标列表被 dry-run 跳过 ⇒ 盘点
  永远只报 create、`converge:` 计划项不可能出现(计划失真)。修复后
  盘点如实反映"新建 X / 收敛 Y";测试 1 条钉住。
- **fmt.Errorf 残留 2 处清零**(metadata_migrate.go):按 oekit 口径改
  `errors.Wrap`(该项目 309 处清零后的新增回归)。
- **测试 fake 补批量形**(metadata_service_test.go):SDK #163 的
  `IssueManager` 新增强制方法 `RemoveIssueLabels`——fake 未实现会让
  `prov.(IssueManager)` 断言失败,restore 的 issues/prs 两路被误判
  "不支持"(全量测试红)。补方法体(panic,不预期走到)恢复接口满足。
- **简化**:`listAllIssues`/`listAllCRs` 逐字重复的分页骨架合并为
  泛型 `listAllPages`(行为逐字一致,少 ~20 行)。

## [v0.48.0] - 2026-11-15

### Changed（元数据迁移采用 SDK 2B 新 API——幂等收敛式）

- **MigrateRepoMetadata 升级为收敛式迁移**(采用 SDK v0.137.0
  Phase 2B `Ensure*` 收敛函数):目标已有同标题 issue ⇒ **不再重复
  创建**,`EnsureIssueState`(状态)+`EnsureIssueLabels`(标签全集)
  收敛——Unchanged 零写 / Updated 恰写;新建 issue 的源 closed 也经
  EnsureIssueState 幂等关闭。评论仅对新建 issue 重放(已有跳过,
  避免重复评论)。跨平台无共同 ID,标题为迁移自然键。
- **报告按 MutationOutcome 分类**:新增 `updatedIssues`/
  `unchangedIssues` 计数;dry-run 对已有条目标 `converge:` 前缀。
- 采用缝:`issueEnsurer` 最小接口 + `sdkEnsurer` 生产适配(包完整
  Provider 调 SDK 包级 Ensure*),测试 fake 可注入 outcome。

### Changed（SDK v0.137.0 红利——三 breaking 解锁两个）

- **依赖升级**:go-git-platform v0.131→**v0.137.0**(Phase 2B Capability
  + Mutation Result)、**go-gitcode v0.16→v0.17.0、go-gongfeng v0.4→v0.5.0**
  ——SDK 已适配(SDK #156 关闭),解除消费方钉回;thrift 仍按壳层
  thriftgo 生成代码约束钉 v0.13(与 SDK 无关)。

## [v0.47.1] - 2026-11-15

### Fixed（对账漂移事件闭环——outbox Topic 分发）

- **`reconcile.drift` 事件不再被静默丢弃**:此前 `deliverOutboxEvent`
  只按 run 事件处理(按 RunID 查 run 记录),漂移事件 RunID=0 查不到
  被误判「run 已清理」直接闭环——**告警事件落库即死**。现按
  `Topic` 分发:drift 事件解析 payload 投给 `SubscribeReconcileDrift`
  订阅者;无订阅者不标记(留待订阅者注册后重投,与 run 同语义);
  坏 payload 跳过并闭环(不无限重试)。

## [v0.47.0] - 2026-11-14

### Changed（错误构造全量收敛 oekit——309 处 fmt.Errorf 清零,用户裁定）

- **fmt.Errorf → oekit 全量迁移(51 文件 309 处)**,与壳层同口径:
  纯文本→`errors.New`;插值→`errors.New(fmt.Sprintf(...))`(错误对象
  oekit,fmt 仅字符串格式化);标准 `"前缀: %w"`→`errors.Wrap(err,
  "前缀")`(126 处,输出逐字等价);复杂 %w 2 处适配 **oekit v0.48
  Errorf 终局退役**(CHANGELOG:普通格式化→fmt.Errorf/kv→Wrap,
  跨 org 已同列车):`%w: %s` 链保留改 `Wrap(哨兵, 链详情)`,
  `%w 中间+运维说明`改 `Wrap(err, 前缀, kv hint)`(说明进结构化
  上下文,信息无损)。
- 多行拼接截断 bug 6 处修复(与 git 原版逐字核对)+note 丢参修复
  ——自动转换的多行 rest 截断,失配检测脚本(动词数 vs 参数数)复核。
- `errors.Join`(stdlib 独有聚合器,非 error 构造)以 `stderrors`
  别名保留 5 处;dao 系 errors.Is(stdlib)未动(无构造需求)。

## [v0.46.0] - 2026-11-13

### Removed（BREAKING）

- **`health.EvalResult` 删 `Issues` / `Actions` 兼容投影字段**：与
  `Dimensions[].Reason` / `Action` 信息重复且口径分裂（issue=name:reason、
  action 需去重保序），构造回填一并删除，归因单源到 `Dimensions`。
  **CLI JSON 输出 schema 变更**：health 评分输出不再有顶层 `issues` / `actions`
  键——**下游解析方必须改读 `dimensions[].reason` / `dimensions[].action`**；
  需要旧口径（score<60 → "name: reason"；score<70 且非空动作去重保序）自行从
  Dimensions 派生。`HealthScoreItem`（服务层响应面）字段与 JSON 标签不变，
  其 `issues`/`actions` 改由 `issuesFromDimensions` / `actionsFromDimensions`
  按原口径从 Dimensions 派生——前端/CLI 消费该响应的无感。

## [v0.45.0] - 2026-11-13

### Added（Clone Cache 容量治理——`sync.clone_cache_max_mb`）

- **共享缓存总量上限 + mtime LRU 淘汰**：`sync.clone_cache_max_mb`
  （env `GIT_SYNC_CLONE_CACHE_MAX_MB`，<=0=不限制，默认）；超限即按
  mtime 淘汰最旧条目（种入与 hit 刷新后各检查一次，`dirSizeBytes` 与
  配额同源复算）。只删 `*.git` 条目、不碰在途 `.tmp`；**刚种入/刚复用
  的永不删**——单条超上限时保留并告警，防「删了又种」抖动。被淘汰
  条目若被存量 workdir 引用，下轮执行走 alternates 悬空自愈重建
  （与手动删缓存同一轨，v0.43.0 已钉）。测试：超限淘汰（10×160KB
  夹具压 1MiB 上限）、默认不限制回归、单条超限保留；主循环变异验证
  （摘 evict 调用 → 断言红）。

### Fixed（Clone Cache 深挖清零——三路审计 13 单 #21-#33，全部探针亲验）

- **#21（P1）半删条目永久 fail-closed**：`isGitRepo`（只查 `.git` 目录）
  → `isUsableEntry`（`.git/HEAD+objects+refs` 三件齐）；损坏条目持锁清除
  后 fallthrough 重种，rename 撞残骸清后重试一次——缓存是可再生资产，
  损坏 fail-open，该源不再永久失败（探针：半删态连续两次克隆皆败 → 已修）。
- **#22 mtime LRU 实为种入序 FIFO**：命中刷新后 `touchEntry` 拨条目目录
  mtime（实测 fetch 只写 `.git` 内部、不改 entry 目录 mtime）——热条目
  不再被系统性淘汰（探针：hit 后 mtime 仍停在 72h 前 → 已修）。
- **#23 在途条目被并发淘汰**：`ensure` 的键锁生命周期交给调用方持有到
  clone 结束（path 返回→clone 完成的窗口纳入保护）；`evictOverCap` 逐
  候选 try-Acquire、持锁删除——在途借用中的条目不可删（探针：持锁条目
  被删 → 已修）。
- **#24 孤儿 `*.git.tmp` 永不回收且计入总量**：`sweepOrphanTmp`
  （宽限 1h + 对应键锁判定）先于容量检查清扫崩溃残留——堵死「配置上限
  后塌缩成只剩 keep + 误导告警」与无上限纯泄漏（探针：幸存=1、
  孤儿永驻 → 已修）。
- **#25 wiki 无悬空自愈**：`syncWiki` 决策点接 `healBrokenAlternates`
  与主仓同轨——共享仓被删后 wiki 重建条目，不再永久空转（探针：
  entries_after=0 → 已修）。
- **#26 Glob 元字符逃逸**：候选枚举改 `os.ReadDir` + `.git` 后缀判断，
  配置路径含 `*?[` 不再匹配/删除目录外路径（探针：`cc[x]` 吃到兄弟
  `ccx/victim.git` → 已修）。
- **#27（P1）竞态误分类成静默 skip**：共享仓在 ensure 后消失时，
  `ErrNotAGitRepo` 文案含 "does not exist"，会被 `isWikiNotFound` 吞成
  「wiki 不存在 → 跳过」——新增 `isCacheRaceNotRepo` 守卫 + 降级无
  reference 重试一次（cloneRepo/syncWiki 双侧）；前提单测钉住双分类
  冲突（同一错误 `Is(ErrNotAGitRepo)` 与 `isWikiNotFound` 皆真）。
- **#28 wiki skip 契约首次端到端**：httptest 404（git 报文
  "repository ... not found" 探针实测）驱动 skip 分支真实执行，
  cache 开/关双侧断言 nil + skip 文案。
- **#29/#30 测试自证缺陷**：`CloneCacheDirAbsolute` 通过用例守卫反写
  （变异实证：反转校验原先恒绿、现在会红）；`EvictsOldestOverCap` 拆
  重言式 `DirExists(newestEntry)`+Logf 对冲，硬断言最旧淘汰/最新幸存
  （变异：挑最新淘汰 → 红）。
- **#31/#32/#33 补测**：`CloneCacheMaxMB` yaml/env 覆盖/负值三态配置
  面；主仓+wiki 同 cacheDir 双条目共存（wiki 键名 `src.wiki-*`）；
  hit 刷新 vs 删了重种用标记文件区分（省流语义回归不再漏网）。

## [v0.44.0] - 2026-11-13

### Added（Clone Cache 演进轮——wiki 接线 + 可观测性）

- **wiki 仓接入共享缓存**（`executor/wiki.go` `syncWiki`）：wiki 克隆与主仓
  同为同源共享面——wiki URL 不同 ⇒ 自动落独立缓存条目；`wiki not found →
  跳过` 分类语义原样保留（关键词在 cause 文本里、`Wrap` 保留，种入失败同样
  过分类，不会因多一层缓存包装把「wiki 不存在」变成任务失败）。端到端测试
  钉住：源 wiki 普通仓 + 目标 bare、alternates 生效、逐分支推送不被破坏。
- **缓存事件日志**（Info 级，克隆是低频事件）：`clone cache seeded` /
  `reused` / `contended, cloning without reference`——运维能直接从日志看到
  种入、复用与同源争用降级。

### Fixed（Clone Cache 深挖轮——探针实证的两个坑）

- **`sync.clone_cache_dir` 强制绝对路径**（`Config.Validate` fail-fast）：
  实测相对路径随进程 cwd 漂移（重启后缓存「凭空消失」重新种一遍）、`~/`
  波浪号不被展开（字面量建出 `~` 目录）——`IsAbs` 一并挡住，空=关闭放行。
- **热路径护栏测试**：workdir 建成后每轮执行走 fetch 分支——补
  alternates 借用形态下第二轮 fetch 增量到达的集成测试（v0.43.0 未覆盖的
  最高频路径）。

## [v0.43.0] - 2026-11-13

### Added（P2 Clone Cache——同源共享克隆，`sync.clone_cache_dir`）

- **共享克隆缓存**：配置 `sync.clone_cache_dir`（env `GIT_SYNC_CLONE_CACHE_DIR`），
  空=关闭（默认，零行为变化）。同源多任务的首次克隆先种一棵共享仓
  （no-checkout 全量，`.tmp`→`os.Rename` 原子落位），此后 workdir 经
  `git clone --reference` 借用其对象库（`objects/info/alternates`）——
  同源 N 任务网络从 N×全量降到 1×全量+N×增量，磁盘从 N×仓库体降到
  1×共享+N×元数据（评审 P2「大仓库资源限制」的省流半边，与
  `max_workdir_mb` 配额半边合璧；配额只量单任务工作区，共享仓不计入，
  也不参与轮转）。
- **hit 保鲜**：每次复用共享仓前 best-effort 增量 fetch——把 delta 灌进
  共享仓，之后的新克隆都省；失败仅告警（陈旧共享仓仍可用，正确性由
  workdir 自己的 fetch 兜底）。同源克隆按仓内先例收编
  `syncx.KeyedMutex` 互斥，拿不到锁的那次降级为普通克隆（正确性不变，
  不排队等一次全量做完）。
- **fail-fast 边界**：种入失败（源不可达等）错误上抛、不留半成品条目、
  dest 不创建，绝不静默退化成普通克隆；`git.backend=gogit` +
  `clone_cache_dir` 在 `NewExecutor` 启动即报错——gogit（go-git）没有
  跨仓借对象库能力（SDK 侧对应 `ErrReferenceUnsupported`），静默不生效
  等于配置撒谎。
- **悬空自愈**：手动删除共享仓后，`cloneFetchStage` 决策点检出存量
  workdir 的 alternates 悬空（实测 git fetch 对此**不报错**、exit 0 只打
  unable-to-normalize 告警并把整段历史重下一遍——失败驱动的自愈等不到
  触发点）⇒ 清 workdir 全量重克隆并重建缓存，任务不被打死；无
  `clone_cache_dir` 的普通克隆不受影响（无 alternates 即 no-op）。
- 落点 `executor/clonecache.go` + `cloneFetchStage` 决策点一行接线；
  回归测试 10 例（路径推导 4 子项/同源借用/hit 保鲜/并发单种/未配置
  零变化/后端门禁/自愈单元+stage 集成/种入 fail-fast/model 配载）。
  依赖地板同轮抬升 go-git-platform **v0.131.0→v0.132.0**
  （`CloneOptions.Reference/Dissociate` reference clone 能力，上游
  #148/#149）。

## [v0.42.0] - 2026-11-13

### Changed（三方依赖全量升级 + oekit Errorf 收敛）

- **依赖地板全量升级**:oekit/pkg v0.39→**v0.47.1**(含 Errorf 兼容层
  回归,#378 删除→#401/#405 恢复——恢复理由正是跨 org 存量消费方
  编译断裂)、go-git-platform v0.121→**v0.131.0**(清零战役 Y4 六单
  #141-#146)、oekit/concurrency v0.34、modernc/sqlite 等全套 `go get -u`。
  吃到的 issue 红利:SDK Y4 六单、guardx/concurrency/pkg 前期收编项
  随版本生效;go.work 恢复 use 本地 SDK。
- **oekiterrors.Errorf → fmt.Errorf 全量收敛(48 文件 286 处)**:
  上游注释明示兼容层「不是回退收敛方向」,按建议迁 stdlib——
  这三样特殊语义(nil-safe %w/空格式串返 nil/非 error %w 按 %v)
  在本仓调用点均不依赖(纯格式化与非 nil %w),逐点等价。
  staticcheck SA1019 归零。

### Added（P3 Repository Governance——Issue/PR 元数据迁移,切片 6）

- **`Service.MigrateRepoMetadata` Issue/PR 元数据高保真迁移**(评审 P3
  收尾:「区分 Git 对象恢复和 Issue/PR 元数据的高保真迁移」)——
  git 对象由同步任务搬,Issue/PR 是平台侧数据,走平台 API 抽取+写入。
  报告式 + dry-run(先盘点再执行,不做静默去重):Issue 标题/正文/labels
  搬运 + 源 closed 同步关闭 + 评论逐条搬运;PR/MR 搬运(分支映射)+
  源 closed 同步关闭。分页取尽(Page=0 首页语义,短页结束),单类别
  limit 默认 500 防预算爆炸;单条失败记 Errors 不中断其余。
  **保真边界随报告固定携带(诚实声明)**:作者/时间由平台按调用身份
  重置非原值;assignee/milestone 不跨平台;merged 状态不重放;
  GitHub issue 列表混入的 PR(IsPullRequest)过滤后由 PR 通道搬。
  依赖最小接口 metadataMigrator(源读/目标写,同接口两侧各传一个
  provider 实例),全分支语义单测覆盖。
- 治理透出配套:`ListReconcileDrift`/`ListReconcileAll` service 方法。

## [v0.41.0] — 2026-11-13

### Fixed（清零战役 Y3——7 个真缺陷，#12-#18）

- **durable_queue/MySQL 保留字**（#12）:`Enqueue` 裸 SQL 的列名 `trigger`
  是 MySQL 保留字,裸写在 MySQL 部署下每次触发都 1064 语法错误,持久化
  队列完全不可用(sqlite 宽容保留字,单测全绿测不出)。列名反引号包裹
  (sqlite 同样接受反引号标识符,一条语句两种后端通用),迁移口径 =
  **零迁移**:只改语句文本,不动 schema 与既有数据。
- **durable_queue/毒丸预算**（#13）:「执行权被占」的良性繁忙此前只推
  lease、作业停在 claimed 等 reaper 回收 ⇒ attempt 必然 +1,连续 5 次
  退避(约 2.5 分钟)后作业被误判 failed 丢弃。现在 `Reschedule` 把作业
  放回 pending(attempt 不增),`lease_until` 在 pending 态复用作
  not-before(退避窗口内不得提前认领,防派发器忙旋),退避次数另立
  `defer_count` 列记账(显式迁移 v6 补列,模型+迁移缺一不可);毒丸预算
  只留给「lease 过期被接管」的崩溃场景。
- **durable_queue/失锁哨兵**（#14）:`RenewLease`/`Complete` 此前丢弃
  RowsAffected,0 行命中返回 nil —— 旧属主失锁后无感继续推送(脑裂)且
  无告警。现在 0 行命中返回 `dao.ErrLeaseLost`(errors.Is 可判定),
  `RenewLease` 顺带校验租约未过期(已过期槽不得借续租复活,对齐 lock
  包语义);service 侧续租失锁即 Error 告警并**取消执行 ctx**(旧属主
  立即停手),完成/失败落库失锁分级告警。
- **outbox/无订阅者不标记**（#15）:此前无订阅者时事件一个字节都没投出
  却被标记已发布(启动零宽限扫描先于壳层 SubscribeRuns,必然踩空)——
  at-least-once 退化 at-most-once,通知与自动补偿永久丢失。现在派发器
  只标记「真的投递了」或「run 已清理(明确废弃)」的事件;无订阅者不
  标记,留待订阅者注册后重投;快速路径 `finishRun` 同口径(投递成功才
  按 run 闭环)。
- **quota/fail-closed 复活**（#16）:`dirSizeBytes` 此前把一切遍历错误
  吞成 nil,恒返回 (total, nil),「测不出也中止」的 fail-closed 分支是
  死代码 —— 体积测不出被当成 0 字节静默放行。现在区分根不可达
  (不存在/无权限/读目录失败 ⇒ 上抛,fail-closed)与子项不可读(容错
  跳过,记 debug 日志)。
- **quota/测量口径对齐**（#17）:配额此前只测 RepoDir,而 wiki 是
  WorkDir 下平级的第二个完整 clone 且 clone 发生在检查之后 ⇒ 配额被
  绕过。现在测整棵 WorkDir,与超限清理口径(os.RemoveAll(WorkDir))及
  CHANGELOG「单任务工作区体积」一致;日志/留痕写明测量根路径。
- **health/RPO 解耦窗口**（#18）:`last_backup_at`/`backup_age_hours`
  此前只看「最近 10 次运行」评分窗口,窗口外的成功备份被谎报为
  「从未成功备份 / -1」。现在按 `backup_status=success` 全历史单独取
  最近一条(`SyncRunDAO.FindLastBackupSuccess`)覆写 RPO 事实键,评分
  窗口照旧;另附 `backup_in_recent_window` 区分两种「窗口内没看到备份」。

## [v0.40.0] - 2026-11-13

### Added（P3 Repository Governance——策略即代码,切片 5）

- **执行时策略快照**:`SyncRun.policy_snapshot`(迁移 v5)——执行开始时
  固化任务策略的确定性 JSON(`BuildTaskPolicySnapshot`,mirror 侧
  BuildPolicySnapshot 同纪律:结构体声明序、无 map、同状态同字节),
  审计「这次执行是在什么策略下跑的」,策略后续被改不影响历史复核。
- **全量策略导出/回放**: `ExportTaskPolicies`(全部任务的关键策略字段,
  按 key 升序,确定性 JSON,可进 git 走 PR 审阅;凭据 WebhookToken
  绝不入文件)与 `ApplyTaskPolicies`(回放:新任务创建、已有更新,
  单任务失败记 Errors 不中断其余;禁用语义=建后立即关;
  schema 版本信封 fail-closed 拒绝未知版本)。
  `CreateTaskRequest.Key` 新增可选字段:回放保持策略文件身份
  (同 key 跨环境),空=生成 UUID(普通创建零变化);显式 key 校验
  [a-zA-Z0-9-]{1,64}。收敛性用例:导出→回放→导出 = 原文件。

### Added（P3 Repository Governance——恢复点索引,切片 4）

- **恢复点索引 `recovery_points`**(新表,迁移 v4):一次成功冷备的可检索
  条目——任务/文件名/格式/源 HEAD SHA(状态锚)/大小。BackupManifest 回答
  「文件有没有被篡改」(完整性),恢复点回答「恢复到某任务某状态该用哪个
  文件」(可恢复性)——对应评审验收「可恢复性可以独立验证」。
  `Service.ListRecoveryPoints`(最新优先,惰性清理文件已不存在的条目:
  轮转删 bundle ⇒ 索引跟着走,不留假锚)/`LatestRecoveryPoint`(快速回答
  「现在能恢复到哪」)。executor 经可选注入 `RecoveryRecorder` 记录
  (冷备成功才记;RevParse 取源 HEAD;观测面失败只留痕不毁冷备)。
  顺带发现:`SyncRun.CommitRange` 全仓无赋值点(恒空字段),恢复点改用
  RevParse 真实 HEAD,不依赖它。

## [v0.39.0] - 2026-11-12

### Added（P3 Repository Governance——对账周期化,切片 3,闭环）

- **周期对账 + 漂移告警落地**:新配置 `sync.reconcile_interval_hours`
  (env `GIT_SYNC_RECONCILE_INTERVAL_HOURS`,0=关闭,默认零变化)。>0 时
  按间隔对**全部启用任务**跑 `ReconcileTask`:结果 upsert 进新表
  `reconcile_results`(每任务最新一条,TaskKey 主键);drift/两端缺失
  时写 `reconcile.drift` outbox 事件(状态/双端 SHA/ahead 量化在 payload,
  订阅方接通知渠道即成告警);in_sync 不写事件(告警面不被噪音淹没)。
  单任务失败不阻断本轮其它任务;任务间 100ms 间隔防平台 API 限流;
  启动不立即打 API(FirstDelay=interval)。含显式迁移 v3(存量库补建表)。
  对账循环随 `reconcileLoop` 进 Service 生命周期(Stop 等待取消)。

## [v0.38.0] - 2026-11-12

### Added（P2 Distributed GitFerry——大仓库资源限制,切片 2）

- **工作目录磁盘配额** `sync.max_workdir_mb`(env `GIT_SYNC_MAX_WORKDIR_MB`,
  0=不限制,默认):clone/fetch/LFS 之后检查单任务工作区体积(磁盘增长点),
  超限即中止本次执行并**清理工作区 reclaim 磁盘**(留着超限工作区只会让
  下次在同一颗雷上再踩一遍),下次执行全量重克隆。配额已配置但体积测不出
  也中止(fail-closed——测不准等于没保护)。纯 Go WalkDir 统计,零 exec。

### Added（P3 Repository Governance——跨平台对账,切片 2）

- **`Service.ReconcileTask` 跨平台一致性对账**:不克隆不推送,纯平台 API
  只读(ListCommits 取分支 HEAD SHA + CompareCommits 量化漂移),
  返回 in_sync / drift(含 SourceAhead=目标缺的提交数、TargetAhead=目标
  多出提交数=旁路写入信号)/ source_missing / target_missing。
  对账核心抽成 `reconcileBranches` 依赖最小接口(branchHeadQuerier),
  全分支语义单测覆盖(一致/漂移/两端缺失/查询失败≠分支不存在/Compare 失败)。

## [v0.37.0] - 2026-11-12

### Fixed

- **v0.36.0 事故修复:`svc.outbox` 构造漏接线**:outbox 派发器空转——完成事件
  仍随事务落库,但进程内重投/启动扫描/快速路径标记全部不生效(nil 守卫
  掩盖,无 NewService 全链路测试所以漏网),outbox_events 只增不重投。
  修复接线;新增 `TestNewService_WiresAllStores` 逐字段接线断言兜底。

### Added（P2 Distributed GitFerry——持久化执行队列,首个切片）

- **`execution_jobs` 持久化执行队列 + lease 认领**(P2 分布式地基):
  新配置 `sync.durable_queue`(env `GIT_SYNC_DURABLE_QUEUE`,**默认 false =
  旧直跑行为零变化**)。开启后所有触发(webhook/cron/manual/retry)改为
  入队:`INSERT ... SELECT ... WHERE NOT EXISTS` 单语句原子去重——同一任务
  同时最多一条 pending/claimed 作业,并发/重复触发自动合并(**不重复发布**);
  本实例(`execute_jobs` 未配或 true)的派发器按 lease 认领执行
  (条件 UPDATE 原子单胜者,多实例安全),执行中周期续租(TTL 5min);
  lease 过期由 reaper 放回 pending(attempt+1)供其它实例**安全接管**
  (实例崩溃/K8s 驱逐不丢任务,对应评审验收),attempt 超 5 次判 failed
  毒丸防接管风暴;执行权被占时退避重排不丢作业;非 owner 不得完成
  (防脑裂);已完成作业保留 7 天清理。
  `sync.execute_jobs: false` 可把实例配成**纯 API/调度节点**(只入队),
  是 Worker 化的第一步(同二进制,无 RPC)。panic 安全:作业停留 claimed
  等 lease 过期接管,宁可慢不可丢。含显式迁移 v2(存量库补建表)。

### Added（P3 Repository Governance——RPO 可观测,首个切片）

- **health 新增 RPO 事实键**:`last_backup_at`(最近一次**备份成功**时间,
  RFC3339;同步成功但备份失败的运行不计入——同步 ≠ 备份)与
  `backup_age_hours`(备份年龄;无成功备份 = -1 未知)。与既有
  `backup_failed` 计数互补,恢复点时效性可独立验证。

## [v0.36.0] - 2026-11-12

### Fixed（P0 Correctness + P1 Durable Execution,技术评审 2026-11-12 全部落地）

- **同步与备份状态分离**:`SyncRun` 新增 `BackupStatus` 列(空=未启用,  success/failed),与 `Status`(同步)正交 —— 同步成功 + 备份失败 ⇒
  灾备目标未达成,不再被 details 文本淹没(评审验收:「备份上传 S3 失败,
  但 Git 同步成功 ⇒ 两种状态分别显示」)。语义:`bundle` 与
  `backup_remote` 两个可选阶段都经 `RunContext.markBackup` 写入,
  **failed 粘滞**(任一环节失败即整体 failed,后续成功不得洗白;
  阶段被跳过保持 n/a)。为此 `fanoutBundle`/`pushBackupRemotes` 从
  「错误吞进 details」改为聚合返回(errors.Join),阶段据此标红;
  轮转失败(保留策略未执行)同样计 failed 但不阻断扇出。
  health 侧:`RunSnapshot.BackupStatus` 透传 + 新事实键
  `backup_failed`(评分权重未动,展示随壳层 v0.36.0 升级轮落地)。

- **版本化 schema 迁移(AutoMigrate 退役为基线构建器)**:技术评审指出
  AutoMigrate 适合轻量部署,但多实例并发启动会并发 DDL 且不可审计。
  新机制(model/migrate.go):`schema_migrations` 版本表 + 显式迁移注册表
  (migrations,**只追加不改写**)。策略:全新安装 = AutoMigrate 建齐当前
  schema 记 baseline(v1),此后启动**不再 AutoMigrate**;存量库(无版本记录)
  首次启动 AutoMigrate 收敛(与旧行为等价,零风险)记 baseline;之后启动
  只按版本表补跑未应用的显式迁移(单事务,失败即停且不记录版本=下次重试,
  顺序执行)。MySQL 用 GET_LOCK 命名锁串行化多实例启动(等 60s 不到
  fail-closed 拒启);sqlite 单写者天然串行。新 schema 变更纪律:
  模型字段(新装)+ 显式迁移(存量)缺一不可。

- **运行完成通知持久化投递保障(transactional outbox)**:旧 `SubscribeRuns`
  是纯进程内回调 —— 进程在「运行记录落库之后、通知回调执行之前」崩溃,
  通知与自动补偿动作静默丢失(评审验收:「运行结果落库后立即 SIGKILL ⇒
  恢复后通知与补偿最终完成」)。现:新表 `outbox_events`,运行完成事件与
  run 落库**同一事务**写入(`TaskService.CompleteRun*` 内部,
  接口签名不变);快速路径(进程内订阅)投递后即标记已发布;派发器周期
  扫描「未发布且已过 30s 宽限」的事件重投,启动时零宽限扫描兜底崩溃恢复。
  投递语义 = at-least-once(崩溃在「投递后、标记前」重复一次,订阅方幂等:
  runwatch 有 decided 去重 + DB 链计数);run 记录被保留期清理的事件
  gracefully 跳过并闭环。已发布事件保留 24h 后清理。

## [v0.36.0] - 2026-11-12

### Fixed（P0 Correctness,技术评审 2026-11-12 落地）

- **自动重试预算按执行链严格受控**:旧 `RetryTracker` 按 runID 内存记账——
  每次重跑都是新 run 记录(新 ID),预算永远从零计起,`MaxAutoRetries`
  形同虚设,失败链可无限延伸。现改为从 DB 派生「连续 auto_retry 链」
  (相邻两个非 auto_retry 运行之间的 auto_retry 运行构成一条链,链内条数
  = 已耗预算):重启不丢、多实例一致、订阅+轮询双通道投递看到同一份事实;
  人工/cron/webhook 任意一次运行自然开启新链(预算归零)。链事实查不出来
  时 fail-closed 拒绝重试(宁可少重试,不可超预算)。新增
  `dao.SyncRunDAO.AutoRetryChainStats` 与触发源常量
  `model.TriggerAutoRetry`(触发源字符串是链的界定符)。
- **完成事件在执行权释放前投递**:旧 `RunTaskAsync` 在 release 之前
  emit —— 订阅方(runwatch)收到失败完成事件后立即触发自动重跑,执行权
  未放 ⇒ 重跑撞 `ErrTaskRunning` 被拒且预算已记账(预算白烧、重试未发生)。
  现 `finishRun` 严格「先 release → 再 emit → 再消费待补跑」,并有反向
  验证用例钉住顺序。
- **待补跑 webhook 触发落库**(新表 `pending_triggers`):旧进程内 map 有
  三个洞——① `RunTaskAsync` 路径(手动/重试/auto_retry)收尾不消费,手动
  执行期间积压的 webhook 永远补不上;② 多实例下 A 实例记的 B 实例看不到;
  ③ 重启即丢。现:合并语义不变(同任务积压多次只补跑一次,`generation`
  留痕),`Claim`=原子 DELETE 跨实例单消费者,双执行路径收尾都消费,启动时
  `ClaimAll` 扫描补跑;补跑撞忙依 `ErrTaskRunning` 分支重新记账,最终收敛
  不丢触发。
- **镜像跨实例锁 fail-closed 开关**:旧实现 Redis 非竞争类错误一律降级为
  进程内互斥 ⇒ 多实例下两个实例可同时进入本应互斥的镜像发布流程。新增
  `sync.mirror_lock_fail_closed`(`GIT_SYNC_MIRROR_LOCK_FAIL_CLOSED`):
  true=Redis 异常直接拒绝执行(无法证明互斥成立则不进入互斥区,多实例推荐);
  false(默认)=保持单实例友好的降级语义。locker 抽成 `remoteLocker` 接口
  以便 fake 注入,竞争失败(`ErrLockNotAcquired`)与策略无关恒为忙碌。

## [v0.35.1] - 2026-11-10

### Fixed

- **CI lint 红修复（staticcheck S1016）**：`BuildPolicySnapshot` 的
  `Mapping→snapshotMapping` 改用类型转换（两结构体同形；转换在 Mapping
  增字段时编译期报错，优于结构体字面量的静默丢字段）。功能零变化，
  策略快照字节级确定性不变（用例复核通过）。

## [v0.35.0] - 2026-11-10

### Added

- **镜像发布自毁保护（oss-sync 同款守卫,fail-closed）**:发布前把镜像目标与
  源仓库做 URL 归一化比对(github.com/org/bar ↔ git@github.com:org/bar.git
  归一到同形态),命中即拒绝且零写入。三层守卫:
  ① `guardSelfPublish` 核心层三判据——目标=源工作区本身 / 目标与 canonical
  其他远端同址 / 目标 module 身份与 URL 不一致(网络身份 vs 网络 URL 才判定);
  ② 服务层 `CheckTargetAgainstSource` 在建通道与发布前各拦一次
  (建通道后源仓库 URL 可能改过);③ 变异验收用例钉住:https 形式 vs scp 形式
  的等价 URL 必须被识别为同址——删掉归一化,用例立刻红。
- **痕迹规则路径白名单(放行但留痕,oss-sync forbidden.allowlist 同款)**:
  `ScrubRule.PathAllowlist`(glob,'/' 分段,'**' 跨层,'*' 不跨段,大小写敏感,
  不采用 basename 语义)。命中但在白名单内 ⇒ 内容不动、不计 Cleaned、不构成
  中止,命中照常记入 ScrubHits(`Allowlisted=true` + 新增 `Path` 字段)——
  「不报警」与「不留痕」是两件事。mandatory(密钥类)规则**没有放行面**:
  service 层编译期拒绝 mandatory+allowlist 矛盾配置,glob 非法同样编译期拒绝;
  本包防御性再兜一层(mandatory 忽略 allowlist)。glob 匹配器与
  `ValidateGlob` 导出,allowlist 语义保守(跨层必须显式 `**`)。
- **策略快照 + 公开侧禁词复验(oss-sync「两侧同源才叫钉契约」同款)**:
  ① `BuildPolicySnapshot` 从发布输入构造**确定性 JSON 快照**(字段序固定、
  规则保声明序,同 tag 重跑逐字节一致),随 `TagReport.PolicySnapshot` 逐 tag
  带出(DryRun 预检也带);② `mirror/verifycmd` 独立可执行——公开仓 CI 用
  同一份快照复验整个仓树,语义与发布侧单一实现(`Rewriter.Pending` 边界残留 +
  scrub auto/mandatory/allowlist;二进制/超限只查身份残留与 mandatory,与
  发布侧同分法);严格解析(未知字段/未知版本/坏正则即失败,exit 2;命中 exit 1;
  allowlisted 打印但不算失败);③ `VerifyWorkflowTemplate` 生成公开仓
  GitHub Actions 门禁 workflow 文本(钉 core 版本 ref)。

### Changed

- **ApplyScrub 签名**:新增首参 `path`(文件相对路径,allowlist 匹配与命中
  留痕用;空串=无白名单语义)。调用方:mirror/gitobj、mirror/history、
  verifycmd 与测试已同步更新。
- **ScrubHit 新增 Path/Allowlisted 字段**(JSON 兼容增量,报告透明扩展)。

## [v0.34.1] - 2026-11-09

### Fixed

- **按 redisx v0.12 的 Unlock 三态新契约更新存量测试**：非本人解锁从
  「静默 no-op」改为显式 `ErrLockNotHeld`（上游 #115/#117 的契约修正——
  陈旧持有者此前拿到假成功会继续假装持有），`TestNewLocker_KeyLayout_miniredis`
  断言改 `ErrorIs(ErrLockNotHeld)` 并补锁完好性断言。业务调用点
  （mirror/history 的 defer Unlock）只 Debug 记录，无需适配。

## [v0.34.0] - 2026-11-09

### Changed

- **依赖地板追最新**：oekit concurrency v0.31.0（`DetachedContext` 改
  `WithoutCancel` 派生保留 values——#211 修复落地，且 enricher panic 收编 #217）、
  logx v0.8.12、pkg v0.40.0（`errors.Wrap` 的 kv 结构化出口 `Kv()`/`KvFromChain`
  ——#292 修复落地）、redisx v0.12.0（Unlock 三态显式契约 `ErrLockNotHeld`、
  Lockout 集群 hash-tag、ResilientLimiter、per-instance logger 注入）、
  go-git-platform v0.121.0。本仓 distlock Unlock 调用点只 Debug 记录，
  三态契约零适配；`DetachedContext` 留 values 后 delegate 类后台任务重新可
  收编（壳侧 v2.6.0 落实）。

## [v0.33.3] - 2026-11-08

### Changed

- **`MirrorService.reservations` 补收编 `syncx.KeyedMutex`**（上轮漏网：v0.33.1
  收编了 localGuard，通道执行权占位表的同款手搓 `LoadOrStore`+`sync.Once` 防重复
  Delete 在本轮自查中补齐——`Acquire` 即拒语义逐字对位，release 幂等上游担保）。
- **pkg v0.38.0**（ctxscope With/From 写读对称修复 #245 落地物上浮）。

## [v0.33.2] - 2026-11-08

### Fixed

- **测试 fake 补齐 `DeleteIssueComment` stub**：go-git-platform v0.117 给
  `IssueManager` 新增该方法（c6bc6f0），`fakeEngineProv` 未实现 ⇒ 不再满足接口
  ⇒ 元数据回灌误报 capability warning（"target does not support IssueManager"
  进 warnings/历史文件），3 个 metadata 测试 CI 红（本地无 -race 全绿被掩盖）。
  本版补 stub 后 `-race` 全量绿。

## [v0.33.1] - 2026-11-08

### Changed

- **oekit concurrency v0.29.0**（发布当天收编本仓自提 issue 的落地物）：
  - **`PanicHandler` 签名适配**（上游 BREAKING #184：`func(ctx, r any, stack)`）：
    `proclog.Setup` 的 panic 汇报回调改新签名，任务标签经 `async.TaskFromContext`
    取（不再拼消息前缀），日志可按请求聚合；
  - **`localGuard` 收编 `syncx.KeyedMutex`**（上游 #195，即本仓 2026-11-08 提的
    issue 的落地物）：taskKey 互斥的 `sync.Map.LoadOrStore`+失败还名额+Delete
    回调三件套手搓面删除——release 幂等与 CAS 防护由上游担保，局部 `sync`
    import 随之删除。

## [v0.33.0] - 2026-11-08

### Changed

- **依赖地板追最新发布**（2026-11-06~08 上游三轮发布潮，含本轮自提 issue 的落地物）：
  oekit concurrency v0.28.1（GoDetached / RunCursor / supervisor.Group / Throttle /
  FanIn 并发上限 / breaker 半开三修）、logx v0.8.6（slog 桥接七修）、
  pkg v0.37.1（**ctxscope 新子包** / secretx SecureString+NewPassphraseBox /
  pagination.Walk / SingleValue / bufiox.TailLines）、redisx v0.11.2、
  go-git-platform v0.117.0。

## [v0.32.2] - 2026-11-06

### Fixed

- **go.mod 恢复 tidy 态**（v0.32.0/v0.32.1 的实际回归）：升 gorm mysql driver
  到 v1.6.0 时，其 require `go-sql-driver/mysql v1.8.1` + `filippo.io/edwards25519`，
  但 go.mod 的 indirect 仍写旧版 `mysql v1.7.0`——go.mod 与 go.sum 不一致（go.sum
  已是 v1.8.1 哈希集），CI `go vet`（`-mod=readonly`）报 `updates to go.mod needed`
  失败，golangci 连锁报 "no go files to analyze"。本轮 tidy 对齐（go.sum 零改动，
  证明缺的只是 go.mod 的 require 声明）。功能与 v0.32.1 完全一致。

## [v0.32.1] - 2026-11-06

### Fixed

- **补齐 go.sum**（v0.32.0 发版 commit 与依赖升级不同体，go.sum 停留在旧依赖
  的哈希集）——CI 报 `missing go.sum entry`，重建 go.sum 使发布态
  `GOWORK=off build/vet/test` 全绿。功能与 v0.32.0 完全一致。

## [v0.32.0] - 2026-11-06

### Changed

- **冷备加密收编 oekit `secretx` 信封格式**：新密文一律 `v1:` 版本前缀
  （`v1:` + base64(nonce‖ct)，AES-GCM 带认证，文本形态）——未来主密钥轮换
  按前缀选钥重封的缝线已在；**解密双格式兼容**：`v1:` 前缀走 secretx，
  无前缀的存量裸二进制（nonce‖ct）走 legacy 路径只读兼容——升级前落库的
  冷备密文零迁移、不解密失败。`deriveKey` 放宽 base64 16/24B（secretx 支持）。
- **依赖地板追最新**：oekit concurrency v0.25.0（Supervise 监督循环 /
  IntervalAfterCompletion / ratelimit 热更三件套，待用）、pkg v0.34.1、
  go-git-platform v0.113.0（`ForkProjectOptions.Namespace→NamespacePath`
  BREAKING，本仓无消费面零影响）、gorm mysql driver v1.6.0、x/tools v0.52.0。

### Fixed

- **crypt 能力面补契约测试**：此前 `EncryptFile/DecryptFile/DecryptToTemp`
  零测试零外部调用（DR 恢复能力面），本轮补 5 个契约用例——legacy 格式兼容
  （升级前密文可解）、v1 信封前缀断言、WithSuffix、DecryptToTemp、派生档位。

## [v0.31.1] - 2026-11-05

### Fixed

- **清偿 20 项 CI lint 债**（golangci-lint v2.15.0 首次在 CI 以默认集跑出，随 v0.31.0 tag 暴露）：
  - `errcheck`：`writeSnapshotPart` 的 5 处 fire-and-forget 调用显式 `_ =`
    （函数内部已聚合错误到 `snap.Warnings/writeErr`，忽略返回值是设计意图）；
    测试里 4 处 `svc.ApplyRules` 同款。
  - `unused`：删除 6 个死符号——`inferTaskFromBundle`（自述废弃）、
    `gitLsRemote`、`fetchDriftSource`（被 `fetchDriftBothSides` 取代的旧实现）、
    `countPullRequests`/`withoutPullRequests`、测试字段 `wantConflict`、
    测试常量 `githubPushBody`；顺带把漂移预算注释里的旧函数引用改为
    `fetchDriftBothSides`。
  - `staticcheck`/`ineffassign`：并查集闭包声明合并、两处 De Morgan 化简、
    `tx.Config.NowFunc` 嵌入字段化简、`WriteString(Sprintf)` → `Fprintf`、
    `service.go` 里表存储化后失效的 `tplPath` 死赋值清理。

## [v0.31.0] - 2026-11-05

### Changed

- **错误构造全面统一到 oekit `pkg/errors`**（对齐 go-git-platform v0.108.0 的「容忍区取消」口径）：
  - 39 个文件 262 处 `fmt.Errorf` 全量迁移 `oekiterrors.Errorf`（同型替换，nil-safe 为增益）；
  - 27 个文件 250+ 处 `cockroachdb/errors` 别名全量收编：`Wrap`/`New`/`Is`/`As`/`Errorf` 同名迁移，
    `Newf` → `Errorf`（同签名）、`Wrapf` → `Wrap` + `fmt.Sprintf`（等语义改写）；
    `go.mod` 里 **cockroachdb 直接依赖清零**（依赖面 -1）；
  - 错误文本形状基本不变（Wrap 无 kv 时 `msg: cause` 同型）；`errors.Join` 等标准库用法不受影响。
- **依赖地板追最新发布**（2026-11-04 前后的上游一轮发布潮）：
  oekit concurrency v0.23.4（gopool Close 竞态 / singleflight DoChan Forget 竞态 / budget 溢出修复）、
  logx v0.8.2、pkg v0.33.0（v0.29.0 的 `Errorf("%w")` 空报文吞错修复上浮）、redisx v0.11.0
  （BREAKING：`Pipeline()` 返回类型变更——本仓无调用面，零影响）、
  go-git-platform v0.99.7 → v0.108.0。

## [v0.30.0] - 2026-10-26

### Changed

- **抬 `go-git-platform` 至 v0.99.7**：
  - **v0.99.7**：跨 host 重定向**泄漏 URL query 里的凭据**（go-gitee 的
    `tokenTransport` 把令牌放 `access_token` 且每跳都重加 ⇒ 平台 302 到 CDN
    时令牌发给第三方主机）—— 本仓 `service/metadata_service.go` 的 GetArchive
    走的正是会被 302 的归档端点；Gitee 归档下载 100% 失败；Gitee / GitCode
    文件内容返回 base64 串；`ListCRs` 零值 State 在 giteafamily / Gitee /
    GitCode 被当成「只看 open」。

### Fixed

- **rebuild 语义下沉到 core**：清工作目录必须在**拿到执行权之后**做。
  ① 壳层 `POST /api/v1/ops/rebuild` 原来「先删目录、再受理」—— 任务正在跑时
  目录已经被删（跑着的工作树被删 ⇒ 那次同步必炸），受理又因 `ErrTaskRunning`
  失败 ⇒ 净效果是「把活着的同步搞死，重建还没排上」；② MCP 的 `rebuild_task`
  描述写「清空工作目录并全量重建」，实现却只是重新触发一次同步 ⇒
  **workdir 损坏 / 浅克隆永远修不了**；③ rebuild 语义没有唯一事实源。
  修法：`model.IsRebuildTrigger` 是唯一事实源，core 在拿到执行权后清目录，
  抢不到执行权就一步都不动；壳层不再自己删目录。
- **卡在进行中的镜像执行永不回收 ⇒ 通道永久占用**：`HasRunningByChannel` 只是
  跨进程兜底，DB 里的**僵尸 run**（进程被 SIGKILL / 崩溃 / OOM 杀掉）没人回收
  ⇒ 状态永远停在 `pending|running` ⇒ 该通道**永久**报「该通道有执行中的任务」，
  再也无法触发任何发布 / 校验，历史里也看不出「这次没跑完」。
  修法：新增 `RecoverStuckMirrorRuns` + 周期任务（10 分钟一轮，阈值 1 小时，
  不误伤长任务）。
- **版本矩阵取最旧一次执行**：归并时按 run id 正序遍历并覆盖写 ⇒ 同一个
  (tag,target) 的最终状态是**最早**那次执行的结果 ⇒ 运维按矩阵判断
  「这个版本发过没有」会拿错。修法：runs 按 id 倒序，首个即最新。
- **版本矩阵的 tag 用字符串序排序**：字符串倒序会把 `v1.9.0` 排在 `v1.10.0`
  前面 ⇒ 首行不是最新版本。修法：导出 `mirror.CompareVersions`，按**版本序**排。
- **verify 列永远 unverified**：`VerifyMirrorTargetVersion` 建 run 时不写
  `TagStatuses` ⇒ 矩阵只从 `run.TagStatuses` 取行级结果 ⇒ 连这一行都没有，
  验证成功了也看不到。修法：写入 `TagStatuses`（并修正 `Tags` 字段：它是
  逗号分隔的 tag 列表，不是 JSON 数组）。
- **第 2 个及以后的镜像通道复用 `channel-0` 目录 ⇒ 永远发不出去**：
  `CreateMirrorChannel` 原来「先 clone 再落库」⇒ 建通道时 `ch.ID` 必为 0 ⇒
  工作目录键 `mirror/channel-<ID>` 对**所有**通道都是 `mirror/channel-0/repo`
  ⇒ 第 2 个通道拿到的是**上一个通道的克隆** ⇒ 源 module 身份记成 A 的
  ⇒ 之后发布时身份校验必然不通过。修法：先落库拿真实 ID 再拉源仓库
  （失败回滚，不留半成品通道）。

### Added

- **任务列表支持 `status` 过滤、执行历史支持按 `run_id` 精确查**：
  壳层 CLI 的 `task +list --status` / `history +detail --run-id` 一直在发这些
  参数，但契约里没有 ⇒ hertz 静默忽略 ⇒ **用户以为筛过了、拿到的却是全量**。
  新增 `Service.ListTasksFiltered`（按 `last_status`）与
  `Service.GetSyncRunByID`（按执行记录 ID 精确取，带步骤）。
- **执行历史按保留期清理**：`CleanupOldData`（清 webhook 事件 / 同步运行 /
  运行步骤）写好了却**从未被调用** ⇒ 三张表随运行次数无限增长（现网两个月
  已有 92 次运行 / 355 条步骤）。新增 `sync.history_retention_days` 配置
  （天，0=不清理）+ 周期任务（6 小时一轮）。

## [v0.29.0] - 2026-10-25

### Changed

- **抬 `go-git-platform` 至 v0.99.6**：
  - **v0.99.6**：`GetBranchSyncInfo` 在两侧历史无关（目标仓被强推改写过）时 gogit
    后端返回 `(0,0)` ⇒ 上层（漂移检测 / 同步状态）**误判成「已同步」** ⇒ 目标仓被
    改写历史后漂移再也检测不到。native 走
    `git rev-list --left-right --count A...B` 会给出两侧各自的提交数 ⇒ 补齐同一语义。
    这条路径在镜像漂移检测里被用到。
  - **v0.99.5**：日志里的 URL 再脱敏一层（`redactURL` 补 userinfo 与更多秘密参数名；
    新增 `redactPath` 接入三处日志与一处错误构造 —— `Request.Path` 可以自带 query，
    里面的 token 会随日志与错误信息外泄）。

## [v0.28.0] - 2026-10-25

### Fixed

- **任务繁忙时,webhook 事件的提交被静默丢掉**：webhook 推送到达时任务正在同步
  ⇒ `guard.Acquire` 快速失败（`ErrTaskRunning`）⇒ **连运行记录都没有** ⇒
  自动重跑机制（`RetryTracker`，只认 `status=failed` 的运行）看不到它 ⇒
  这次推送的提交被丢掉，要等下一次推送或 cron 才补上。
  修法：把这类触发**合并**记下来，当前运行结束、**释放执行权之后**补跑一次
  （同一任务积压多次只补一次 —— 补跑会把期间所有提交一起带上）。
  只对 webhook 触发生效：手动/cron 触发的语义就是「立刻失败，让调用方知道」。
- **卡在 `processing` 的事件永不恢复**：`processing` 只在「正在处理」期间存在 ⇒
  进程被 SIGKILL / 崩溃 / goroutine panic 时，事件永远停在这个状态 ⇒
  ① 没有失败记录（看不出「这次没同步」）；② 没有 pending 可补 ⇒
  这次推送的提交**静默丢失**。
  修法：**启动时**回收（进程刚起，不可能有正在处理的事件 ⇒ 此刻仍是
  `processing` 的都是上次进程没走完的）+ **周期回收**（进程内 goroutine panic
  会让事件永远停着 ⇒ 每 10 分钟回收超过 1 小时的），统一落 **failed 终态** + 原因
  ⇒ 可见、可人工重试。

### Changed

- **抬 `go-git-platform` 至 v0.99.4**：跨 host 重定向不再带走平台令牌（P0），
  以及 gogit 后端六处会破坏仓库的差异（Checkout 半切换 / CherryPick 静默覆盖
  未提交改动 / Merge 快进不同步工作区 / 删改当前分支 / Clone 忽略子模块）。

## [v0.27.0] - 2026-10-25

### Fixed

**P0**

- **入站 webhook 第 2 条起被静默丢弃**（配合 SDK v0.99.3）：GitHub / GitCode 的
  envelope 没有 `IDPrefix` ⇒ 事件 ID 恒为 `""` ⇒ 按 `event_id` 唯一索引 + 去重时，
  第一条空 ID 事件入库后**后续所有事件**都被它挡掉（不建事件、不匹配规则、
  不触发同步）⇒ GitHub 上配了入站同步，第一条之后就完全失效。
  core 侧兜底：空 ID **绝不**拿去查重（会把别的仓库的事件挡掉）也**绝不**入库
  （撞唯一索引）⇒ 合成唯一 ID 放行（宁可重复处理也不丢事件）。
- **历史同步的目标树基线永不前进**：`gitbackend.Fetch` 只更新
  `refs/remotes/origin/*`，不动本地 `refs/heads/*` ⇒ 本地分支永远停在首次克隆时
  ⇒ ① 已发布的文件每次仍判「需移植」；② **第二次起的发布一律被判「远端已分叉」
  拦下**（只能强推，而强推会丢掉远端上的人工提交），报错还让操作者「先更新目标仓」
  —— 而系统自己的「拉取最新」恰恰不做这件事。
  修法：拉取后把本地分支**快进**到远端跟踪分支（只快进；分叉时不动，交给推送
  闸门报告）。

**P1**

- **预检与推送闸门的分叉判定口径相反**（报告与事实相反）：预检只认「远端领先」
  与「其它」两种 ⇒ **远端落后**（推送闸门明确放行）被报成「已分叉、需强推」，
  **重复发布**也被报成需强推 ⇒ `NeedsForce` 把一次本可安全完成的同步**卡住**，
  还把操作者引向不需要的强推。⇒ 抽出唯一判定 `classifyRemote`，两处共用。
- **建规则时显式的 `enabled=false` / `min_interval=0` 被吞掉**：模型上的
  `gorm:"default:true"` / `default:60` 会让 GORM 把**零值字段**替换成默认值
  ⇒ 「先建一条禁用的规则、配好再启用」建出来就生效，立刻开始触发同步。
  修法：默认值改由 service 显式赋予，模型不再声明 default；请求字段改指针。
- **局部更新静默改规则**：`UpdateRule` 无条件回写 enabled / branchPattern /
  description ⇒ 前端在列表里切换启用开关时提交的是 `{id, enabled}`
  ⇒ **分支模式被清空**（规则从「只跟 main」悄悄放宽成「任何分支都触发」）、
  描述被清空、enabled 被写成 false。修法：改指针，nil = 不修改。
- **触发失败的事件仍标 processed**：失败只进日志 ⇒ 事件列表里与成功事件无法
  区分，没有「这次没同步」的可观测信号，也没有可重试的对象。
  修法：`ApplyRules` 返回聚合错误，失败落 **failed 终态** + `error_message`。

**P2**

- **推送目标的地址回显凭据**：URL 里可能内嵌凭据（`https://user:token@host/`、
  `?access_token=`）⇒ CRUD 响应原样回显 ⇒ 凭据被抄进 CLI 输出与 MCP/模型上下文。
  修法：响应统一走 `RedactRepoURL`；更新时若回传值等于脱敏值则保留库里的原值
  （否则一次无关的更新就把凭据抹掉了）。
- **同名目标的凭据串号**：凭据按**目标名**索引，而名字没有唯一约束 ⇒ 同名目标
  只留最后一个的凭据 ⇒ 先推的那个用错凭据，报错却指向凭据、看不出是配置重复。
  修法：按目标 ID 索引 + 同一通道内目标名必须唯一。
- **演练链检不出尾部截断与坏行**：链只证明「前后接得上」⇒ 删掉最后一条后剩下的
  前缀仍是合法链（校验报通过）；解析失败的行被当噪声跳过 ⇒ 被篡改的记录完全不可见。
  修法：坏行计入 broken + 加**链尾锚点**（与历史同步链的 `LastEntryHash` 同构）。

**顺带修掉的**

- **只配 GitHub App（无 PAT）的平台，仓库级 provider 拿到空 token**：
  `resolveRepoProvider` 绕过 `providerFromManager` 直接用 `platform.AccessToken`
  ⇒ webhook 注册 / webhook 事件处理全部 401。其它 provider 路径都走
  `ResolvePlatformToken`（GitHub App 感知）⇒ 只有仓库这一条是例外。
- **`dominant_error` 采集了没人消费**：「最近失败主因」这条信号一直在采集却无任何
  消费方 ⇒ 运维看不到失败主因（是分歧？认证？网络？）。⇒ 由 reliability 维度接管上报。
- **健康评分口径漂移**：运行记录列表查询不加载 Steps ⇒ `step_fail_count` **恒为 0**
  ⇒ 「步骤级失败」结构性失效；壳层 AI 工具又另写一份事实采集，漏了
  `StepFails`/`RetryTotal`/`ErrorType` ⇒ **同一个任务，AI 看到的健康分比 API 给
  运维看的乐观**。⇒ 列表查询预加载 Steps（GORM Preload 是一条聚合查询，本来就
  不是 N+1）+ 快照映射收敛为 `health.SnapshotsFromRuns` 唯一实现。

### Changed

- **webhook 规则的请求字段改指针**（**破坏性**）：`CreateRuleRequest.MinInterval` /
  `Enabled`、`UpdateRuleRequest.MinInterval` / `Enabled` / `BranchPattern` /
  `Description` 由值类型改为指针 —— nil = 不修改/用默认值，显式零值 = 调用方的
  明确意图。

## [v0.26.1] - 2026-10-25

### Changed

- **抬 `go-git-platform` 地板 v0.99.0 → v0.99.2**：本仓用 `GetCommitsBetween`
  算「目标侧独有提交」展示清单，而 gogit 后端的旧实现（SDK v0.99.0）
  **在分叉场景会把共同祖先也收进清单**（v0.99.1 已修：改用 merge-base 作
  遍历边界）。本仓 pin 停在 v0.99.0 ⇒ 单独构建 core 时仍带着这个语义缺陷
  （壳层因依赖图取最高版本实际跑 v0.99.2 ⇒ 两边口径不一致）。
  抬地板后本仓测试全量重跑通过。

## [v0.26.0] - 2026-10-25

### Removed（**破坏性**）

健康评分此前有**两套引擎并存**：旧的规则 DSL（`health/rules.go`）与新的维度
引擎（`health/dimension.go`）。`service/health_service.go` 里两套都跑，旧的
只贡献 issue 文案（它的 score/level 一直被丢弃，真正生效的分数一直是维度
引擎给的），变量名就叫 `legacy`。

- **删除 `health/rules.go`**（`Rule` / `Level` / `Config` / `DefaultConfig` /
  `Evaluate` / `match` / `Result`）与 `health/rules_test.go`。
- **`Facts` 与 `toFloat` 搬到 `health/dimension.go`**：它们是新引擎在用的
  （只是恰好住在旧文件里），不是旧引擎的私有物。
- **`service/health_service.go`**：去掉 `healthRules` 全局、去掉 legacy 合并
  （`issues` 直接取维度引擎的）、去掉只为这次合并存在的 `uniqueStrings`。

### Fixed

- **`error_free` 信号不再无人使用**：该 fact 原先**只有**旧引擎消费（旧引擎
  单独报"最近执行带有错误信息"）。引擎删除后若没人接手，采集到的信号就静默
  消失 ⇒ 现在由 `reliability` 维度接管：
  - 只有**采到了**该 fact 且为 false 才报；事实缺失 = 不知道，不能当成
    "有错误"（否则不采集该 fact 的调用方会一直误报）；
  - 刻意**不参与打分**（旧引擎的权重从未进入最终分数），保持既有分数不变；
  - 新增用例 `TestEvaluateDimensions_ErrorFreeSignalSurfaced` 钉住这条
    （反向验证：去掉那段分支，用例变红）。

### Changed

- `issues` 数组不再有旧引擎的措辞，改为维度格式（`<维度>: <结论>`）。
  旧引擎的另外四条信号（缺少任务名称 / 未配置 cron / 尚无执行历史 /
  最近一次执行未成功）在维度引擎里**本来就有**
  （`completeness.detail` / `schedule.detail` / `reliability.reason`），
  信息不丢；**分数与 level 不变**，变的是前端健康面板展示的 issues 文案。

## [v0.25.0] - 2026-10-25

### Removed（**破坏性**）

上一版删的是"已失效的死兼容"，这一版删的是**仍在生效**的三处旧版本兼容。
删除前同样先核过现网数据，三处对现网均为**零行为变化**。

- **per-repo `AccessToken`**（`model/repo.go` / `model/requests.go` /
  `dao/repo_dao.go` 三处加解密 / `executor/auth.go` 的 `BuildRepoAuth` /
  `service/repo_service.go` 的 `resolveRepoProvider` /
  `service/metadata_{service,restore}.go` / `service/orgbulk_service.go`）。
  凭据口径**只留平台一处**。现状：现网 300+ 仓库的 `access_token` **全为空**，
  4 个平台 token **均为密文** ⇒ 行为不变。
- **`KeepDivergent` 布尔字段**（`model/sync_task.go` 三处结构体 /
  `service/task_service.go` 建改映射 / `service/lifecycle_service.go` 兼容映射 /
  `service/health_service.go` 与 `health/dimension.go` 评分事实 /
  `executor/executor.go` 并行解析）。
  它是 `ForcePushPolicy` 的**旧拼写**（`ForcePushAllow` 注释原文即
  "原 keep_divergent=false 行为"；`backup_on_demand` 在布尔里无法表达）。
  两套并存 ⇒ 调用方各选一个、可能各说各话：前端一度**按 `keep_divergent`
  展示策略**，与实际生效的 `force_push_policy` 不一致。
  策略解析现在**只有一份实现** `model.ResolveForcePushPolicy`：
  空值 ⇒ `block`（最安全），非法值同样按 `block`（不静默放行）。
  现状：现网 9 个任务的 `keep_divergent` **全为 1**（等价 block）且
  `force_push_policy` 为空 ⇒ 行为不变。
- **legacy `BackupS3` 配置**（`model/config.go` 的 `SyncConfig.BackupS3` /
  `executor/bundle.go` 扇出分支）：已被 `BackupDestinations` 完全取代。
  现状：现网配置**无 `backup_s3` 段** ⇒ 零影响。

### Changed

- **策略解析下沉到 `model`**（新增 `model/force_push_policy.go`）：
  `service` 与 `executor` 此前各有一份平行实现（`service` import `executor`，
  `executor` 不能再反向依赖 ⇒ 权威实现必须落在两者共同的下游）。
  `service.ResolveForcePushPolicy` / `ValidForcePushPolicy` 改为别名转发，
  对外 API 不变。
- **分歧保护错误文案**：`enable keep_divergent=false to force overwrite`
  → `set force_push_policy=allow to force overwrite`。

### Tests

- 新增行为钉 `TestPush_MultiBranch_EmptyPolicy_TreatedAsBlock`：
  空策略必须按 `block` 拦下，目标侧独有提交不得被覆盖
  （若有人再引入"空策略 ⇒ allow"的旁路，此用例会变红）。
- 清理三条只测已删兼容行为的用例，并同步修正引用已删字段的断言与文案。

### 数据库

`sync_tasks.keep_divergent` 与 `repos.access_token` 两个**历史列保留未删**
（GORM AutoMigrate 不删列）—— 已无任何代码读取，属惰性残留；
保留是为了回滚到 v0.24.0 时不因缺列而启动失败。全新部署不会建这两列。

## [v0.24.0] - 2026-10-25

### Removed（**破坏性**）

删除所有"为兼容旧版本/旧数据而保留"的代码。删除前确认过现网数据：
历史同步记录**全是新格式**、旧文件（`force-push-approvals.json` / `templates.json`）
**都已不存在** ⇒ 这几处对现网零影响。

- **`GitPrune` 字段**（`model/sync_task.go` 的 `SyncTask` / `CreateTaskRequest` /
  `UpdateTaskRequest`，以及 `service/task_service.go` 的映射）：
  它自 v0.23.0 起已**不再生效**（源端 fetch 恒剪枝是镜像语义要求），
  留着只是个"看起来能配、实际没用"的开关。
- **旧哈希算法**（`model/history_channel.go` 的 `ComputeHistoryRunHashLegacy` /
  `legacyFinishedAt`，以及 `VerifyHistoryRunHash` 的兜底）：它让"升级前的记录，
  哪怕 `kind` / `pushed_run_id` 被改成任何值，链都照样报完好" —— 而这两个字段
  正是「这个产物推没推送」的判定依据。现在只认当前载荷算法。
- **旧审批文件的导入**（`service/forcepush_store.go` 的 `migrateLegacy` 与
  `legacy` 参数、`service/service.go` 的调用点）。
- **旧模板文件的迁移**（`service/template_store.go` 的 `migrateLegacyTemplates`、
  `service/service.go` 的调用点）。

## [v0.23.0] - 2026-10-25

### Fixed

- **源端 fetch 恒剪枝**（`executor/executor.go`）：之前跟 `task.GitPrune` 走，
  而 **gogit 后端（生产用的）只在 `Prune=true` 时才剪、native 恒剪** ⇒ 同一份配置在
  两个后端行为不同。后果：① 源端删了分支，本地还留着它的远端跟踪 ref ⇒ align 把本地
  分支对齐到旧提交 ⇒ **源端已删的分支又被推回目标**（分支"复活"）；
  ② "源端是否还在这个分支"的判断靠的就是 ref 被剪掉 ⇒ **镜像删除
  （`git_push_prune`）从来没触发过**。修法：显式传 `Prune=true`，两后端口径一致。
  `task.GitPrune` 标注为**不再生效**（保留字段只为兼容旧客户端）。
- **多分支的镜像删除落地**（`executor/executor.go`）：以前只告警不实现
  （"SDK 的 ListRemoteBranches 不带凭证 ⇒ 暂不实现"）—— 配置里明明有开关，看着像
  生效的，实际什么都不删。改用**两端 fetch 之后的远端跟踪 ref**判定（不需要新的 SDK
  读原语）：目标有、源端没有 ⇒ 删。三条安全阀，少一条都不删：① 源端分支列表为空
  （源端 fetch 没成功）⇒ 不删；② 目标端 fetch 失败 ⇒ 不删；③ 只删"目标有、源端没有"的分支。
- **wiki 改逐分支推**（`executor/wiki.go`）：整批推（`refs/heads/*:refs/heads/*`）时，
  目标上任一分支非快进 ⇒ 平台拒收整批 ⇒ **其它无分歧的分支也同步不了**（一个分支的
  冲突拖垮全部）。修法：逐分支推，失败的分支明确点名，其它照常送达。
- **align 跳过 `origin/HEAD` 伪 ref**（`executor/executor.go`）：
  `refs/remotes/origin/HEAD` 的短名是 "origin"（不是分支），对齐它必然失败，
  只会刷一条 "source ref missing" 噪音日志。
- **漂移检测的 clone 套用 partial-clone**（`service/lifecycle_service.go`）：不套的话
  漂移仓库会把源端**完整历史**拷一份（executor 的工作区是部分克隆）⇒ 大仓下磁盘与
  首轮耗时都翻倍。

### Changed

- `task.GitPrune` 标注为**不再生效**：源端 fetch 恒剪枝（镜像语义要求），
  保留字段只为兼容旧客户端/配置。

## [v0.22.0] - 2026-10-25

### Fixed

**上一轮改动的自查复查**（逐提交比对 + 真实 git 仓复现）发现我自己的改动里有一个 P0、
三个 P1，另有此前清单里剩下的九条，一并修完：

- **P0 多分支路径的 fail-closed 是死代码**（`executor/advanced.go`、`executor/executor.go`）：
  多分支调 `fetchTargetForDivergence(nil)`，而"目标端是否已知存在"用的是**同一个参数**
  ⇒ nil ⇒ 恒 false ⇒ fetch 失败被当成"目标端没有这些分支"放行；紧接着逐分支判定里
  `RevParse("refs/remotes/target/<b>")` 在**新 workdir 上也必然失败** ⇒ 同样放行
  ⇒ **目标侧独有提交被静默覆盖**（本轮声称堵死的通道）。
  修法：①「要 fetch 的分支」与「本次要推的分支」分开；② 目标端状态**已知/未知**分开传；
  ③「本地查不到目标 ref」只有在状态已知时才等于「目标端没这个分支」，否则是「状态未知」
  ⇒ fail-closed。
- **P1 多分支 allow 策略回归**：策略归一只在单分支入口做 ⇒ 多分支下 "allow" 落到
  `behind>0` 分支 ⇒ 显式允许覆盖的任务反而被拒（错误文案还建议 "enable
  keep_divergent=false"，而用户已经显式设了）。修法：策略归一与 `!force` 早退下沉到
  `checkDivergenceForBranch` 内部。
- **P1 多分支的人工放行永远不被消费**：判定按**具体分支**记，消费点用
  `task.TargetBranch`（多分支里是 glob）⇒ DAO 匹配不到任何行 ⇒ `found=false` 且不报错
  ⇒ `approved` 一直挂着 ⇒「一次性放行」退化成常驻后门。修法：`push()` 把「这次放行对应的
  分支」带回，消费时用它。
- **P2 多分支在 force=false 时也做判定**：多一次目标端全量 fetch，还会往审批队列塞待批
  记录（任务根本没在强推）。修法：`!force` 早退下沉（同上）。
- **增量 `since` 漏老条目**：平台 issue 列表默认按 created 倒序 ⇒「上次备份后被改动的
  **老** issue」正好被挤在第一页之外。修法：SDK 加 `ListIssuesOptions.Sort`/`Direction`
  （GitHub 透传 `sort=updated`）；核心的增量模式请求 updated 排序 + 扫描上限放大 10 倍 +
  扫完仍没覆盖到列表末尾时如实告警「可能还有未扫到的更新」。
- **PR 剔除没修掉「预算被 PR 吃掉」**：剔除发生在采集**之后** ⇒ PR 仍占着 500 的额度
  ⇒ 真实 issue 依旧整批落在预算外。修法：在采集回调里直接跳过 PR（不占额度）并继续翻页。
- **manifest 写失败仍返回成功**：manifest.json 是回灌定位快照的唯一依据 ⇒ 写失败却 success
  ＝「备份成功但对灾备不可用」。修法：任一分片/manifest 写失败 ⇒ 返回错误。
- **DR 演练不解密**：配了加密后，真正发到异地的密文件**无法演练**。修法：复用
  `DecryptToTemp`；演练报告写不进哈希链也要报错。
- **core 的 VerifyBundle/RestoreBundle 不校验文件名**：core 是给多个壳用的库，不能假设
  每个壳都校验过 ⇒ 名字里带 `../` 就能把路径拼到备份目录之外（纵深防御）。
- **SampleMetadataVerify 无快照时返回 ok=true**：一个都没抽到却报「通过」。
- **UpdateTask 无法清空 `force_push_policy`/`include_branches`/`exclude_ref_patterns`**：
  普通 string ⇒ 空串与「没传」不可区分 ⇒ 一旦设过就再也改不回去。修法：指针化（与 Cron 同款）。
- **回灌历史目录不在保留策略清理范围** ⇒ 无限增长。修法：按同一保留期清理。
- **RevParse 失败被忽略**：targetSHA 为空 ＝「未绑定」⇒ 旧审批能被用到任意目标状态。
  修法：算不出来就不放行。
- **wiki 的 non-fast-forward 关键词误判**：裸 `"rejected"` 会命中受保护分支拒收 ⇒
  把「平台策略拒收」说成「目标有独有提交」，并引导去开 `git_force`（对受保护分支无用）。
- **rotateBundles 静默吞掉删除失败** ⇒ 「轮转在生效」是假的；未配置 `backup_keep` 时
  明确记「不轮转」。
- **漂移检测的专用仓库不自愈**：被超时杀掉的 clone 会残留 `.git` ⇒ 下次认定「已存在」
  ⇒ 该任务的漂移检测**被永久打瞎**（报告里看着像「没问题」）。修法：做可用性校验、
  坏了就重建；glob 任务不再拿 glob 当 refspec（必然失败）。
- **契约门禁的路由源写死两个文件**：新增第三个注册文件时，那个文件里的接口
  **两个方向都测不到** ⇒ 门禁静默失去覆盖。修法：改成 glob。

## [v0.21.0] - 2026-10-25

### Fixed

- **wiki 同步推的是旧内容 + 无条件强推 + 非默认分支不同步**（`executor/wiki.go`）：
  wiki 的 fetch 只更新远端跟踪 ref、本地分支停在克隆那一刻 ⇒ 推出去的 wiki
  **永远是旧内容**（每次还覆盖目标，目标侧人工改的内容被抹掉），details 却写着
  "wiki: done"；refspec 带 `+` 是无条件强推（目标的人工提交被直接覆盖，
  `git_force` 形同虚设）；clone 只建默认分支 ⇒ 其余 wiki 分支一次都没同步过。
  修法：推之前对齐本地分支（覆盖全部分支）；refspec 去掉 `+`（强推只由
  `git_force` 决定）；目标有独有提交且未开 `git_force` ⇒ 明确报错拒绝覆盖。
- **漂移检测比错了两侧 + 不带凭证**（`service/lifecycle_service.go`）：原来比的是
  "工作区本地分支 vs 源端远端" ⇒ 报出来的多半是"源端前进了"（**正常状态**，
  不是漂移）；而"目标端跑偏了"从来没被检查过。取远端 SHA 走 `git ls-remote`，
  而平台的 RunRaw 固定用空凭证 ⇒ **私有仓永远 "cannot resolve refs"**，
  漂移检测形同虚设。修法：漂移 = **目标端与源端不一致**；用带凭证的 fetch 取两端
  状态；在**专用工作目录**里做（不复用 executor 的 workdir —— 检测时的 fetch 会写
  git 锁，和正在跑的同步抢同一份目录会互相报错）；任务列表被上限截断时如实报
  "未检查"。
- **exclude_ref_patterns 被 align 重新造回**（`executor/executor.go`）：增量路径
  fetch → excludeRefs（删）→ align（重建）⇒ 被排除的分支删掉又被写回本地分支，
  下一次 push 照样推给目标 ⇒ 黑名单形同虚设。修法：align 也套用排除名单。
- **glob 分支名传给 git bundle create**（`executor/bundle.go`）：
  `refs/heads/release/*` 不是合法 rev ⇒ 多分支任务**永远产不出冷备**，而 bundle
  阶段是 optional ⇒ 同步仍报成功、冷备静默停止。修法：按 glob 展开成实际分支。
- **backup_keep 没有任何消费者**（`executor/pipeline_stages.go`）：`rotateBundles`
  全仓没有生产调用点 ⇒ 配置里"每任务保留最近 N 份"看着生效，实际只增不减。
  修法：写完冷备后轮转。
- **保留策略删除失败仍计入 removed**（`service/backup_service.go`）：错误被吞 ⇒
  日志打 "cleaned: removed=N"，运维以为策略生效，实际原地不动。修法：删除失败
  不计数，并返回错误。
- **附件/Gists 截断无告警**（`service/metabackup.go`）：超上限直接返回 ⇒ 接口回
  "assets=100" 零告警，灾备恢复时另外那些静默缺失。修法：截断如实告警。
- **回灌历史同秒覆盖 + 写失败被吞**（`service/metadata_restore.go`）：文件名秒级 ⇒
  同一秒两次回灌只剩 1 个文件；写失败静默 ⇒ 审计留痕无痕消失而结果看着成功。
  修法：文件名用毫秒；写失败进 warnings。
- **issue 快照混进 PR**（`service/metadata_service.go`）：平台的 issue 列表端点
  （GitHub）把 PR 一起返回 ⇒ 同一个 PR 两份快照（重复）且**占掉 issue 预算**
  （默认 500）⇒ PR 多的仓里真实 issue 可能整批落在预算外，快照缺项无告警。
  修法：采集时剔除 PR 并如实告警剔除数量（需 SDK v0.98.0 的 `IsPullRequest` 标记）。

### Changed

- SDK pin 抬到 **v0.98.0**（零 replace）：`provider.Issue` 增加 `IsPullRequest`，
  GitHub 后端按载荷的 `pull_request` 字段设置。

## [v0.20.1] - 2026-10-25

### Fixed

- **回灌去重只取第 1 页**（`service/metadata_restore.go`）：去重表只拉 100 条，
  目标仓 issue 超过 100 条后第二页以后的同名 issue 不在表里 ⇒ **灾备演练重跑会
  重复创建同名 issue**（幂等性被破坏，DR 重演变脏数据）；overwrite=false 也拦不住
  （同名检查根本没看到）。修法：翻页拉全量，拉取失败如实告警。
- **清单的 task_key 仍从文件名反推**（`service/dr_service.go`）：RPO 报告那条已改成
  用任务表解析，清单这条还是按 "-" 切第一段 ⇒ key 带 "-" 时对不上任何任务。

## [v0.20.0] - 2026-10-25

### Fixed

两轮 verifier 审计（同步执行器 / 备份灾备）发现的六条数据安全缺陷：

- **强推放行的"消费"没绑定 target_ref**（`dao/force_push_approval_dao.go`、
  `service/forcepush_store.go`、`executor/`）：判定（IsApproved）按 target_ref 绑定，
  消费（ConsumeApproved）却不绑定、还取"最新一条 approved" ⇒ 被消费掉的可能是另一条放行，
  真正被授权的那条仍然 approved 且未消费 ⇒ **同一次人工放行可以反复授权覆盖**，
  "一次性"变成常驻后门。修法：消费与判定用同一套条件（绑定 target_ref、排除已撤销），
  判定时用的 targetSHA 一路带回消费点。
- **`git_push_prune` 无条件删目标分支**（`executor/executor.go`）：push 成功后紧接着推
  `:refs/heads/<tgt>`（git 语义＝删除该分支）—— 任何勾了它的单分支任务，每次同步结束
  目标侧该分支都没了（目标 HEAD 就是该分支时则是"每次同步都失败"），而任务报 success。
  语义应是"删除目标上**源已不存在**的同名分支"。修法：prune 条件化；源端删了分支时
  不再把本地残留推回去；源端删分支不再让整次同步失败（放宽 fetch refspec +
  失败回退全量 fetch，区分"源端删了"与"连不上"）。
- **多分支（glob）任务的分歧保护整体失效**（`executor/advanced.go`）：glob 被当分支名
  传给 git rev-list ⇒ 必然报错 ⇒ 旧实现 fail-open 放行 ⇒ block 不拦、
  backup_on_demand 不备份，随后强推照常执行（目标侧独有提交被覆盖，任务仍报 success）。
  修法：按实际要推的分支逐分支判定；"算不出来"只有目标分支不存在时才能放行，
  其余情况 fail-closed。
- **多分支首次执行不做分支对齐**（`executor/executor.go`）：clone 只把默认分支建成本地
  分支 ⇒ glob 不含默认分支时整次同步失败；含默认分支时只同步了 1/N 个分支，报告却
  是 success。修法：clone 之后也 align。
- **冷备完整性清单零校验却报"通过"**（`executor/manifest.go`、`executor/bundle_ops.go`）：
  清单只认 `.bundle`，而 zip/加密产物形态不在其中 ⇒ 配了 `backup_format=zip` 的部署
  清单里一条都没有，校验却回 "merkle root matches"（假绿灯），发到异地的密文件也不在
  任何哈希覆盖范围内。修法：产物后缀一处定义四处共用；零条目时明确报
  "没有可校验的冷备产物"。
- **RPO 报告把不同任务合并成一条**（`service/dr_service.go`）：任务 key 从文件名按 "-"
  切第一段反推 ⇒ key 带 "-" 时两个任务合成一条指标，该指标取最新那份的时间 ⇒
  **停更 3 天的任务被另一个刚备份的任务"洗白"**，超标不报警。修法：任务 key 的权威
  来源改为任务表（按文件名前缀最长匹配映射回真实 key）。

### Fixed（并发与可用性）

- **手动触发完全绕过同 taskKey 互斥**（`service/task.go`）：cron/webhook 走
  RunTaskWithTrigger 有互斥，手动触发/重试/重建/自动补偿全走 RunTaskAsync ——
  函数体里根本没有 guard 调用；workdir 按 taskKey 共享 ⇒ 并发跑多份会互相踩 ref 锁。
  修法：受理时同步抢锁，抢不到就返回 ErrTaskRunning。
- **post_exec 脚本无超时**（`executor/executor.go`）：它跑在收尾的 defer 里，脚本挂住 ⇒
  run 永远停在 running、同 taskKey 锁与全局并发槽一起泄漏，挂够次数整个服务的同步
  全部起不来。修法：CommandContext + WaitDelay。

## [v0.19.0] - 2026-10-25

### Fixed

- **元数据备份只采集 open PR，且只取第 1 页**（`service/metadata_service.go`）：
  列表端点按状态过滤，不传状态 = 只返回 open（GitHub/Gitea/Forgejo 的默认）
  ⇒ **已合并/已关闭的 PR 被静默丢弃**，而真实仓里那是绝大多数。
  后果：① 快照不完整（灾备回灌缺历史）；② 回灌侧的「PR 状态跟着回灌」
  根本无从触发 —— 快照里压根没有 closed/merged 的 PR，那个修复等于永远走不到。
  另外原来一次性 `PerPage: max_items` 会被 SDK 截成 100 且不翻页
  ⇒「上限 500」实际只拿到 100 条，且没有任何告警。
  修法：open 与 closed 两侧都查再合并（平台没有 "all" 这个过滤值；
  closed 一侧在 GitHub/Gitea 上同时覆盖「已关闭」与「已合并」——
  合并态在数据模型里就是 state=closed + merged=true）；分页拉取；
  合并后按更新时间倒序再截断（否则「open 侧就顶满上限」会把 closed 侧整批挤掉）；
  一侧失败要告警（静默少一半比报错更坏）。

## [v0.18.0] - 2026-10-25

### Fixed

四条并发/回灌缺陷（复审 histsync apply/push、mirror publish、metadata restore 的第二批）：

- **同通道并发发布没有真互斥**（`service/mirror_service.go`）：唯一的保护是
  `HasRunningByChannel`（查 DB 有没有在跑的 run），那是 **check-then-act** ——
  「查」与「建 run 记录」之间有窗口，两个并发请求可以同时查到"没有"，各跑一遍。
  而真正提供互斥的通道锁 `lockChannel` **只在 `ensureRepo` 里持有**，
  也就是只覆盖了克隆/fetch，**真正的「推 tag + 推 main」全程在锁外**。
  修法：① 创建 run **之前**同步占位（try-acquire，占位持有到整段 run 结束）；
  ② 整段 run 持通道闸门（ensureRepo 的增量 fetch 会 `git reset --hard` 改工作区，
  而发布正是从工作区取材 ⇒ fetch 与发布交错会把发布内容改花）；
  ③ 预检也走同一把闸门，不读到"发布改到一半"的工作区。
- **并发发布会把 main 快照回退到旧版本**（`mirror/mirror.go`）：main 该指向谁
  是在**推 tag 之前**算好的（推完再算，远端已经有本次这个 tag，判断会失真），
  而「算」与「推」之间隔着一个网络往返 —— 并发发布者正好在这个窗口里发布了
  更高版本，此时我们再强推 main 就是**把公开仓的默认分支回退**
  （clone 公开仓 / `go get module@main` 的人拿到过期代码）。
  修法：推 main 前**重读**远端 tag 列表（**排除本次已推的 tag**，否则它自己
  就是"最高版本"，判断永远失真），发现远端已有更新版本就不动 main，
  并在报告里说明（新增 `MainUpdated` / `MainSkipped`）。
- **已合并/已关闭的 PR 回灌成"开着的 issue"**（`service/metadata_restore.go`）：
  PR 分支只调 CreateIssue、从不看 state ⇒ 早已合并的 PR 回灌后看着像一条
  待处理的请求（issues 分支本来就处理了 closed 状态）。
  修法：PR 状态跟着回灌，merged/closed 的回灌完立刻关掉。
- **overwrite 覆盖 label 颜色时不记账、不留痕**（`service/metadata_restore.go`）：
  走的是 UpdateLabel，计数却记成 created ⇒ 报告说"新建了 N 条"，实际是
  "改写了 N 条已存在的东西"（报告与事实相反）；颜色**一致**时也照写一次
  （无意义写入，还会改动 label 的 updated_at、白白触发下游 label 事件）；
  覆盖了目标侧的颜色（可能是人工改过的）却一声不吭。
  修法：① 颜色一致不写；② 覆盖单独计 `updated`，明细 action=updated；
  ③ 覆盖内容必须留痕（明细带"颜色 X→Y"，warnings 汇总点名改了哪些）；
  ④ overwrite 对不支持覆盖的类型（milestones/issues/prs/releases）必须告警，
     不能静默跳过（调用方以为覆盖了、实际没覆盖）。

### Changed

- **镜像发布与历史推送统一 git 后端**：此前硬编码 `gitbackend.Options{}` ⇒ 实际走
  native，与全系统其余部分（按 `cfg.Git.Backend` 建，生产是 gogit）不是同一个后端 ——
  同一份配置下两套后端，行为差异（可改写判定、超时、错误类型）就不可比。
- **`RestoreKindStat` 新增 `updated`**：覆盖更新与新建分开计数。

## [v0.17.0] - 2026-10-25

### Fixed

三条「公开化静默失败」缺陷（复审 histsync apply/push、mirror publish、metadata restore 时发现）：

- **同一行多处命中时痕迹替换错位**（`mirror/scrub.go`）：替换循环把**原始下标**用在
  **已被改动的行**上 ⇒ ①第二处及以后的痕迹没清干净（残留），②中间文本被吃掉，
  ③三处以上直接越界 panic（壳层 Recovery 收成 500，但 apply 记录停在 running
  且产物目录泄漏）。内置的 `StripInternalHost` 规则没有 Replacement（默认=删除），
  「用户只填 pattern」这个最常见配置正好落在删除语义上。
  修法：命中报告与替换都基于同一份快照，一次性替换所有命中（字面量替换）。
- **二进制/超限 blob 完全跳过痕迹清理**（`mirror/gitobj.go`）：走「原样保留」路径，
  只查 module path 残留 ⇒ 二进制里的密钥（`ghp_xxx` 等）原样进公开 module，
  而密钥类（mandatory）规则一次都不会触发 —— 规则形同虚设。
  修法：不能改写 ≠ 可以不管 —— 对这类 blob 仍跑一遍 mandatory 规则，命中即中止发布。
- **merged 裁决绕过身份改写**（`mirror/history/apply.go`）：merged 裁决的内容是
  人工/AI 给的**原文**，此前整体替换了已改写的源内容 ⇒ 身份改写与 gofmt 都被跳过。
  裁决内容里写一句「详见 git.enjoye.top/enjoydream/app/internal」，内网 module path
  就原样进公开仓 —— 而门禁全绿（注释既不是 gofmt 违规也不是类型错误）。
  修法：裁决内容也走同一条发布形态管线（身份改写 → gofmt → 痕迹清理）。

## [v0.16.2] - 2026-10-25

### Fixed

- **漂移检测加总预算**：每个漂移任务都要 fetch 一次源端才能算出 ahead/behind，
  耗时与「漂移任务数 × 单次 fetch 耗时」成正比。上游慢、任务多时
  （200 个漂移任务 × 30s 拨号超时）整轮能跑到几十分钟，而调用方（HTTP / 健康评分）
  早已超时 —— 服务端还在空转。修法：整轮 30s 预算，耗尽后剩余任务如实标「未检查」。

## [v0.16.1] - 2026-10-25

### Fixed

- **已存在的 pending 审批必须刷新到当前目标状态**：`RequestApproval` 见到同
  task+branch 已有 pending 就跳过 ⇒ 目标侧此后又变了（独有提交从 1 个变成 50 个）时，
  旧 pending 仍挂着、绑的还是**旧状态** ⇒ 运维批的是一份过期的描述。
  修法：已有 pending 时刷新它（reason / target_ref / created_at）。

## [v0.16.0] - 2026-10-25

### Fixed

- **backup_on_demand 兑现不了时 fail-fast，且不能被审批绕过**（`executor`）：该策略要求
  覆盖前先打回滚快照，但没配 `sync.backup_dir` 就打不了。此前**静默按 block 处理**，
  并落一条 pending 审批 ⇒ 运维一次"放行"就会在**没有备份**的情况下覆盖目标侧独有提交 ——
  那正是这个策略要防的数据丢失。修法：直接报配置错并**不产生任何审批申请**；
  配置没配好就该是配置错，不该能被审批绕过。
- **强推放行绑定到"被批准时的目标状态"**（`executor` / `service` / `dao` / `model`）：
  审批是"针对这一次分歧"的授权。目标侧若在审批之后又前进（独有提交从 1 个变成 50 个），
  旧审批不该继续适用 —— 否则一次"批 1 个独有提交"会变成"授权覆盖此后的一切"。
  修法：审批记录加 `target_ref`（申请时目标分支的 HEAD SHA）；判定时目标 SHA 变了
  ⇒ 旧放行不再适用，必须重新审批。
  （`ForcePushApprover` 接口的 `IsForcePushApproved` / `RequestApproval` 各加一个
  `targetRef` 参数 —— 外部实现方需同步。）
- **漂移检测给出真实的 ahead/behind**（`service/lifecycle_service.go`）：此前
  `rev-list --count A..B` 要求两个 sha 都在本地对象库里，而远端那个 sha（ls-remote 拿到的）
  没被 fetch 过 ⇒ 命令直接失败，旧实现静默给 0/0 ⇒ "漂移了多少"这个最该有的信息永远是空的。
  修法：先把源端分支 fetch 下来（带凭证，私有仓必须）再算；fetch 失败则明说原因。
  同时把比对分支从 `TargetBranch` 改成 `SourceBranch` —— 工作区里的本地分支是克隆**源端**时
  检出的那个分支，用 TargetBranch 去找在源/目标分支不同的任务上必然找不到
  （恒报 "cannot resolve refs"）。

## [v0.15.0] - 2026-10-24

### Fixed

- **强推放行可撤销**（`service` / `dao` / `model`）：放行是"人工授权覆盖目标侧独有提交"，
  批错了要在**兑现之前**收回；而且已经放行、但因别的原因还没推成功时，授权也不该继续挂着。
  此前没有撤销口子 —— 唯一的"取消"办法是等它被用掉，而那正是最不该覆盖的时刻。
  修法：放行记录加 `revoked_at` / `revoked_by`；`IsApproved` 同时排除已撤销与已用掉；
  新增 `ForcePushStore.Revoke(id, actor)`。记录保留（谁批的、谁撤的、什么时候）可查。
- **backup_on_demand 兑现不了时说清楚为什么**（`executor`）：该策略要求覆盖前先打回滚快照，
  但没配 `sync.backup_dir` 就打不了。此前静默按 `block` 处理 ⇒ 策略与实际行为不符
  （操作者以为配了"先快照再覆盖"，实际被拦下），且看不出原因，像是工具随机拦的。
  修法：错误文案点名 `sync.backup_dir` 并说明"本次按 block 处理"。

### Changed

- go-git-platform 抬到 **v0.97.0**：gogit 后端的 http/https 传输加了
  **拨号超时 30s / 响应头超时 60s / TLS 握手超时 15s**。
  此前 go-git 的默认传输（`http.DefaultTransport`）**没有任何超时** ⇒ 上游"连不上/
  连上不回"时 git 操作会一直挂着，调用方只能等自己 context 的超时兜底
  （实测：GitHub 间歇性不可达时一次克隆卡到操作系统默认的 TCP 重试超时，约 2 分钟）。

## [v0.14.0] - 2026-10-24

### Fixed

- **强推放行改为一次性**（`executor` / `service` / `dao` / `model`）：契约写的是
  「Admin **一次性**放行后允许**本次** force」，但实现只查 `approved` 标志 ⇒
  一次人工放行变成该任务+分支上的**常驻后门**，之后每次覆盖目标侧独有提交都无人复核。
  修法：放行记录加 `consumed_at`；分歧检查把「用掉了这次放行」如实报给调用方，
  推送**成功后**由调用方消费掉。下次同任务同分支再出现分歧，必须重新审批。
  （`ForcePushApprover` 接口新增 `ConsumeForcePushApproval` —— 外部实现方需同步。）
- **失败时不再一律删掉工作区**（`executor`）：失败即删 ⇒ 下一次执行被迫全量克隆，
  「增量 fetch」（大仓的主要成本）收益在第一次失败后归零；而失败常与本地状态无关
  （推送被分歧保护拦下、鉴权失败、网络抖动）。修法：工作区**可用**就保留（下次增量 fetch），
  **坏了**（克隆没成功/被中断，HEAD 解析不出来）才删。
- **漂移检测的判词与计数**（`service/lifecycle_service.go`）：此前只要两端 ref 不等
  就一律报 `diverged`，且 ahead/behind 用 `rev-list` 算 —— 远端提交没 fetch 进本地对象库时
  该命令直接失败，静默给出 0/0，于是「漂移了多少」变成「不知道」却看着像「没有」。
  修法：区分 `diverged` / `local ahead` / `remote ahead`；算不出数量时明说
  「ahead/behind unknown」而不是给 0/0。

### Changed

- `ErrBackupDisabled` 导出（原 `errBackupDisabled`）：壳层据此把「冷备未启用」映射成
  可读提示，而不是笼统的 500。
- `VerifyBackupManifest`：还没有冷备清单时返回可读结果（`ok:false` + 说明该先做冷备），
  不再是 500 `load manifest: no such file or directory`。

## [v0.13.0] - 2026-10-24

### Fixed

本轮在「GitHub ↔ 自建 Forgejo 双向同步」实测中定位并修掉的 core 侧缺陷。
前三条是**报成功但数据错**级别：任务状态显示成功，目标侧实际没前进 / 目标侧独有提交被覆盖。

- **增量同步永不前进**（`executor/fetchRepo`）：`git fetch` 只更新
  `refs/remotes/origin/<branch>`，**本地分支仍停在旧提交**；而 push 推的是
  `refs/heads/<branch>`（本地）。于是目标侧永不更新，git 回 `already up-to-date`
  被当成成功 —— **首次克隆正常，第二次起每次都空转**。
  修法：fetch 之后把本地分支对齐到源端 ref（HEAD 在该分支上用 `reset --hard`，
  否则用 `update-ref` 只动 ref，不牵动别的分支）。
- **分歧保护自我失效**（`executor/checkDivergencePolicy`）：检查目标分叉时 fetch
  **没带凭证**（自建实例/私有仓/过期证书连不上），而 fetch 失败被当作「无分歧风险」
  直接放行 ⇒ 目标侧独有提交被 force push 覆盖，**任务仍报成功**。
  修法：fetch 带上平台凭证；连不上时**fail-closed**（本地若已有该目标分支的远端跟踪
  ref，说明目标确实有这个分支，必须报错让人工介入）。
- **执行结束回写状态抹掉并发修改**（`service/task_service.go`）：回写用整行
  `Save(task)`，而 task 是**执行开始时**的快照 ⇒ 执行期间改的 `force_push_policy` /
  `cron` / 开关会被旧快照悄悄改回去（实测：一次 cron 执行把刚改的
  `force_push_policy=allow` 还原成 `block`，表现为「改了没生效」）。
  修法：回写只碰自己拥有的两列（`last_run_at` / `last_status`）。
- **cron 锁 TTL 与续期间隔冲突**（`service/concurrency.go`）：续期间隔是**锁级固定值**，
  而 cron 锁 TTL 曾等于续期间隔 ⇒ 第一次续期就撞上 key 过期，锁从未被续上；
  锁只在前 10 秒有效，之后多实例可并发跑同一任务。
  修法：cron 锁 TTL 提到 `3×renewInterval`，**并在本次执行结束后显式释放**
  （不释放 = 续期成永久锁 ⇒ 之后每次 tick 都拿不到，cron 静默停摆）。
- **已设的 cron 清不掉**（`model.UpdateTaskRequest.Cron`）：曾是普通 string，空串与
  「没传」不可区分 ⇒ 一旦设了 cron 就再也改不掉（只能删任务重建）。
  修法：改 `*string`（nil=不修改 / 空串=清空）。
- **`git_tags=true` 从来没把 tag 推到目标端**（`executor/push`）：主推送只带分支
  refspec，tag 只在 fetch / bundle / backup-remote 里被用到。修法：tag 单独推
  （不覆盖已存在的 tag，等同 `git push --tags`）；批量失败时退化成**逐个推** ——
  git 的批量 push 是全有全无，一个冲突的 tag 会把其它本来没问题的 tag 一起挡住。
- **分歧错误文案里的「独有提交数」是错的**（`executor/divergentError`）：用的是
  **有上限截断的展示列表长度**（maxDivergentLog=5），目标侧只有 1 个独有提交时文案写
  「has 5 commit(s)」。修法：改用 rev-list 的真实 behind 计数。
- **`GetAPIURL` 把 github.com 拼成 `github.com/api/v3`**（`model/platform.go`）：那是
  **GitHub Enterprise** 的路径，github.com 的 REST API 在 `api.github.com`
  ⇒ 按旧逻辑建出来的 GitHub 平台必坏。修法：已知 SaaS 实例用整域名基址表
  （与 SDK 的 `knownHostPlatforms` 对齐），并加交叉校验测试。
- **glob 多分支两处非法 refspec**（`executor`）：`git clone --branch 'release/*'` 与
  `git fetch origin 'release/*'` 都不是合法用法 ⇒ 多分支任务从来跑不起来。
  修法：多分支走全量 clone / 全量 fetch，再按 glob 建出本地分支。
- **镜像引擎增量 fetch 不更新工作区**（`service/mirror_service.go`）：镜像发布从
  **工作区**取材，fetch 后工作区还是旧的 ⇒ 每次发旧快照。修法：fetch 之后把工作区
  对齐到源端默认分支。
- **镜像发布没把平台 TLS 设置传给 go-git 传输**（`mirror` + `service`）：
  `TransportAuth()` 只产出 `transport.AuthMethod`，不带 TLS 开关 ⇒ 自建实例
  （自签/过期证书）的「远端一致性检查」必然失败、发布直接中止。修法：显式传
  `InsecureSkipTLS`，并按 host 找回目标所属平台补上它的 TLS 策略。

### Added

- **历史同步的端到端门禁测试**（`service/history_e2e_test.go`）：core 层跑完整条流水线
  —— 建通道 → 配目标 → 裁决 → 预检 → 移植 → 推送 → 公开仓真的前进 → 审计链完整 →
  回滚 → 再推。含**冲突裁决路径**（内容级断言：产物里确实是裁决后的内容）与
  **source_branch 路径**（发布内容来自指定分支而非 HEAD）。
- **门禁守门人**（`service/history_gate_guard_test.go`）：编译不过的树不许推出去
  （apply 状态 failed + 推送被拒 + 远端拿不到坏文件）；产物在 apply 之后被改动，
  推送被拒。
- **身份改写的残留与边界测试**（`mirror/residual_test.go`、`mirror/rewrite_git_test.go`、
  `mirror/gate_test.go`）：二进制/超限文件里的内网标识 ⇒ 中止发布；symlink 目标过改写；
  克隆 URL（`.git` 后缀）与 scp 形式克隆地址整体改写；`Rewriter.Pending` 判据。
- **DAO 层索引回归测试**（`dao/history_dao_index_test.go`）：待推送产物清单必须走索引
  （`EXPLAIN QUERY PLAN` 钉住，不许退回 `SCAN history_runs`），语义与旧实现逐条对齐。
- **锁的续期守门人**（`lock/renew_test.go`）：钉住 `oekit/redisx` issue #33 的修复 ——
  `Unlock` 后不留孤儿续期 goroutine、不打「锁丢了」的 WARN（真 Redis，不可用时 skip）。

- **镜像发布支持痕迹清理**（`mirror.Options.ScrubRules` + `model.MirrorChannel.ScrubRules`）：
  身份改写只管 **module path**，而内容里还有别的内网标识 —— 内网 registry 地址、
  部署代号、令牌。它们原样进**公开 module** 就是泄漏（公开 module 任何人能 `go get`）。
  历史同步侧早就有这套规则，镜像侧没有 —— 同一个仓、两条发布链路、两套公开化口径。
  - 痕迹原语从 `mirror/history` **上提到 `mirror` 包**（`mirror/scrub.go`），
    `history.ScrubRule` 等改为**类型别名** ⇒ 上层（model / service / 报告）零改动，
    且不存在两份实现。改写顺序与历史同步侧一致：rewrite → gofmt → scrub。
  - `auto` 规则按 Replacement 替换（为空则删除命中内容）；
    `mandatory`（密钥类）**中止发布** —— 留痕不等于可以发布，密钥进公开 module 就是泄漏
    （历史同步侧是「该文件不发布」，镜像发布是整棵树，只能整棵中止）。
  - 报告里带 `ScrubHits`（密钥类不回显原文，只标记位置）。
- **镜像目标支持 SSH 主机密钥钉扎**（`insecureSkipTLS` / `hostKeyFingerprint` /
  `knownHostsPath`）：目标侧之前**没法钉** —— 于是同一次发布里
  「检查路径」无 known_hosts 就硬错（fail-closed）、「推送路径」却用 accept-new（TOFU），
  **两套策略相反**。现在两个路径都从同一份 `AuthConfig` 走，配了指纹就都校验。
  钉扎信息**落库**（丢了等于没钉：重启后悄悄退化成不校验）。
- **痕迹清理的发布侧守门人**（`mirror/scrub_publish_test.go`）：auto 规则清掉内网标识；
  mandatory（密钥类）命中 ⇒ 中止发布且远端不留任何引用。

### Changed

- **一键同步（HistorySync）只跑一遍流水线**：plan/resolve 一次、物化一次、门禁一次。
  旧实现是「先 `HistoryPreview`（临时目录物化 + 门禁）再 `applyRun`（产物目录物化 + 门禁）」
  —— 实仓上 plan+resolve≈65s、物化≈50s、类型门禁≈60s，白跑一遍（一键同步时间翻倍）。
  更要紧的是**一致性**：两遍算出的 head 可能不同（两次计算之间仓变了），
  预检报告说的就不是真正要推的那棵树。现在预检报告与执行记录**出自同一份物化结果**。
  - 新增 `planAndResolve` / `materialize` / `previewFrom` 三个共享步骤，
    独立调用的 `preview` 与 `apply` 各自算一遍（两次调用之间仓可能变了，必须重算）。
  - 新增 `HistoryService.MaterializeRuns()`（物化次数可观测性指标）。
- **「发布形态」单一实现**（`mirror/rewrite.go` 的 `Rewriter.PublishForm` / `GofmtNormalize`）：
  = 身份改写 + gofmt 归一化。镜像发布侧此前**只改写、不归一化**，历史同步侧改写后还要 gofmt
  ⇒ 同一份源码经两条链路发布出**不同的字节**（import 顺序因 module path 改写而翻转）
  ⇒ 公开仓的 gofmt CI 挂、`go get` 用户拿到未格式化代码，而**类型门禁看不出来**
  （编译不看 import 顺序）。`mirror/history` 的 `normalizeSource` 已删除，改调公共实现。
- **镜像发布：覆盖与盲推拆成两个开关**（`mirror.Options`）：
  - `AllowOverwrite`：**只**允许覆盖 tree 不一致的同名 tag；
  - `AllowUnverifiedPush`：远端不可达/认证失败时盲推（**新开关，默认关**）。
  原实现里 `AllowOverwrite` 顺带放行了盲推（文档没写）——
  一个开关同时管「覆盖已发布版本」与「查不到远端状态」，等于把两个风险捆在一起授权。
- **镜像发布：tag 与 main 拆成两次推**（`mirror/mirror.go`）：一次 push 带两个 refspec 时，
  公开仓保护默认分支会拒掉 main 那个 ref，而没有 `--atomic` 时
  **tag 其实已经推上去了**，core 却返回失败、壳层把它记成「发布失败」——
  报告与事实相反。现在先推 tag（对外可见的 module 版本），再 best-effort 推 main
  （失败只记警告，不影响发布结论）。
- **镜像发布：内容一致就不重推 tag**（`mirror/mirror.go`）：幂等重跑不该改写
  对外可见的 tag 对象 —— tag 的 hash 变了，**已经 pin 了 pseudo-version**
  （形如 `v0.0.0-<时间>-<commit12>`）的消费者就拉不到那个版本了。
  触发场景：源仓「重打」同名 tag（内容不变、提交元数据变了）⇒ 本次合成的
  commit 与远端已有的不同、但 tree 相同。现在这种情形**什么都不动**，
  报告里用 `TagAlreadyPublished` 标注。
- **镜像发布：main 快照不被补历史回退**：main 是公开默认分支
  （`git clone` 公开仓 / `go get module@main` 拿的是它），必须始终指向最新发布的版本。
  原实现是「main ← 本次发布的 tag」⇒ 先发 v1.0.0、再补发 v0.9.0 会把 main 回退到 v0.9.0。
  现在只有本次 tag 比远端已有版本更新时才更新 main（`mirror/version.go` 的版本比较）。

- **历史同步的门禁落在产物上**：`applyRun` 对**产物目录**跑真实门禁（gofmt + 全量类型
  检查），结论以结构化形式写进执行记录（`gate_report`：`ok` / `head` / 失败细节）。
  门禁不通过时 apply 状态为 `failed`（如实反映「这棵树推出去编译不过」）。
- **推送前重新核对「门禁结论 + 产物路径 + 产物 HEAD」三者一致**（`verifyPushableProduct`）：
  一致 ⇒ 门禁验过的就是即将推出去的那棵树；任一不一致 ⇒ 中止、不推送。
  **该闸门不可绕过**：`Force`（忽略阻塞项）与 `ForcePush`（覆盖远端）都不越过它。
- **门禁错误的内网标识与本机路径脱敏**：错误文本会流进模型上下文与日志，而通道 DTO
  不暴露 `module_source` / `host_source` —— 错误文本就成了内网标识外流的口子。
  内网标识（含 module path 去掉主机段的部分）替换为 `[内网标识已脱敏]`；
  本机绝对路径（用户主目录、Go module 缓存）替换为 `[本机路径已脱敏]`。
  定位信息（`file:line:col`）原样保留 —— 那是诊断的关键。
- **module 规则额外编译 scp 变体**：`git@host:org/repo.git` 的路径分隔符是 `:`，
  module 规则按 `/` 匹配压根碰不到它 ⇒ 内网组织名与仓库名原样进公开仓。
  变体把源/目标的**第一个**分隔符换成 `:`（报告里不单列，执行时照常生效）。
- **`history_runs` 补复合索引**（`model/history_channel.go`）：`(kind, status)` 与
  `(channel_id, kind)`。待推送产物清单这条查询挂在**每次 apply 与每次 push 的热路径上**，
  旧实现是全表扫描（1 万行时 `EXPLAIN` 给出 `SCAN history_runs`）。
- **`ListPendingProductDirs` 改成一条 SQL**（`NOT IN` 子查询 + `Pluck`）：
  旧实现全表捞整行、再在内存里做差集。
- **身份镜像的空仓判定改用 `errors.Is(err, transport.ErrEmptyRemoteRepository)`**：
  旧实现用 `strings.Contains(err.Error(), "empty")` —— 任何含 "empty" 的错误
  （`empty git-upload-pack given`、`cred session: empty secret`）都被当成空仓库，
  于是「一致性检查失败」被降级成「跳过」⇒ 可能覆盖已发布的同名 tag，而报告说「没覆盖」。
- **`mirror.TagReport` 补 `ResidualFiles`**：仍带着内网标识的文件清单（非空即中止发布）。
  `ReplacedFiles` 的语义收紧为「内容**真的**被改写」的文件。

- **痕迹清理原语上提到 `mirror` 包**（`mirror/scrub.go`）：`mirror/history` 侧改为类型别名
  （`history.ScrubRule` / `ScrubHit` / `ScrubResult` / `ScrubSummary` / `ApplyScrub` …），
  **调用方零改动**，但不再有两份实现。

### Fixed

- **远端判定统一到一处**：① `ensureRemote` 在 `service` 与 `mirror/history` 各有一份
  （URL 列表为空的处理还不一样）⇒ 导出 `history.EnsureRemote` 单一实现。
  ② `isEmptyRemoteErr`（服务侧）用字符串匹配三个子句，**真正的空仓一个都没命中**
  （实测：空仓 = `remote repository is empty` = `transport.ErrEmptyRemoteRepository`），
  于是首次发布到空远端时预检报「远端状态未知」；
  而 `"not found"` + `"refs/heads/"` 那一支反过来会把「远端不存在 / 认证失败」
  误判成「空仓库(首次发布),推送会创建该分支」。现在按 `errors.Is` 精确判空，
  与镜像发布侧同一套判定。

- **历史同步两步法（apply → push）此前根本不跑类型门禁**（第四轮实测）：全仓唯一的门禁
  调用点只有预检与身份镜像；apply 往执行记录里写的是一句占位文字，push 完全不看门禁 ——
  于是「源仓里有编译不过的包」照样被推到公开仓，而报告看上去一切正常。
  现在门禁跑在产物上、结论入记录、推送前核对（见上）。
- **产物仓的 HEAD 一直是游离（detached）状态**（`mirror/history/apply.go`）：
  go-git v5.19 的 `Checkout(Hash: ...)` 内部走 `setHEADToCommit`，而它**无条件把 HEAD
  写成游离的 hash 引用**。于是产物仓里提交不会移动分支、`git status` 显示
  "HEAD detached"、按 HEAD 取树的脚本取到的是游离态。apply 结束后恢复 HEAD 的符号引用。
- **身份镜像发布后公开仓仍留内网标识**（第四轮实测）：
  - `https://git.enjoye.top/enjoydream/app.git` 整条原样进公开仓（`.git` 被当成
    module path 的延续字符 ⇒ 边界不成立），且是「半改半留」；
  - >8MB 与含 NUL 的 blob 走「原样保留」路径时，内网标识原样保留，而报告写着
    「二进制被排除在改写之外」；
  - symlink 的目标从不改写。
  现在：`.git` 后缀特判 + scp 变体、symlink 目标过改写、残留一律**中止发布**并列出文件。
- **合并区域合成的方向性**（`mirror/history/merge.go`）：只在一侧插入、另一侧相同的情形下
  双向合成，修复「一侧新增被另一侧吸收后内容丢失」。

## [v0.12.0] - 2026-10-23

### Added

- **历史同步（双仓内容差异发布）**：新增 `mirror/history` 包——两个各自有完整历史的
  仓库之间按**内容差异**同步。与镜像中心的「身份镜像」并存，语义不同：
  那边是同一仓库的多个身份，这边是内网源树 → 公开目标树的内容移植。
  - `Plan` / `Diff`：生成同步计划（逐文件处置：带过去 / 排除 / 改写）。
  - 冲突规则（`ConflictRuleConfig`）：机械可判的冲突自动裁决。
  - `ScrubRule`：痕迹检测与清理（内网标识泄漏到公开树的防护），强度分
    `auto` / `mandatory`。
  - `Resolve`：为 hold 文件计算解法（`keep_target` / `take_source` / `merged`），
    并标出是否仍需人工介入。
  - `Dossiers`：未解决冲突的完整卷宗，可渲染成 Markdown 交 AI 或人审。
  - `Materialize` / `Verify`：把计划落到「预期目标树」+ 发布前门禁（gofmt 等）。
  - `Push`：按通道目标的顺序逐个推送、各自凭据，任一失败立即中止。
- **通道优先的历史同步 API**（`service/history_service.go` /
  `history_channel_service.go` / `history_preview.go`）：配置只在通道里，执行按
  channel id 进行，调用方不重传规则、也不回传服务端临时路径。DTO 与 Go 内部类型
  解耦（规则种类用字符串、痕迹模式用正则源码）。执行记录进哈希链。
- **历史同步的持久层与模型**：`dao/history_dao.go`、`model/history_channel.go`、
  `model/history_override.go`。

### Changed

- `typeCheckGate` → `TypeCheckGate`（由未导出转导出）。
- `github.com/sergi/go-diff` 由间接依赖升为直接依赖（内容差异计算要用）。

## [v0.11.0] - 2026-10-22

### Changed

- **依赖地板抬到真最新**：oekit `core` v0.6.0→**v0.12.0**、`pkg` v0.11.0→**v0.21.0**、
  `concurrency` v0.10.0→**v0.20.0**、`logx` v0.7.0→**v0.7.1**、`redisx` v0.7.6→**v0.10.0**、
  go-git-platform v0.90.1→**v0.96.0**（go 指令 1.27.2→1.27.3，与 go-git-platform 对齐）。
  `pkg` 由间接依赖升为直接依赖（health/strutil 开始直接消费 `convert`/`slicex`/`stringx`）。
- **手写并发原语收编 oekit `concurrency`**（本轮主体，净减代码）：
  - `service/concurrency.go` 本地并发闸门 `chan struct{}` → `syncx.Gate` + `TryAcquire`
    （满额即拒语义与原 `select/default` 逐位一致，release 幂等）；
    信号量续期 watchdog 的手写 ticker → `loop.Run`（FirstDelay 复刻「先等一个周期」，
    退出信号由 stop channel 换成 ctx 取消）。
  - `service/health_service.go` 逐任务 channel + 信号量扇出 → `syncx.FanInLimitCtx`：
    并发上限由引擎内建、按 index 序返回、panic 落槽不丢结果；ctx 取消时不再启动新工作
    （原实现的 goroutine 会在信号量上一直排队到 ListHistory 自己超时）。
  - `service/cleanup.go` 三 goroutine + channel → `syncx.FanInErr`（逐槽 panic 收编 +
    结果按槽位序），周期清理 ticker → `loop.Run`。
  - `service/lifecycle_bg.go` 生命周期 ticker → `loop.Run`（panic 隔离：单轮失败只记日志，
    不中断循环——原实现里一次 panic 会杀死整个循环）。
  - `service/mirror_service.go` per-key 互斥表（`sync.Map` + 类型断言）→ `syncx.KeyedGate`
    （cap=1 → 每个通道一把锁，Acquire 感知 ctx 取消）。
  - `mirror/verify.go` 手写固定间隔重试循环 → `retry.Do`（退避等待感知 ctx 取消）。
- **`health/**` 工具函数收编 oekit `pkg`**：手写 `atoi` → `convert.Str2Int`、
  `toFloat` → `convert.Str2Float64`、`uniqueKeepOrder`/`uniqueStrings` → `slicex.Unique`+
  `slicex.Filter`（两处逐字重复的保序去重合并为一份口径）、手写 `minInt`/`maxInt` → 内建
  `min`/`max`。
- **`service/retry_policy.go`**：`pruneLocked` 的手写 O(n²) 选择排序 → 标准库 `slices.Sort`
  （1000 条目时 10⁶ → 10⁴ 次比较，排序键与保留策略不变）。
- **`pkg/proclog`**：`logx.SetDefault(logx.NewSlogLogger(...))` → `logx.UseSlog(...)`（等价简写）。
- **手写排序/取址收编标准库与 oekit `pkg`**：
  - `executor/bundle.go` 与 `executor/bundle_ops.go` 两处手写 O(n²) 冒泡排序
    → 标准库 `sort.Strings` / `sort.Slice`（两处是同一逻辑的复制）。
  - `executor/drdrill.go` 与壳层 `internal/metrics/metrics.go` 两份逐字同构的
    `sortedKeys` → 标准库 `slices.Sorted(maps.Keys(m))`。
  - `executor/executor.go` 的 `timePtr` → oekit `pkg/ptrx.Of`。
- **CSV 拆分跨仓统一**：core `executor` 与壳层 CLI 各有一份逐字相同的
  `splitCSV`/`splitCSVNonEmpty`，统一到 oekit `pkg/stringx.SplitCSVNonEmpty` 一份
  （oekit pkg v0.22.0 新增，见下「收编上游新原语」）。
- **分页缺省与上限单一事实源**：core `dao`、壳层 `converter.PageToOffset`、
  壳层 `mirror` 的 `parsePage` 各写一份钳制，缺省值还分 50 与 20 两种。
  现在常量只在 `dao.DefaultPageSize` / `dao.MaxPageSize` 定义一次。
- **`pkg/strutil`**：`Itoa`/`Itoa64`/`BoolFact`/`TruncateRunes` 四个函数体委托给 oekit
  `convert`/`stringx`（**签名一律不变**——本包是跨仓公开 API）。按字节 `Truncate`、
  `CSVEscape`、`SanitizeFileToken`、`SanitizePathToken` 保留本地实现：oekit 无等价物，
  且 `pathx.SanitizeFileName` 的语义相反（取最后一段 vs 保留整串），替换会撞名。
- **收编上游新原语（oekit pkg v0.22.0）**：本轮曾为消费方缺口在本地实现过
  `MatchGlob` / `IsSafeFileName` / `SplitCSVNonEmpty` 三个原语，上游已补齐同名原语，
  **本地实现全部删除、改为直接调用 oekit**（`pathx.MatchGlob` / `pathx.IsSafeFileName` /
  `stringx.SplitCSVNonEmpty`）——本地不再有第二份口径。
  两处上游实现比本地更正确：
  - `pathx.MatchGlob` 把「`*` 是通配符」的判定**前置于**字面量比较——本地实现
    顺序反了，模式里的 `*` 会被当成字面量（`MatchGlob("a*b", "a*b")` 本地返回 false、
    上游返回 true）；
  - `stringx.SplitCSVNonEmpty` 全空白输入返回 **nil**（本地返回空切片）——
    调用方用 `!= nil` 区分「没配」与「配了空」，空切片会把两者混同。

### Added

- **`dao.DefaultPageSize` / `dao.MaxPageSize`**：分页缺省与上限的常量（50 / 200）。
### Fixed

- **同一 glob 表达式在 core 内有三份语义各异的实现**（此前必现的行为不一致）：
  `executor/advanced.go` 的递归版（`*` 跨 `/`）、`health/filter.go` 的
  `path.Match` 版（不跨 + 子串兜底）、`service/provider_helper.go` 的
  `filepath.Match` 版（不跨）。现收敛为 `strutil.MatchGlob` 一份，口径为
  **`*` 跨 `/`、`?` 匹配一个 rune**。三处行为变化：
  - 平台仓库过滤（`provider_helper.go`）此前用 `filepath.Match`（不跨 `/`），
    而匹配对象是仓库全名 `owner/repo`——于是 `*` 这类模式**永远匹配不到**，
    等于配了等于没配（`exclude_globs: ["*"]` 拦不住任何仓库）。现在按直觉生效。
  - `health` 过滤的 `*foo*` 子串兜底此前与 `path.Match` 重复且对中间含 `*`
    的模式（如 `a*b`）按字面量找（几乎永不命中）；现在按 glob 正常语义匹配。
  - `?` 由**按字节**切改为**按 rune** 切——此前中文名会被切出半个字符。
- **bundle 名可逃逸到父目录**（`service/dr_service.go` 的 `RunDRDrill` / `BatchDRDrill`）：
  原校验是 `filepath.Base(name) != name`，而 `filepath.Base("..") == ".."` —— `".."`
  会被放行，随后 `filepath.Join(backupDir, name)` 把路径指到 backup 目录的**父目录**。
  改用 `strutil.IsSafeFileName`：拒 `"."` / `".."` 段、绝对路径、Windows 盘符与 UNC。
  同款校验在壳层 `biz/handler/git_sync/backup_service.go`（verify / restore bundle）
  也是同一个洞，一并收敛到本函数。
- **分布式信号量续期可复活已过期槽**（`lock` 包原手写实现）：原 `renewScript` 只判
  「成员存在于 ZSET」而不判是否已过期，而 `Acquire` 清理过期槽后其配额可能已被其他持有者
  接管——此时 `Renew` 把过期槽"复活"即导致全局并发超限。改用 oekit `redisx/distlock.Semaphore`
  后，续期要求 `score > now`（只续未过期的槽），且 `Acquire` 对同一 identifier 幂等刷新。
  Redis key 布局保持 `git-sync:semaphore:<key>` 不变（滚动升级期新老实例看同一把信号量），
  并新增两条 miniredis 回归测试钉住 key 布局与「过期槽不得被复活」。

### Removed

- **`lock.LocalLock`（进程内互斥）**：三仓均无生产调用方（仅自身测试），且其「无限指数退避
  直到 ctx 取消」的锁语义 oekit `retry`/`poll` 均表达不了（两者都是有界重试），留着只会
  被误用成第二套锁语义。连同其测试一并删除。

### Breaking

- `lock.Semaphore` 的 `Renew` 返回值由 `error` 改为 `(bool, error)`——`false` 表示槽已丢失
  （过期回收或已被释放），调用方须据此停工而非继续续期；`Cleanup` 返回值由 `error` 改为
  `(int64, error)`（被清理的槽数）。实现改为内嵌 `*distlock.Semaphore`。
- `lock.NewSemaphore` 的 client 参数由 `*redis.Client` 放宽为 `redis.UniversalClient`。

## [v0.10.2] - 2026-10-18

### Changed

- **依赖升 go-git-platform v0.90.1、oekit concurrency v0.10.0 / logx v0.7.0 / redisx v0.7.6**(地板对齐;
  concurrency 新增 breaker 三态/计数触发、retry DelayHint/JitterRatio、async PanicError/Runner、
  loop/syncx/budget 等均为增量,本仓所用 GoSafe/retry.Do API 不变)。
- **适配 logx v0.7.0 破坏变更**:`ParseLogLevel` 签名改 `(Level, error)`——proclog 改用
  `ParseLogLevelOr(level, LevelInfo)` 免判空形态,语义不变(配置错退 Info)。

## [v0.10.1] - 2026-10-17

### Changed

- **依赖升 go-git-platform v0.89.0 → v0.90.0、oekit/logx v0.5.0 → v0.5.1**(地板对齐,
  生产代码零改动)：
  - SDK v0.90.0 随 oekit 新地板（pkg v0.11.0 / concurrency v0.5.4 / logx v0.5.0）对齐,
    transport 在 Debug 被级别过滤时不再求值响应体拷贝等 kv 参数(`DebugEnabled` 守卫)。
  - logx v0.5.1 修复 `NewStdLogger` 无参默认级别 DEBUG 的 iota 陷阱(#11)——未设
    `LOG_LEVEL` 时 oekit 组件内部日志会全量打进生产；本仓 proclog 一直显式设级,
    实际未受影响,升级以对齐契约。logx 另新增 `NewAuditLogger`(审计留痕不被降级),暂无使用点。

## [v0.10.0] - 2026-10-17

### Added

- **业务数据入表**（承接 v0.9.0 的存储下沉，补完多实例正确性）：
  - `force_push_approvals` 表 + `dao.ForcePushApprovalDAO`；`ForcePushStore` 改为
    表存储（读-改-写有实例内互斥），旧 `<backup_dir>/force-push-approvals.json`
    在**表为空**时一次性导入（幂等）；JSON 字段与历史文件逐字兼容。
  - `templates` 表（`tpl.Template` 增加 gorm 标签，json 契约不变）+ `dao.TemplateDAO`；
    新增 `service.TemplateStore` 接口，生产为 DB 实现，测试/过渡可注入文件实现
    （`SetTemplates(TemplateStore)`）；旧 `data/templates.json` 空表时一次性导入。
  - `AutoMigrate` 注册上述两表（启动自动建表，无需手工迁移）。
- **`pkg/proclog`**：`Setup(level, format)` 与 `ExitOnFail(msg, err)`——
  公网壳与内网壳此前各复制一份逐字相同的实现，两者都依赖 core 故收敛于此
  （core 自身不调用：库不应决定宿主进程日志与退出行为）。
- **测试补账**（承接 v0.9.0）：`mirror_service`（通道 CRUD、凭据加密落库、入参校验）、
  `backup_service`（bundle 列举/过期清理/legal hold/元数据快照轮转）、
  `dr_service`（RPO 报表、演练历史哈希链篡改检出、冷备清单校验）、
  `lifecycle_service`（AutoDiscover 只读发现/导入后比对、DetectDrift 空路径，
  平台 API 用 httptest 伪造）、模板与审批的 DB 存储 + 旧文件迁移。

### Fixed

- **`UpdateMirrorTarget` 凭据空串语义**：文档写「空串=保持原凭据」，实现却在
  `validateTargetInput` 直接拒绝（前端改 URL 必须重传 token）。拆分
  `requireCredential` 参数，更新路径留空即保留原密文；新建路径仍强制必填。

- **装配期依赖注入**：`NewService(cfg, opts...)` + `Option`——`WithDB`（外部
  `*gorm.DB`，`Stop()` 不再关闭注入的连接池）、`WithProviderHooks`、
  `WithForcePushApprover`。provider 钩子由包级全局改为**随 Service 实例走**。
- **错误→HTTP 分类契约**：`ErrorClass` + `Classify(err)`，配套哨兵
  `ErrPlatformNotFound` / `ErrTargetPlatformNotFound` / `ErrStarredUnsupported` /
  `ErrTemplateNotFound` / `ErrTemplateCycle` / `ErrMetadataValidation`（壳层据此选状态码）。
- **org 映射收敛为唯一实现**：`OrgMapOptions{PreserveRedirect, MixedOrgToTarget,
  RequireTarget}` 表达三份历史语义差异 + `ParseStrategy`；修 `IsPersonalOwner`
  恒 false 的死分支。
- **metadata 备份/回灌引擎**（自壳层下沉）：`BackupMetadata` /
  `ListMetadataBackups` / `RestoreMetadata` / `SampleMetadataVerify` /
  `MetadataBackupDir` / `BackupGists` / `DownloadReleaseAssets`，含 manifest、
  kind 分发、截断与历史文件格式。
- **health 评分**（整包自壳层 `internal/health` 平移为 `health/`）+
  `Service.HealthSnapshot`（含 summary 聚合）。
- **运维聚合查询**：`OpsTrends`、`OpsTodo`、`TaskService.RecentRuns`。
- **组织导入/镜像编排**：`ImportPublicOrg` / `BulkMirrorOrg` / `ListStarredRepos` /
  `RewriteRepoURL`（列表、过滤、映射、批量建仓建任务与统计）。
- **同步策略模板**（自壳层平移为 `tpl/`）：`Service.Templates` /
  `SetTemplates` / `PreviewTemplate` / `ApplyTemplate` / `RepoInventory`，
  新增 `cfg.Templates.Path`（默认 `data/templates.json`）。
- **force-push 审批存储**：`ForcePushStore`（JSON 字段与历史文件逐字兼容），
  `Service.ForcePushApprovals()`，并**默认接线为执行器 Approver**（`WithForcePushApprover` 可覆盖）。
- **运行完成事件**：`SubscribeRuns(fn) (cancel)` + `RunEvent`，在
  `RunTaskAsync` / `RunTaskWithTrigger` 收尾广播（cron/webhook/手动全覆盖），
  每订阅者独立 goroutine + recover。
- **失败自动补偿**：`RetryTracker.ShouldRetry(run, AutoRetryPolicy)`（次数/冷却/淘汰）。
- **mirror 通道跨实例互斥**：配 redis 时 `mirror-channel-<id>` 抢锁（TTL 30min），
  被其它实例占用直接报忙碌；redis 抖动降级为进程内互斥；release 幂等。
- **`pkg/deploykey`**：`Generate(comment)`（Ed25519 部署密钥对）。
- **`pkg/strutil`**：`Truncate` 改 UTF-8 安全截断；新增 `TruncateRunes` /
  `SanitizePathToken` / `BoolFact`。
- 测试补账：`orgmap`（三份语义表驱动）、`Classify`、`events`/`retry`（-race）、
  `forcepush_store`（含旧文件兼容）、`mirror_lock`（跨实例/本地/降级）、
  `provider_helper`（RepoImportFilter）、`ops_query`、`template_service`、`strutil`。

### Changed

- **依赖升 go-git-platform v0.88.1 → v0.89.0 + oekit 新基线**:concurrency v0.4.0 → v0.5.2
  (retry 指数退避/Jitter、loop、GoSafeLabeled 等纯增量,GoSafe/retry.Do 签名未动)、
  logx v0.3.0 → v0.5.0(`Delegating` 改单参——SDK v0.89.0 已同步适配其零参调用;
  Sink 迁嵌套模块 `logx/sink`,本仓未使用)、间接 pkg v0.6.0 → v0.9.3。生产代码零改动,
  `go mod tidy` exit 0;`go test -race ./...` 10 包全绿。
- **依赖升 go-git-platform v0.76.0 → v0.88.1**(12 个 0.x minor,SDK 侧已接入 oekit
  pkg/errors·concurrency·logx,与本仓同一套版本线)。随之 **Go 版本线 1.26.3 → 1.27.2**
  (SDK go.mod 要求;CI 矩阵同步 `'1.27'`),go-git v5.19.3、gitlab client-go v3.18.0、
  x/crypto v0.58.0。接口适配仅一处:`ChangeRequestManager.ListCRs` 的 total 改为 `*int`
  (nil=平台未给总数),生产代码本就忽略该值,只改测试假对象。
  **随 SDK 带入的行为变更**(本仓代码未改,契约随 SDK):
  - webhook 验签**空密钥从"放行"改为拒绝**(SDK 0.77 安全加固:空 HMAC 密钥可伪造载荷)。
    经 git-ferry 注册的 webhook 都会写入密钥;手工在平台侧配置且未填密钥的回调将被拒
    (壳层返 401),需在平台与仓库两侧补齐同一密钥。
  - 分页触顶(50 页预算)从"静默截断"改为报 `provider.ErrPageBudgetExceeded`
    ——本仓 `CollectBounded`/`EachBounded` 调用点已按错误处理。
  - SDK 错误文本形状变化(动态值移到 kv 后缀);本仓 `executor.ClassifyError` 的关键字
    分类与哨兵判定均不受影响(测试全绿)。
- **接入 oekit 基础库**（替换自写并发/锁原语，依据 <https://oekit.github.io/llms.txt>）：
  - **跨实例互斥锁 → `github.com/oekit/redisx/distlock`**：删除 `lock.RedisLock`
    （自写 SetNX/Lua 解锁/CAS 续期/`lockValues` 映射共 ~180 行），`redisGuard` 的任务锁与
    cron 锁、`MirrorService` 的通道锁改走 `distlock.RedisLocker`；任务锁续期由库的
    `WithAutoRenew` 承担（`WithMaxAutoRenew(-1)` 取消 10×TTL 默认上限——同步任务可跑数小时），
    watchdog 只剩信号量槽续期。key 布局固定为 `git-sync:lock:<key>`（`lock.LockKeyPrefix`），
    滚动升级期间新老实例共用同一把锁；`lock` 包保留 ZSET `Semaphore`、`LocalLock`，
    新增 `NewRedisClient` / `NewLocker` 构造器。
  - **裸 `go func` → `github.com/oekit/concurrency/async.GoSafe`**：service 层 15 处后台
    goroutine（webhook 规则应用、异步任务、镜像执行、事件分发、清理、生命周期、健康评分
    fan-out、健康检查 ping）统一经 GoSafe 启动并 recover，删除 6 处手写 recover 样板；
    健康评分 fan-out 改为 defer 回传结果，子任务 panic 不再卡死聚合方。
  - **push 重试 → `github.com/oekit/concurrency/retry.Do`**：线性退避改为「第 i 次失败后等待
    i×RetryBackoffMs」（此前为 (i+1)×），ctx 取消统一映射为 `retry aborted`。
  - **`pkg/proclog.Setup`** 顺带接管进程内 oekit 组件：`async.SetPanicHandler` 走 slog；
    `logx.SetDefault` 以 `WithHandler` 注入同一个 slog.Handler（logx v0.3.0）——oekit
    组件内部日志（distlock 续期告警等）与业务日志同格式同级别落 stdout，service 字段取
    可执行文件名，text/json 配置对组件日志同样生效。
- **`ResolveOrgTarget` 签名变更**：改为 `(sourceOwner, sourceRepo, OrgMapOptions)`，
  原多参数版本只有测试引用（生产零调用）。
- **分支名校验放行 glob 字符 `*?[]`**：`executor` 明确以
  `strings.ContainsAny(spec, "*?[")` 识别多分支规格，而 `CreateTask` 的
  `validateBranchName` 此前拒绝 `*`——导致**组织导入/组织镜像建任务一直静默失败**。

### Removed

- **`lock.RedisLock` / `lock.DistLock`**：被 oekit `distlock` 取代（见 Changed）；
  对应的 `redis_lock_test.go`（依赖本机 6379 的集成测试）一并删除，锁的正确性由库自身
  测试 + 本仓 `TestNewLocker_KeyLayout_miniredis`（key 布局与 owner 校验）与
  `TestRedisGuard_*`/`TestMirrorLockChannel_*` 覆盖。
- **`SetProviderHooks`**（包级全局 setter）：无法转发到实例，改由
  `WithProviderHooks` 注入；全仓仅壳层 `main.go` 一处调用，已同步改造。

### Fixed

- **`OpsTrends` 恒返回空序列**：原实现 `ListHistory(ctx, "", 0, 2000)` 实际是
  `task_key = ''` 等值匹配，而 `CreateRun` 总写入真实 taskKey → 改用既有但未
  暴露的 `SyncRunDAO.FindRecent`（新增 `TaskService.RecentRuns` 门面）。

## [0.7.0] - 2026-10-01

### Added

- **分支过滤**：`SyncTask.include_branches`（glob 白名单）与
  `exclude_ref_patterns`（默认忽略 refs/pull/* 等）；执行前过滤 refs。
- **post-exec 钩子** `sync.post_exec_script`：注入 GITFERRY_TASK/RESULT/RUN_ID/TRIGGER。
- **冷备 zip** `sync.backup_format: bundle|zip`（keep 轮转）。
- **org 映射辅助** `service/orgmap.go`。

### Changed

- **内聚重构**（随 v0.7.0 首发，CHANGELOG 补记）:
  - `GetMirrorVersions` 拆为 `loadTagCommits` / `buildVersionCells` / `assembleVersionMatrix`(纯函数可单测)。
  - `SyncPlatformReposFiltered` 拆为 `planRepoUpsert` + `persistRepoPlan` + `indexExistingByKey`。
  - `NewService` 经 `initDB`/`initDAOs`/`appDAOs` 装配,压缩样板。
  - `Execute` 改为 Stage 流水线;`FanoutUpload` 为 Uploader 策略注册表。

## [0.7.1] - 2026-10-01

### Added

- **ForcePushApprover 注入** `Service.SetForcePushApprover`：壳层 force-push 审批流接入。
- **backup_remote** 相关 executor 扩展（详见 executor/backup_remote.go）。

## [0.7.2] - 2026-10-01

### Changed

- **认证路径重构**：`executor/auth.go` 集中构建 git 凭证；令牌经 go-git-platform
  的临时 credential helper / GIT_ASKPASS 注入（**不进 argv / environ 明文**），
  临时凭证目录 RAII 清理。SSH 密钥内容同样经 0600 临时文件 + `GIT_SSH_COMMAND`。
  安全约定见 `executor/auth.go` 注释。
- 依赖 go-git-platform v0.64.0 → **v0.68.2**（credential helper 落地）。
  不升此依赖则认证路径仍走旧的 argv 传参。

## [0.8.0] - 2026-10-02

### Added

- **`Service.PushTaskBackup`**：把任务 mirror 工作区推到任意备份远端（临时 remote
  `backup-manual` + `gitbackend.Push`，凭证经 `executor.BuildRepoAuth`，取不到源仓库退
  AuthNone）。壳层 `POST /ops/push-backup` 改走此 API，https 私有仓可带 token 推送
  （原裸 `exec git push` 无凭证必败），并接入平台 transport 的 429/5xx 重试。
- **provider 收口导出**：`Service.ProviderForPlatform(p, tokenOverride)`
  （Manager 缓存 + GitHub App token 解析 + repo token 覆盖，壳层不再手拼
  `Config+NewProvider`）；`service.SetProviderHooks` 供壳层装限流指标 hook。
- **`executor.BuildRepoAuth(repo, p)`**：repo/platform token → AuthConfig 的
  唯一实现（原 executor.authConfig 与 MirrorService.repoAuth 两份平行逻辑合一，
  mirror 路径自此获得 SSH 指纹钉扎/knownHosts 校验）。

### Changed

- **裸 git 收口到 go-git-platform**：分歧检测改 `GetBranchSyncInfo` /
  `GetCommitsBetween`（rev-list/log 方向与格式已核对等价）；分支列举改
  `ListLocalBranches`；rev-parse 改 `RevParse`；ls-remote / for-each-ref /
  bundle clone 等改 `RunRaw`（白名单外如 bundle/fsck/update-ref/lfs 经
  `runGitThroughBackend` 回落裸 exec）；`backup_remote` 整块改
  `AddRemote/RemoveRemote/Push` 并带凭证。
- **GitHub App 下沉**：`MintGitHubAppJWT` / `FetchGitHubInstallationToken` 变
  平台 `githubapp` 包薄封装（导出签名不变，缓存/ResolvePlatformToken 保留）。
- **mirror 的 go-git auth 转换下沉**：删本地 `goGitAuth`，改用平台
  `gitbackend.TransportAuth`（同构逻辑 + SSH hostkey 回调）；远端 tag 枚举
  仍走 go-git 直调（平台无对应能力）。
- `providerConfig` 默认开启 `RetryConfig=DefaultRetryConfig()`（429/5xx）；
  `fetchAllPlatformRepos` 改 `provider.ListAllPages`（保留 CloneURL/FullName 去重）。
- `MirrorService.targetAuth` 改用平台构造器 `NewHTTPBasicAuth` / `NewSSHKeyContentAuth`。
- 依赖 go-git-platform v0.68.2 → **v0.72.0**（githubapp/四能力/分页/403 重试，
  连带 v0.69 传递依赖保鲜：gitea.dev/sdk v1.3.0、gitlab client-go v3.15.0 等）。

## [0.8.1] - 2026-10-02

### Changed

- 依赖 go-git-platform v0.72.0 → **v0.75.0**；分页迁移到 v0.73 收敛后的唯一
  分页面：`fetchAllPlatformRepos` 改 `provider.CollectBounded`（`ListAllPages`
  已被平台删除——空页终止语义，短页≠末页，防服务端压缩页大小时提前停；
  撞页预算报 `ErrPageBudgetExceeded` 而非静默截断）。

## [0.6.1] - 2026-09-29

### Added

- **`ExportDrillHistory`**: 演练历史导出 JSON/CSV(含哈希链 hash)。
- **生命周期后台**: `sync.auto_discover_interval_minutes` 自动发现 + 冷备 retention 清理。
- **GitHub App 全链路联调测试**: JWT → installation token → 缓存 → provider。

## [0.6.0] - 2026-09-29

### Added

- **灾备闭环**: `executor.RunDRDrill` / `BatchDRDrill`(恢复+fsck+refs 比对+RTO),
  演练历史 JSONL 哈希链;`BuildManifest`/`VerifyManifest`(SHA256+Merkle Root);
  `Service.RPOReport` RPO/RTO 观测。
- **多目的地扇出** `executor.FanoutUpload`: s3/webdav/azure/local,`sync.backup_destinations`。
- **冷备加密** `executor.EncryptFile`/`DecryptFile`(AES-256-GCM),`.bundle.enc` 恢复自动解密。
- **生命周期**: `Service.AutoDiscover` / `DetectDrift`;任务 `force_push_policy`
  (`allow|block|backup_on_demand`,覆盖前可打回滚快照)。
- **治理**: 审计哈希链 `prev_hash/entry_hash` + `VerifyAuditChain`;
  `Service.CleanupExpiredBackups`(retention + legal_hold)。
- **GitHub App**: `MintGitHubAppJWT` / `FetchGitHubInstallationToken` /
  `ResolvePlatformToken`(installation token 缓存);平台字段
  `github_app_id/github_installation_id/github_private_key`(私钥加密入库)。

## [0.5.1] - 2026-09-29

### Added

- **冷备闭环 API**: `ListBundles` / `VerifyBundle` / `RestoreBundle`(`executor` + `Service`)。

## [0.5.0] - 2026-09-27

### Added

- **仓库导入过滤** `RepoImportFilter`: 排除 archived/fork、最低 star、
  语言、FullName glob;`SyncPlatformReposFiltered` 透传。
- **部分克隆** `sync.partial_clone` (`blob:none`/`tree:0`) 降冷备体积。
- **子模块递归** 任务字段 `submodules`。
- **S3 异地冷备** `sync.backup_s3`: bundle 上传 S3 兼容存储
  (SigV4,path-style,兼容 MinIO/OSS/AWS)。
- **git bundle 冷备** `git_bundle` + `sync.backup_dir` + `backup_keep` 轮转。
- **Wiki 同步** `sync_wiki`: `.wiki.git` 推导,未启用则跳过。
- **依赖迁移**: `git-platform-sdk` → `go-git-platform` v0.64.0。

### Changed

- `branchfilter.New` 适配双返回值;非法模式跳过不拖垮链路。

## [0.4.7] - 2026-09-27

### Added

- bundle 备份 keep-N 轮转 (`sync.backup_keep`)。

## [0.4.5] - 2026-09-27

### Added

- Wiki 仓库同步 (`SyncWiki`)。

## [0.4.4] - 2026-09-27

### Added

- Platform SSH 主机指纹钉扎 `ssh_host_key_fingerprint` / `ssh_known_hosts_path`。

## [0.4.3] - 2026-09-27

### Added

- **分歧保护** `KeepDivergent`: force 推送前检测目标独有提交,默认拒绝覆盖。
- **LFS 同步** `GitLFS`。
- **推送 prune** `GitPushPrune`。
- **多分支 glob** `SourceBranch` 支持 `release/*`。
- 错误分类 `divergent` / `conflict`。
