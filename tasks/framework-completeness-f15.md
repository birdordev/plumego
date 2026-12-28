# F15 生产可用性与长期维护验证

本轮沿用 [F14 的扩展审查](framework-completeness-f14.md)，集中处理数据、网关和消息投递的故障边界。稳定根和根门面 API 未变，主模块没有新增依赖。

## 数据与升级

- [KV 检查点](../docs/modules/x/data/kvengine/README.md#checkpoints-and-compatible-upgrades)保留 v1 二进制和 JSON 编码。新版快照用独立元数据记录发布阶段和文件摘要。只读打开不会修复文件。可写打开在接受新写入前完成恢复。
- [进程退出测试](../x/data/kvengine/checkpoint_test.go)覆盖仅写入日志、首次准备快照、已有快照时准备、快照发布、日志截断及提交完成六个位置。验证损坏拒绝、只读不改写、淘汰键不会因重复回放恢复，以及后续写入可重开。固定旧版样本来自 `9a087d80c`，本地另用该提交构建的读取程序核对升级后干净副本的两种编码。
- 这些测试验证进程异常退出和落盘顺序。物理掉电仍依赖文件系统和设备遵守同步语义。间隔刷盘允许丢失未同步的数据。旧目录没有校验边车，升级前应备份整个目录。旧版写入回退须恢复备份，不能让新旧写入进程共享目录。

## 取消、所有权和配置

| 边界 | 调用方需要遵守的约定 | 回归入口 |
|---|---|---|
| [分布式缓存和 Redis](../docs/modules/x/data/cache/README.md#cancellation-and-ownership) | 前台调用继承请求的截止时间和取消原因。异步复制归缓存实例。节点与客户端由调用方关闭，关闭缓存须在回调之外执行。配置错误可用 `cache.ErrInvalidConfig` 分类。 | [跨适配器验证](../x/data/cache/distributed/lifecycle_test.go) |
| [分片查询](../docs/modules/x/data/sharding/README.md#query-lifetime) | 成功构造后路由持有集群。调用方关闭获胜结果集，迭代完成后取消请求。限制并行查询时同时限制协程数。 | [分片测试](../x/data/sharding/router_test.go) |
| [网关](../docs/modules/x/gateway/README.md) | 静态与发现地址共享校验。错误地址、非法时长或溢出退避按 `gateway.ErrInvalidConfig` 处理。关闭取消转发，已提交的流不追加错误响应。应用负责排空 HTTP 服务。 | [真实 HTTP 与 SSE 测试](../x/gateway/proxy_lifetime_test.go) |
| [Webhook](../docs/modules/x/messaging/webhook/README.md#outbound-lifecycle-and-receipts) | 严格配置先调用 `Validate`，非法配置匹配 `os.ErrInvalid`。超时退出后等待旧工作协程结束才允许重启。投递回执落盘失败时计入失败，接收方仍需幂等处理。 | [队列与重启测试](../x/messaging/webhook/outbound_lifecycle_test.go) |

缓存测试使用可控客户端验证调用边界。阻塞驱动仍需要自行响应取消。Webhooks 的延时队列只保存在内存中，进程重启后的待处理投递需要业务存储核对。

## 门禁与回归

- 仅同一扩展家族的普通 Go 测试文件变更可缩小到所属包。独立 Git 目录实测两包变更执行了两个包的 race 和 vet，加入生产代码后预览恢复全家族检查。多模块变更仍使用完整门禁。
- `GATE_TIMING=1 make gates` 两次运行的参考应用测试均有 47/48 个成功包命中缓存，阶段用时分别为 9 秒和 19 秒。第二次最慢的参考应用用时 3.60 秒，首个输出等待 2.71 秒，进程 CPU 时间 0.83 秒。首个输出前包含编译、加载与调度，不能据此单独量化 I/O 等待。运行环境、修订和缓存状态会影响结果，两次运行不足以证明波动已收敛。
- 参考应用并行队列按最近五次成功运行的耗时中位数排序。历史数据只影响顺序。每次扩展证据检查在当前进程内复用相同 Git 引用的解析结果。
- `make gates`、`make lint`、`make quality-check`、`make doc-consumer` 和 `make website-check-generated` 均通过。稳定模块覆盖率 95.8%。外部归档验证使用 `9a087d80c`，工作区文档检查覆盖本轮未提交源码，两者各编译 24 个示例并校验 4 个声明输出。
- [小时级混合负载基线](../docs/baselines/benchmarks/mixed-soak.json)记录本轮开始时已提交的 SQL 参考应用。用 `GOMAXPROCS=4 make mixed-regression` 复测。每周工作流保留 90 天摘要。详见[执行协议和阈值](../docs/operations/codex-workflow.md#consumer-and-mixed-load-regression-checks)。

## 首次小时实测

在 macOS arm64、Go 1.26.0、`GOMAXPROCS=4` 环境中，四个客户端通过回环 HTTP 访问单连接磁盘 SQLite。采样覆盖 3,600.025 秒，共 118 次，最长间隔 31.111 秒。43,224 次请求对应 14,408 条业务记录。每次核对均满足业务记录、幂等回执和唯一投递数一致，待发数为零，数据库在用连接数为零。

预热后与最终的 GC 后堆分别为 2,049,104 和 2,202,256 字节。最大采样增量为 162,336 字节，协程采样始终为 10。该次运行用于建立基线并回放校验比较器，未进行独立的第二轮小时对照。它衡量限速负载的连续性，不用于推算峰值吞吐量或线上尾延迟。
