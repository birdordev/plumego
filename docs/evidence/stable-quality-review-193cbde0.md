# 产品收敛架构审查

基线 `193cbde08` 加本地工作树。按[质量清单](../operations/agent-code-quality-rules.md#9-stable-module-quality-checklist)审查根门面、九个稳定根和扩展依赖方向。对照上一轮修复提交 `ef0debdd4` 后的变化，抽查实现与公开入口测试。覆盖全部检查编号，未逐行审计所有业务分支。下列路径从仓库根解析。

## 发现与处置

| 等级 | 复现或源码证据 | 影响、修复和回归 |
|---|---|---|
| P1，6、14、45 | 在仓库的 dist 下构建 CLI，再从临时目录生成项目，rc.2 的应用验收因发现本机 replace 失败 | 去除按可执行路径猜测源码目录的逻辑。保留工作目录与显式路径两种开发方式。用 `TestCLI_NewOutsideCheckoutUsesReleasePin` 和仓库内二进制的跨目录验收验证 |
| P1，6、46、52 | 根标签 v1.1.0 与日志标题 [1.1.0] 无法按旧流程精确对应 | 使用独立的版本校验和章节提取，缺失、重复、空章节均拒绝。见 `internal/tools/release-plan.test.mjs` |
| P2，5、12、45 | 生产和测试各自注册命令，dev 构造路径不同。子命令帮助会进入参数错误分支 | 单一构造入口和有序注册，统一处理帮助与机器格式。见 `TestHelpUsesRegisteredCommandsWithoutExecuting` |
| P3，1、4、12 | 内部 HTML 函数仅被自身测试引用，部分是标准库转发，另有独立过滤实现 | 移除这组内部函数及专用测试。保留安全输入测试和两种响应记录器，见[决策](../concepts/internal-httputil-scope.md) |

## 逐项证据

| 编号 | 范围与结论 |
|---|---|
| 1 | 核对九份 module.yaml 的职责和稳定层声明。此次代码变更由内部 HTTP 包、应用示例、独立 CLI 与发布工具分别负责 |
| 2 | 核对直接导入与 specs/dependency-rules.yaml。core 依赖 contract、log、middleware、router，router 依赖 contract，middleware 依赖 contract、internal、log、metrics、security。其余六根无跨稳定根导入。未发现稳定根反向依赖扩展、CLI 或示例 |
| 3 | plumego.go 只引用 core 和 router，保留两个类型别名、三个构造或配置函数及 Param |
| 4 | 根 go.mod 无 require，CLI 的 YAML 依赖在独立模块。httputil 调用方按目录白名单核对 |
| 5 | 核对 reference/standard-service 装配与 core.New。非测试稳定代码未发现 init 注册，contract/errors.go 的状态映射和 log/glog.go 的级别表为查表用途 |
| 6 | 九根和门面本轮无 API 差异。CLI 新项目依赖选择有修正，保留显式版本及路径覆盖 |
| 7 | specs/deprecation-inventory.yaml 与严格检查负责兼容项。删除的内部转义函数无外部调用，无新别名 |
| 8 | 内部包删除、CLI 帮助、发布工具可分别回退。应用脚手架回退需同时还原依赖选择测试 |
| 9 | 核对 newRoot、agentCommands、releaseNotes 与模块职责。观察、缓冲、透传在构造入口区分 |
| 10 | RootCmd.Run 先解析全局选项，再分派帮助或命令。帮助不会启动服务或读取目标模块 |
| 11 | 拆分版本和说明校验与交叉构建，保留独立应用脚本承担运行验证 |
| 12 | 移除重复注册表、全局参数帮助副本、无调用的 HTML 封装和可执行目录推断 |
| 13 | 未引入新公开接口。CLI Command 的 Name、Short、Run 与可选帮助提供者仍由命令分派消费 |
| 14 | 核对 CLI 默认 text、全局格式覆盖、项目固定版本和显式路径。contract/json_request.go 区分负值和默认上限 |
| 15 | 脚手架对非法路径和版本返回错误。未引入 panic 构造器，既有兼容构造器未逐一故障注入 |
| 16 | core/lifecycle.go 写明 Shutdown 后的已准备状态。内部包说明指出记录器区别和边界决策 |
| 17 | 根门面与路由仍使用 net/http，参考服务显式注册，未引入自定义请求签名 |
| 18 | contract/json_request.go 使用 MaxBytesReader。订单示例从路由取组织和编号，从认证器取主体 |
| 19 | reference/standard-service/internal/app/routes.go 和 with-ai/internal/app/routes.go 可直接检索方法、路径与处理器 |
| 20 | middleware/stack_integration_test.go 验证恢复层内外、超时取消和请求标识传播 |
| 21 | contract/response.go 与 internal/httputil/errors.go 负责 JSON 成功和错误。流式正文独立写出，不再追加 JSON |
| 22 | core/lifecycle.go 对关闭错误归类，store/kv/persistence.go 保留持久化错误。未穷举外部驱动错误 |
| 23 | contract/response_test.go 验证编码失败不提交响应头。缓冲器测试区分写透与延迟发布 |
| 24 | internal/httputil/http_response_test.go 覆盖 Flush、Hijack 委托，gzip_test.go 覆盖继承响应头。未实测外部代理升级 |
| 25 | security/authn/token.go 失败仅返回认证错误，诊断测试检查替换目标不会进入报告。未核验外部日志采集系统 |
| 26 | core/composition_regression_test.go 覆盖取消和排空期限，store/db/transaction_regression_test.go 覆盖提交边界取消 |
| 27 | security/authn/authn_test.go 验证主体可变字段副本。所查入口未见上下文服务定位 |
| 28 | core/http_handler.go 先构建再发布。store/kv/mutations.go 区分排队、暂存、提交和取消 |
| 29 | core/lifecycle.go 在释放应用锁后关闭服务，调用方自管外部监听器。示例 Worker 在数据库关闭前退出 |
| 30 | store/kv/state_regression_test.go 的 SnapshotWritePreservesCleanupErrors 和 DirectorySyncRetainsCloseErrors 验证复合失败 |
| 31 | KV 以文件替换区分提交前失败和提交后同步错误。订单以组织与订单编号去重，按尝试代次限制回执 |
| 32 | metrics/collector.go 在同一锁下更新、清空和复制统计。安全性范围为单收集器 |
| 33 | core/http_handler.go 释放锁后执行构建器再回锁发布。未穷举第三方回调重入 |
| 34 | metrics/multi.go 分离标签，security/authn 主体和 health 报告测试检查副本语义 |
| 35 | KV 快照读取限额、JSON 请求体限制、HTTP 缓冲溢出和 CLI 单输入 8 MiB 限制。未进行长期内存压力验证 |
| 36 | core/core_public_test.go 覆盖 TLS 失败重试、构建器异常退出和准备后关闭。外部依赖的反向回滚由应用装配负责，未模拟所有启动故障 |
| 37 | router/comprehensive_test.go、freeze_test.go、head_regression_test.go、reverse_routing_group_test.go 覆盖优先级、405、HEAD、嵌套组与通配回填。未穷举缓存与路由组合 |
| 38 | contract/freeze_test.go、response_test.go 核对无效状态、空写入器、错误修复和编码失败 |
| 39 | middleware/stack_integration_test.go 与 compression/gzip_test.go 覆盖组合次序、超时、恢复和已编码表示 |
| 40 | security/authn/token_test.go 的 AmbiguousCredentials 和 JWT 验证测试覆盖重复、混合、无效签发者和受众。静态凭据走定时安全比较 |
| 41 | store/kv/kv_test.go 覆盖旧快照、损坏输入和重开。state_regression_test.go 覆盖失败恢复、重试、并发重开和提交后取消 |
| 42 | health/json_contract_test.go 验证未知状态不能就绪。x/observability/ops/healthhttp/state_regression_test.go 验证旧结果、关闭与在途检查 |
| 43 | log/safety_regression_test.go、json_test.go、glog_test.go 核对整数精度、控制字符、转换预算、轮转失败及并发关闭 |
| 44 | metrics/concurrency_regression_test.go 与 multi_test.go 覆盖并发统计、清空和标签隔离。多个收集器不承诺跨实例原子快照 |
| 45 | CLI 对全部模板、命令和 Agent 帮助入口测试。实际候选文件验证独立生成项目 |
| 46 | 重复章节、非法版本、错误标记、跳出模块的链接、认证拒绝与过期租约覆盖负向路径 |
| 47 | 调度恢复按新成员心跳判断就绪，订单测试直接控制租约时间。进程与 HTTP 验收仍依赖有界轮询 |
| 48 | 本轮不主张性能改善。未改变缓存或池策略，单机首次就绪耗时不外推 |
| 49 | make fmt 与固定版本 golangci-lint v2.14.0 分别执行，无新增排除 |
| 50 | make validate-diff-dry 选择 cross_module_public_api_release，覆盖 make gates 和 make website-gates |
| 51 | 稳定覆盖率由 make stable-coverage 把关；认证、存储、响应和生命周期另有上列行为回归 |
| 52 | CLI 使用说明、CHANGELOG、发布检查和内部决策同步。正式签发条件见[发布评估](../release/READINESS.md) |

## 扩展和应用边界

七个 beta 族为 frontend、gateway、messaging、observability、rest、tenant、websocket。七个实验族为 ai、data、fileapi、openapi、resilience、rpc、validate。按 [成熟度表](../concepts/extension-maturity.md) 区分子包。未将局部稳定性外推至父族。

重点检查跨族依赖。AI 与网关消费 resilience，文件传输依赖 data 与 tenant，消息扩展使用 data、resilience 和 tenant，运维观测使用 messaging，RPC 使用 observability。其余族按根模块边界检查。网关发现的静态子面仍缺 API 快照与负责人签字，保留现状。未对每个扩展作独立生产认证。产品专用数据库和控制台留在外部应用。
