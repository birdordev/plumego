# 本地恢复、高可用与回退演练

[返回验收目录](../../acceptance.md)

## Compose 站点联合恢复与中断对账

在云管模块目录运行。使用独立可迁移的 PostgreSQL 测试库作为控制面。Linux 或 macOS 主机需要 `docker`、`docker-compose` 和本地 Docker Unix 套接字。引擎须支持本地 tmpfs 卷，并已缓存带仓库摘要的 `postgres:17-alpine` 和 `mysql:8.4`。MySQL 用例要求 Compose 支持 `!reset`，用于移除 LNMP 模板的默认网络。每个场景建两个随机名称的 Compose 项目，只启动无网络的数据库服务和隔离凭据辅助容器。PostgreSQL 数据卷限制 256 MiB，MySQL 数据卷限制 512 MiB，MySQL 的临时目录限制 64 MiB。每个凭据卷限制 1 MiB，MySQL 的应用账号和管理员分别使用独立卷。测试会固定本地解析得到的数据库镜像摘要，不拉取镜像。

```sh
set -eu
: "${CLOUD_MANAGER_TEST_DATABASE_URL:?}"
export CLOUD_MANAGER_TEST_DATABASE_URL
unset CMP_TEST_SITE_RECOVERY_CONSOLE_FIXTURE
export CMP_TEST_SITE_RECOVERY_COMPOSE_SOCKET="$HOME/.colima/default/docker.sock"
export CMP_TEST_MYSQL_RECOVERY_COMPOSE_SOCKET="$CMP_TEST_SITE_RECOVERY_COMPOSE_SOCKET"
go test ./app/integration/api -run '^TestAcceptance(Site|MySQL)RecoveryConsole$' -count=1 -v -timeout=12m
```

套接字示例适用于默认 Colima 实例。`TestAcceptanceSiteRecoveryConsole` 默认演练 PostgreSQL 流式恢复，指定已有的 `CMP_TEST_SITE_RECOVERY_CONSOLE_FIXTURE` 时优先使用外部配置。`TestAcceptanceMySQLRecoveryConsole` 通过 LNMP 模板、InnoDB 业务表和真实 mysqldump 演练逻辑恢复。检查每个引擎的两个子场景都通过，跳过测试不能作为验收证据。

- `publish-after-approval` 在数据库已提交时拒绝首次文件发布授权。连接器重启只读确认数据库状态，待对账列表移除该单。申请人和只读成员都无法继续发布。独立审批后再发布文件，核对数据库写授权只有一次，复验完整文件目录和业务样本。
- `lost-receipt` 设定零 RPO 预算，丢弃首份回执并撤销登记。确认有效租约期间不显示待对账，模拟租约过期后列入，连接器重启后只读核对原结果。核对超限台账、项目告警和最终退出待对账列表。

测试使用临时控制台 API 和真实连接器执行循环。收尾自动删除本次 Compose 项目和临时卷。演练的 RTO 截止于隔离目标读回，未包含 Web 服务启动与生产流量切换。参阅[联合恢复审批](../operations/application-delivery.md)和[恢复台账](../operations/recovery-ledger.md)。

### 快照读取与关闭失败

在云管模块目录运行 `go test ./app/delivery -run '^Test(RestoreSnapshotVerificationPreservesCancellation|PostgresDumpReader)$' -count=1`。校验中断时，两个引擎均保留取消原因，且不返回可审批计划。PostgreSQL 限长备份在超限后等待子进程退出，不发布截断内容。快照仓库或文件关闭失败会随调用错误返回。若提交后报告收尾失败，先核对已发布的快照或恢复点，再决定是否重试。

## 外部工单派发本地验收

PostgreSQL 17 验证从旧版迁移后，新派发固定外部回执版本，历史记录只保留迁移前实际存在的证据。Worker 用例验证回执撤回会阻止 AWS 创建重放，取得更高版本的新批准后只允许一次重放，并保留首次派发时采用的旧版批准。API 集成测试同时验证 Webhook 重试和 CLI 读取。用生产构建在浏览器核对简体中文、繁体中文和英文的派发记录及历史响应兼容性。

运行 `go test ./app/integration/api -run '^TestAcceptanceChangeTicketBackfill$' -count=1 -v`，配合 `CLOUD_MANAGER_TEST_DATABASE_URL` 验证补发。PostgreSQL 17 独立 CLI 演练从旧版数据库升级，补发订阅前缺失的申请与由旧版生成的事件，核对原事件 ID 和正文。集成用例验证并发补发、并发绑定、跨项目和跨租户隔离，以及通过 HTTPS 投递并验签。

使用同一数据库配置运行 `go test ./app/integration/api -run '^TestAcceptanceChangeTicketBridge$' -count=1 -v`。测试使用实际发件箱和签名投递器，经 HTTPS 桥接器向工单适配器夹具建单，验证建单后响应丢失时发件箱重投一次并成功结算。另核对跨投递标识去重、未决定工单、新批准、撤回和过时状态回读。实际命令验证无数据库连接时可独立启动，并在 SIGTERM 后关闭监听。目标 ITSM 仍需用实际持久化建单键及决策版本验收。

## 事件领取积压验收

PostgreSQL 的通用预编译计划按接收端和投递类别查找第一条符合条件的事件。就绪探测和锁定领取使用相同的索引顺序。将 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向可创建临时 schema 的测试库，即可运行下列回归命令。

```sh
go -C reference/with-cloud-manager test -race ./internal/delivery \
  -run '^TestAcceptancePublisher(ClaimPlanWithHotBacklog|RotatesReadyReceivers|IsolatesLiveReceiver)$' -count=1
```

回归用例填充 2 万条热接收端记录，核对冷接收端、单一热接收端及空回补类别的实际领取结果和发件箱扫描行数。另在本地 PostgreSQL 18 的 50 个接收端夹具中填充 20 万条热积压和 1 条冷事件。通用执行计划下，冷接收端领取从扫描 200,001 行变为先按索引探测可用记录，再按索引定向领取并通过主键更新。共享缓冲页访问从 2,898 降至 30。单次执行观测从 30.9 毫秒降至 0.17 毫秒。该样本仅测数据库领取语句，线上吞吐和延迟仍须按实际积压、并发发布器和接收端响应验证。

## Kubernetes 工作负载派发和停机验收

将 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向允许创建临时 schema 的 PostgreSQL 测试库。

```sh
go -C reference/with-cloud-manager test -race ./app/integration/cloud \
  -run '^TestAcceptanceKubernetesSiteWorkloadWrite(Guard|s)$' -count=1
go -C reference/with-cloud-manager test -race ./internal/pgretry \
  -run '^TestRunPreservesPermanentErrorsDuringShutdown$' -count=1
```

测试在持久化派发登记后拦住 `/version` 响应，分别模拟 K3s 后缀变化、无效版本和放量规则撤销。核对扩缩容与重启的终态都能区分未写入拒绝，目标 API 收到的写请求数为零。正常派发在丢失回执后仍能从只读身份收敛。停机时，已取消的后台循环正常处理数据库查询取消或连接中断，永久的权限和结构错误仍向上返回。

## 事件发布器数据库恢复验收

将 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向允许当前角色创建临时 schema 和终止自身会话的测试库。

```sh
go -C reference/with-cloud-manager test -race ./internal/delivery \
  -run '^TestAcceptancePublisher(RecoversDatabaseWithoutResending|ResumesCommittedClaim)$' -count=1
```

领取事务更新时终止其 PostgreSQL 连接，确认发布器保持运行且接收端尚未收到请求。解除领取故障后，HTTPS 接收端返回 204，结算事务暂时返回只读错误。故障解除后核对原投递结算成功、投递租约释放、事件尝试次数和接收端请求次数均为 1。目标环境的主备切换及超出结算窗口后的回执对账仍须在部署环境验收。

在实时和历史回补投递中分别丢弃已提交领取的响应。发布器在主库核对原事件及同类别接收端的活动租约和绑定后，以原投递 ID、正文和尝试次数发送。HTTPS 夹具核对只收到一次请求，且结算释放两个租约。提交后停用接收端或替换接收端租约时，发布器拒绝发送该次投递。

## 盘点调度器数据库恢复验收

将 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向允许创建临时 schema 的 PostgreSQL 测试库。

```sh
go -C reference/with-cloud-manager test -race ./internal/controller \
  -run '^TestAcceptanceInventoryControllerRetriesDatabaseWithoutRepeatingCollection$' -count=1
```

领取阶段注入主库切换时的只读错误，提交观测结果时注入序列化冲突。解除故障后核对原代次的结果只提交一次，计划与账号租约均释放，采集只执行一次。

`cloud-manager migrate` 应用 `0238_inventory_page_write_id` 后，普通盘点控制器可启动新版分页写入。每页数据和提交标识在同一事务落库。数据库短暂失败时复用已读取的厂商响应。提交响应丢失时，重试按原盘点代次、租约、凭据和提交标识核对结果，已完成的末页保持完成状态。

运行 `go -C reference/with-cloud-manager test -race ./app/integration/cloud -run '^TestAcceptancePublicCloudInventory$' -count=1`。三云协议夹具在首页提交时注入序列化冲突，再丢弃首页和末页各自的成功提交响应。验收要求两页各读取一次，扫描以当前凭据代次完成。

应用 `0239_inventory_missing_confirmation` 后，缺失候选点查要求当前凭据已完成全量盘点。命令复用已取得的点查结果重试数据库事务，并在作用域代次、隔离代次和凭据全部匹配时核对提交标识。运行 `go -C reference/with-cloud-manager test -race ./app/integration/cloud -run '^TestAcceptancePublicCloudDatabaseInventory$' -count=1`，验证三云数据库资产的缺失确认和存在恢复各只点查一次。提交响应丢失后只保留一条对应的状态变更历史，旧作用域的点查结果被拒绝。

## 操作 Worker 数据库恢复验收

将 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向允许创建临时 schema 的 PostgreSQL 测试库。

```sh
go -C reference/with-cloud-manager test -race ./app/integration/cloud \
  -run '^TestAcceptance(PriorityCloudWorkerDatabaseRecovery|WorkerDoesNotSendAfterDispatchCommitReplyLoss)$' -count=1
```

分别用腾讯云、阿里云和华为云的实例启动协议夹具验证领取只读错误、派发和回执事务序列化冲突、已提交回执的响应丢失和队列确认冲突。核对派发登记在原租约内重试，尝试次数仍为两次，每个厂商只接收一次启动请求，账本保留原回执，派发、观测和成功事件各一条。

腾讯云协议夹具还会丢弃派发登记的成功提交响应。原 Worker 退出派发步骤时，账本保留 `applying`，厂商收到零次写请求。租约接管后，只读 Worker 根据厂商观测结案，写请求仍为零次。

用同一数据库配置运行 `go -C reference/with-cloud-manager test -race ./app/integration/cloud -run '^TestAcceptancePublicCloud(Instance|Volume)Creation$' -count=1`。三云实例和云盘创建夹具在资产登记事务中先注入序列化冲突，再丢弃成功提交的响应。验收核对队列结算、原云端写入次数、资产归属、迟到盘点拒绝和成功事件唯一性。

三云实例创建夹具还会返回与已绑定资源 ID 冲突的回执，并丢弃待复核事务的提交响应。Worker 核对已提交的待复核状态后，用原租约确认队列。验收要求保留原资源 ID 和原请求 ID，待复核事件和该操作的厂商写请求均只有一次。

用同一数据库配置运行 `go -C reference/with-cloud-manager test -race ./app/integration/cloud -run '^TestAcceptancePublicCloudLoadBalancerBackend(Attach|Detach)$' -count=1`。腾讯云 CLB、阿里云 ALB/NLB 和华为云 ELB 夹具在派发前的绑定登记中先注入序列化冲突，再丢弃成功提交的响应。Worker 持原租约重试同一绑定，走完派发复核后各发送一次。预先登记不同绑定时拒绝派发。继续检查终态事件和迟到盘点隔离。

用同一数据库配置运行 `go -C reference/with-cloud-manager test -race ./app/integration/cloud -run '^TestAcceptancePublicCloudElasticIPCreation$' -count=1`。三云弹性公网 IP 释放夹具丢弃一次已提交观测的响应，并模拟一次消耗队列尝试号但未提交观测的接管。核对同一观测只计一次，缺口两侧的证据无法触发结案，后续独立复核及连续有效证据可完成释放。

阿里云和华为云退役夹具在提交待复核和成功后丢弃数据库响应。阿里云保盘删除夹具在第二轮完整观测落库时注入序列化冲突。验收要求 Worker 在原租约内确认队列，核对厂商派发次数、库存和预留结算，并检查成功通知只有一条。

## 托管数据库恢复验收

使用同一 PostgreSQL 测试库运行：

```sh
go -C reference/with-cloud-manager test -race ./app/integration/cloud \
  -run '^TestAcceptance((Huawei|Alibaba|Tencent)Database|Tencent(Postgres|SQLServer(Point)?))Recovery$' -count=1
```

三云夹具覆盖 MySQL 时间点及全量备份恢复。华为云同时覆盖 PostgreSQL 和 SQL Server，核对 PostgreSQL 最小恢复容量、SQL Server 部分备份拦截，以及已受理的任务因目标版本或时区不一致进入待复核。完整回执续查不重复派发，目标归属和成功事件只有一份。腾讯云 PostgreSQL 的夹具覆盖备份过期、最低容量不足、订单账号不符、目标公网正在开通及回执丢失。阿里云 PostgreSQL 的夹具覆盖基础版全量快照、高可用版快照和时间点、备份失效、实时交换机漂移，以及目标备节点可用区不符。阿里云 SQL Server 的夹具覆盖基础版整实例快照、高可用版全量物理备份、部分物理备份拦截、第二页冷归档库，以及目标时区或排序规则不符。真实账号的验收需要从目标隔离网络读取恢复后的数据。

腾讯云 SQL Server 夹具覆盖跨项目目标、过期归属版本、源和目标的写入互斥、取消后释放保留、已占用目标、开放入站和不合格备份的拦截。时间点用例核对快照版本、秒级精度、源端实时窗口漂移、可恢复清单缺库和厂商记录的时间不一致，两种方式都覆盖派发和结算回执丢失、只读续查及单次终态投递。

按库恢复对打包备份和时间点分别验收。签名协议夹具核对厂商收到的名单和重命名映射，PostgreSQL 覆盖无效名单、幂等重放、批准后不可改写、旧队列主题拒绝、缺少所选库时拦截，以及源清单变化后的只读对账。项目操作详情只披露申请人填写的名单。

单库文件恢复验收从盘点的备份组发起。测试使用大于 JavaScript 安全整数上限的文件 ID，核对查证与派发时的完整精度，覆盖未盘点备份组、跨地域文件、库名不匹配、重复文件、审批后改写、旧主题拒绝及回执丢失。操作详情不包含文件名和下载地址。

备份盘点夹具覆盖跨地域副本的复制完成、同步中、失败、地域去重和下载地址脱敏。时间点夹具分别核对盘点的源窗口和派发前的目标窗口，在源窗口仍包含恢复点但目标窗口已经变化时确认停止派发。

跨地域打包备份夹具分别验收整库和指定库。测试为两地域分别建立资产快照和操作保留，检查未复制完成、目标凭据版本过期、跨项目目标、未允许源地域、实时复制状态变化和回执地域冲突。回执丢失时保留两地域的资源，完整回执可只读续查。签名夹具核对来源地域上的提交及回执查询、目标地域上的隔离检查和库清单。

跨地域时间点夹具分别验收整库和指定库，覆盖源端关闭复制、策略遗漏目标地域、目标窗口收窄、可恢复库缺失、目标回执地域或秒数不符，以及派发后源端策略变化。旧的打包备份主题无法领取跨地域时间点任务。

跨地域单库文件夹具核对备份组状态和精确文件的目标地域副本。用例覆盖已复制的备份组中缺少单文件副本、位置无效和重复副本，并验证源地域查询与签名派发、目标地域隔离和回执对账。跨地域打包备份及同地域单库文件的旧 Worker 无法领取新任务。

## CMDB 消费端本地验收

在云管模块运行 `go test ./app/integration/api -run '^TestAcceptanceCMDBConsumer$' -count=1 -v`，将 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向允许创建临时 schema 的 PostgreSQL 测试库。测试通过 HTTPS 来源、镜像库和消费库核对多页变更、后续页内容被改写但条数相同时拒绝应用、检查点事务失败、双副本竞争及断档恢复。

使用同一数据库测试配置运行 `go test ./app/integration/api -run '^TestAcceptanceCMDBConsumerRebase$' -count=1 -v` 验证镜像恢复后重新建立基线。夹具从共同快照创建原镜像与恢复镜像两条发布历史。切换后让原镜像继续发布，核对更高代次和更新捕获时间的旧分支文件仍被拒绝，普通恢复缺少在线镜像时停止，重新计算文件摘要但改写资产内容的同代次文件被拒绝，现有检查点及资产均保持原值。

在本地 PostgreSQL 17 使用 `pg_dump` 备份镜像代次 2，用 `pg_restore` 恢复到独立数据库并发布夹具代次 3，捕获时间晚于原镜像的代次 4。独立 CLI 进程从旧版消费库升级后，以只读镜像角色和独立消费库角色执行预览与批准。核对消费检查点从 4 切换到 3，正确移除一项资产并写入一份恢复凭据。目标环境仍需验收备份恢复、旧镜像隔离和切换时延。

在限额 4 CPU 的 Linux arm64 容器中，使用同一 PostgreSQL 17 实例的独立镜像库和消费库运行真实 CLI。从旧镜像结构升级并重复执行迁移，迁移账本只记录一次。合成三家优先云的 50 个账号、每账号 4 个地域、共 10 万条实例。约 25.5 MB 基线导出耗时 0.42 秒，恢复耗时 2.90 秒。镜像读取角色仅授予回执和变更表的 `SELECT` 权限。消费一批含 8 万条更新、1 万条新增和 1 万条移除的带摘要发布耗时 5.16 秒，最终资产数仍为 10 万。目标数据库连接延迟、资产拓扑密度及企业 CMDB 字段映射需现场核对。

## PostgreSQL 同步备库提升演练

在仓库根目录运行 `make cloud-manager-console`。使用支持 Unix 套接字的非 root 环境，将同一 PostgreSQL 主版本的 `initdb`、`pg_ctl` 和 `pg_basebackup` 加入 PATH。在云管模块运行以下命令。

```sh
CLOUD_MANAGER_TEST_FAILOVER=1 go test -race -count=1 -timeout=120s \
  ./app/integration/cloud -run '^TestAcceptanceCloudManagerDatabaseFailover$' -v
```

演练启用同步流复制和 `remote_apply`。用腾讯云签名 TLS 夹具制造已确认开机和已在远端生效、仍等回执的关机。旧主停止且原连接失效后才提升备库。使用同一 API 服务与包含两个节点的读写连接池，记录就绪恢复时间，并核对已确认操作 ID、事件投递 ID 和在途租约。演练加速租约过期，验证新的只读 Worker 领取后旧持有者无法确认，迟到的旧执行者也无法覆盖结果，并单独记录只读结算耗时。[PostgreSQL 同步复制](https://www.postgresql.org/docs/current/warm-standby.html)

切换前保存已确认操作的终态事件序号和指纹。提升同步备库后，同一 API 用原指纹续读，仍须返回 204 和验证确认。`TestAcceptanceProjectOperationEventStream` 在独立 PostgreSQL 夹具中移除原事件并发布更高序号，再模拟序号被不同事件重复使用。两种分叉均须返回 409。缺少项目授权时不得返回历史序号或冲突细节。

现场验收须验证实际仲裁、带外隔离、连接端点或服务发现、复制延迟、旧主重新加入、厂商写入边界，以及部署的恢复时间和数据丢失指标。

### 操作受理备库核验

沿用上述 PostgreSQL 工具，在云管模块运行以下命令。

```sh
CLOUD_MANAGER_TEST_FAILOVER=1 go test -race -count=1 -timeout=120s \
  ./app/integration/cloud -run '^TestAcceptanceOperationStandbyAdmission$' -v
```

API 使用独立的只读角色读取物理备库。暂停备库 WAL 重放，并让写连接保持本地提交。暂停期间，主库受理单笔与两项批次，API 的两次响应均为 503，并省略证明标记。备库追平后沿用原幂等键取得 202，核对操作 ID、原受理时间、批次 ID、成员顺序和唯一的 `X-Cloud-Manager-Operation-Receipt-Assurance` 标记。错误项目和顺序不同的批次均无法通过核验。

再次暂停重放，仅在主库替换单笔操作的目标实例及批次成员的目标云盘。沿用原幂等键的请求均返回 `503`，并省略 `Location` 与受理证明。恢复正确的目标并等待备库追平后，原幂等键重新取得原回执。

故障前保持发件箱未投递。停止并隔离旧主，提升备库，核对三笔操作、三项队列任务、一份完整批次及三条待投递归档记录。未重建备库时就绪探针返回 503。旧主端点以新数据目录重新加入为只读备库后，同一 API 恢复就绪并返回原回执。另用真实 TLS 客户端发起新单笔及两项批次，以 `remote_apply` 提交并确认两个样本含 `api_standby_receipt`，三个操作 ID 均能从替代备库读回。

在同一环境中可使用待验收的云管二进制执行进程及入口演练。测试从环境变量装配备库连接，以本地 `x/gateway` HTTPS 入口访问真实 API 进程。

```sh
go build -o /tmp/cloud-manager-standby ./cmd/cloud-manager
CLOUD_MANAGER_TEST_STANDBY_BINARY=/tmp/cloud-manager-standby go test -race -count=1 -timeout=120s \
  ./app/integration/cloud -run '^TestAcceptanceOperationStandbyIngress$' -v
```

暂停重放期间网关返回 503，客户端即使带同名请求头也无法取得备库核验标记。追平后沿用原幂等键，网关返回原操作、`Location` 和唯一的核验标记，并保留候选二进制提供的干净 Git 构建版本。仅把主库配为备库时，存活检查成功，就绪和操作受理均返回 503。目标部署使用实际入口复验响应头和连接路由。

### 批量审批备库核验

在云管模块使用同一套 PostgreSQL 工具运行以下演练。

```sh
CLOUD_MANAGER_TEST_FAILOVER=1 go test -race -count=1 -timeout=120s \
  ./app/integration/cloud -run '^TestAcceptanceOperationStandbyApprovalBatch$' -v
```

演练先确认缺少审批回执表读取权限时 API 的就绪探针返回 503。授权重放后暂停备库，使用主库本地提交两项审批。此时主库已存在两项审批、两个队列任务和一份回执，提交和查询都返回 503。备库追平后，两条接口返回同一回执。只改主库回执的批内操作顺序或请求指纹，核验返回 503。恢复一致后停止旧主并提升备库，检查两项审批、队列任务及回执仍在。补齐新备库后用原幂等键从同一个 API 取得原回执。

### 受理归档库切换与重投

沿用上述 PostgreSQL 工具，在云管模块运行以下命令。

```sh
CLOUD_MANAGER_TEST_FAILOVER=1 go test -race -count=1 -timeout=120s -parallel=2 \
  ./app/integration/cloud -run '^TestAcceptanceAdmissionArchiveDatabaseFailover$' -v
```

独立归档主备接收 TLS 签名回执，启用 `require_synchronous_standby`。接收角色使用写连接串，备库核对使用另一角色及独立只读连接串。写连接分别继承 `local` 和 `remote_write`，并预设 `client_min_messages=error`。确认首笔 204 对应的正文与确认均已出现在备库，并让另一笔的正文先同步。停止备库后在旧主制造仅本地可见的确认。首次投递和原样重投均须进入 `SyncRep` 等待。用 `pg_cancel_backend` 中断等待、清空同步组放行等候的提交、以及停止并隔离旧主时，两个请求均须收到 503，隔离后旧连接须拒绝写入。

提升备库后，同一接收进程通过多节点写连接串接入新主。同步组为空的阶段，就绪探针、首次投递和已确认回执的重投须返回 503。首笔已确认回执完整保留，未复制的新回执不存在，仅本地确认的回执只保留正文。将隔离的旧主端点用新数据目录重建为新主的同步备库，再验证就绪恢复。首笔重投保留原确认，剩余回执重投后生成新确认。最后从重建的备库逐笔核对完整正文、摘要和确认时间。保留日志中的受保护就绪恢复耗时、确认回执丢失数和未复制却收到确认的请求数。

追加一台独立核对备库，并暂停它的 WAL 重放，保持主库与原同步备库正常写入。核对备库缺少正文时，接收端须返回 503 且不生成确认时间。仅缺少确认时，首次投递和原样重投也均须返回 503，归档可以有 `confirmed_at`，但尚无 `standby_verified_at`。记录验收截止点，恢复重放并读到相同确认后重投，须返回 204，保留原确认且新增晚于截止点的核验时间。再次重投须保留首次核验时间。

### 混合读写下的主备切换

在具备 PostgreSQL 工具的非 root Linux 环境，从仓库根目录运行 `make cloud-manager-console`。用干净 Git 提交运行 `go -C reference/with-cloud-manager build -buildvcs=true -o /absolute/path/candidate/cloud-manager ./cmd/cloud-manager`。进入云管模块后执行以下命令。

```sh
CLOUD_MANAGER_TEST_MIXED_FAILOVER_BINARY=/absolute/path/candidate/cloud-manager \
  go test -count=1 -timeout=180s -parallel=3 ./app/integration/cloud \
  -run '^TestAcceptancePriorityCloudDatabaseFailoverUnderLoad$' -v
```

腾讯云、阿里云和华为云各运行一套独立的同步主备、接收回执的第三套 PostgreSQL，以及实际的 API 和 Worker 进程。候选 CLI 记录两次带备库核验的 HTTP 202。当一笔已结算，另一笔在厂商夹具已生效且厂商回执尚未返回时，关闭账号放量并用 `operation-recovery freeze` 创建数据库恢复代次。停主库之前，独立归档须已持久确认两笔原始受理，备库 WAL 重放点须覆盖已确认操作的终态和在途操作的派发事件。

围绕停主库持续 20 秒以每秒 20 次查询资产。稳定停写窗口内，资产查询和三笔新操作须返回结构化 503，旧库连接须拒绝写入。CLI 事件跟踪先输出执行中事件，停写期间须以该游标重连并实际收到 503。关闭原 Worker 并提升备库后，原 API 仍应拒绝就绪及同键受理回放。旧主保持关闭，以原端点的新数据目录重建同步备库后才恢复受保护就绪。查询正常阶段的 p95 门槛为 250 毫秒。

提升后核对先前的操作与终态投递 ID、原任务租约，以及故障及冻结期间拒绝的请求均无受理记录。用独立归档和原始客户端报告生成第 3 版恢复证明，由临时审阅密钥对原字节签名。只读结算前，候选的 `operation-recovery preview` 须识别在途操作，`thaw` 须拒绝。只读 Worker 等待原租约自然到期后通过远端观测结算，旧租约无法确认。CLI 续读至成功终态，输出须与分页事件账本逐条一致。

将独立归档的终态回执与新主库对账后，恢复账号的放量规则并重试一笔停写期间被拒的操作。普通 Worker 须完成领取轮询，截止点后受理的新任务保持排队且尝试次数为零。使用原签名证明预览通过后执行 `thaw`，然后核对在线快照的代次、证明摘要与解冻时间。新任务只产生一次云端效果，原请求用同一幂等键重放仍返回原受理。

发布策略启用 `require_live_thaw_proof`。候选 CLI 用故障前的独立受理导出、原始客户端报告、新主终态回执对账、事件指纹和实际生效的解冻证明生成待签材料。签名后复核新主快照中同一代次的冻结时刻、受理截止点、解冻时刻及证明摘要，并核对 WAL 重放点、受保护 API 恢复和云端结算耗时。将一笔归档确认改到切换后、改动解冻证明的外围空白，或修改时间线的冻结时刻，再次签名也须被拒绝。测试输出 `mixed_db_failover` 记录各阶段请求数、p95、故障至就绪的时间点、接管与结算时点、操作 ID 和跟踪事件数。该场景使用真实 PostgreSQL 和本地签名协议夹具，现场容量及厂商限额以目标环境证据为准。

在 4 CPU 的断网 Linux arm64 容器中以 PostgreSQL 17 并行运行三家演练。每家完成 400 次查询尝试，健康阶段查询 p95 的最大值为 17.18–17.66 毫秒。切换至受保护的 API 就绪耗时 4.187–4.189 秒，就绪至只读结算耗时 86.079–86.083 秒，包含等待原租约自然到期。三份签名均核对了故障前的两笔受理、恢复后终态和实际解冻证明。各修改一笔归档确认时间或改写解冻证明原文后重新签名，共六份材料均被拒绝。

### 主备切换后回查断连受理

沿用上述候选二进制和同步主备环境，执行以下演练。

```sh
CLOUD_MANAGER_TEST_MIXED_FAILOVER_BINARY=/absolute/path/candidate/cloud-manager \
  go test -count=1 -timeout=180s -parallel=3 ./app/integration/cloud \
  -run '^TestAcceptancePriorityCloudDatabaseFailoverWithLostAdmission$' -v
```

每家云提交两笔操作。回环代理确认第二笔已获得候选 API 的备库核验 202 后，在转发任何响应字节前断开客户端连接。原负载报告保留该笔的 `unknown` 状态，归档继续独立接收首次受理。切换完成并重建替代备库后，候选 CLI 用同一入口、原清单、原报告和指定的 API 构建执行 `reconcile-admission`。代理须只观测到两次 GET，分别回查原幂等键和操作详情。回查须保留原操作 ID、受理时间和目标，整个过程不重发 POST。

审阅用同一原始回查报告生成第 4 版解冻证明。只读结算前拒绝解冻，终态对账通过后用原签名解除数据库冻结。发布签名核验新主库内已提交的解冻摘要及 `admission_reconciliation_verified`，并逐笔核对原始归档和结算结果。仅改动回查报告外围空白，或将归档确认改到解冻之后，即使重新签名也须失败。断连的受理不纳入故障前客户端已收到 202 的覆盖率。

在 4 CPU 的断网 Linux arm64 容器中以 PostgreSQL 17 并行运行三家演练。每家完成 400 次查询尝试，健康阶段查询 p95 的最大值为 16.72–18.11 毫秒，受保护的 API 就绪耗时 4.142–4.164 秒。三份原始发布签名通过，两类改动重新签名后共六份材料均被拒绝。

### 初始容量档案下的主备切换

沿用上述候选二进制和同步主备环境，执行以下演练。三家厂商分开运行，每次为查询租户准备 50 个三云账号、200 个地域实例范围和 10 万条实例。隔离数据还包含同租户的私有账号和其他租户的同名资产。

```sh
CLOUD_MANAGER_TEST_MIXED_FAILOVER_BINARY=/absolute/path/candidate/cloud-manager \
  go test -count=1 -timeout=600s ./app/integration/cloud \
  -run '^TestAcceptancePriorityCloudDatabaseFailoverAtCapacity$' -v
```

切换窗口内以每秒 200 次计划速率持续 30 秒，轮询首页、账号筛选、稀有关键词、空结果、共享账号和私有账号六类查询。切换前及恢复后分别确认每类查询结果、租户范围和含排队延迟的 p95，门槛为 250 毫秒。稳定停写阶段校验结构化 503 且无资产数据。发送至读完响应期间跨越阶段边界的请求归入切换阶段，仍须通过 200 资产数据或 503 错误结构校验。验收核对全部 6,000 次计划请求，提升后的主库须保留原有 50 个账号、200 个范围和 10 万条实例。

同一次演练运行断连回查和第 4 版签名解冻。发布证据的 `load_profile` 引用原始查询档案及各阶段、各查询类型的测量结果。这一容量档案使用本地协议夹具与合成资产，真实沙箱的厂商配额、同步新鲜度和目标部署容量仍须单独认证。

在 4 CPU 的断网 Linux arm64 容器中使用 PostgreSQL 17。三家共完成 18,000 次计划查询。健康阶段按查询类型统计的最高 p95 分别为腾讯云 19.35 毫秒、阿里云 13.05 毫秒和华为云 62.86 毫秒。三轮稳定停写阶段共返回 1,742 次结构化 503。替代备库建成并恢复受保护就绪耗时 3.335–3.364 秒。三份带容量记录的恢复签名均通过。

候选构建 `ad33383f0` 在相同配置下再次完成三轮共 18,000 次计划查询。三家健康阶段各查询类型的最高 p95 分别为 15.26、64.03 和 14.74 毫秒。稳定停写阶段共返回 1,739 次结构化 503。替代备库建成及恢复受保护就绪耗时 3.369–3.665 秒。每家均在提升后的主库以两次 GET 回查断连受理，三份第 4 版恢复签名通过，六份篡改后重新签名的材料均被拒绝。

## PostgreSQL 时间点恢复演练

在仓库根目录运行 `make cloud-manager-console`。使用支持 Unix 套接字的非 root 环境，将同一 PostgreSQL 主版本的 `initdb`、`pg_ctl` 和 `pg_basebackup` 加入 PATH。进入云管模块后运行以下命令。演练只连接自行创建的临时 PostgreSQL 集群，远端状态由本地签名 TLS 夹具保存。

```sh
CLOUD_MANAGER_TEST_PITR=1 go test -race -count=1 -timeout=180s -parallel=3 \
  ./app/integration/cloud -run '^TestAcceptanceCloudManagerPointInTimeRecovery$' -v
```

腾讯云、阿里云和华为云分别使用独立的物理基础备份、WAL 归档及接收端数据库，恢复到各自的命名标记。标记前已有一次启动成功，另一次关机在远端生效且本地仍持有派发租约，同时留有一项未派发的启动。标记后提交的另一项请求和原关机的后续终态都进入归档。恢复前停止源 Worker 和数据库，确认原数据库连接拒绝写入。恢复后先启用恢复库派发冻结，再沿用可写的厂商配置和普通 Worker 进程验证数据库拦截。接管前核对原租约及到期时间，接管时旧持有者确认任务须失败。关机须通过只读观测结算，远端写入次数保持两次，且排序更靠前的未派发任务仍为 `queued`、尝试次数为零。未处置这项操作时，恢复库拒绝解除冻结。AWS 创建的自动重发冻结由 `TestAcceptancePersistentInstanceCreation` 验证。[PostgreSQL 归档与时间点恢复](https://www.postgresql.org/docs/current/continuous-archiving.html)

`TestAcceptanceOperationRecoveryFence` 单独验证同引用重复调用、旧代次与错误恢复引用、持有旧快照的派发事务、恢复库内旧排队项的处置，以及解冻后只有截止点之后受理的新任务被发送。它还验证旧 CLI 无签名写入被数据库回滚、篡改签名原文、跨项目绑定、清单遗漏、清单摘要变更和已通过核对的审计记录。

三云演练在只读回读前运行预览，须分别识别已在云端生效的在途操作、恢复库内未派发的旧任务，以及真正缺失的受理。回读及处置完成后重复预览，只剩原缺失 ID，解冻维持关闭。CLI 验收覆盖签名校验、全量计数、差异分页、无差异时的就绪标记，以及错误项目绑定时隐藏恢复库相关字段。

`TestAcceptanceOperationRecoveryFence` 保留正确的操作终态和已签名清单，分别注入缺少终态、结论相反、时间越界以及终态之后出现另一状态的事件历史。预览按 `terminal_event_mismatch` 定位操作，解冻重新检查并保持冻结。恢复原事件后，同一签名清单可以解冻。

源端结算后，发布器将两条成功事件送达独立的 PostgreSQL 接收库。恢复后的发布器重送原启动事件，并发送重新生成的关机事件。接收端验证 HMAC，检查前者的投递 ID 和正文摘要，后者使用新的投递 ID 以及原有效果标识。两条时间线合计应留下三条投递回执和两条业务效果记录。

同一接收库还持久保存四条签名首次受理回执。恢复试验从独立归档读取受理身份和受理时间，并与预先选定的终态处置组合成解冻核验清单。重投恢复点前的回执须沿用原投递 ID 和正文，接收库始终保留四条受理。回执见于接收库而缺失于恢复库的操作必须阻止解冻。

`admission-archive proof` 验收包括窗口两端、显式纳入的历史受理、超出截止点、不同来源和项目、缺失项、重复项以及审阅顺序。三云物理恢复演练通过该命令生成草稿，对原字节签名后调用恢复预览。恢复点前回执重投后，重新生成的草稿须与原草稿字节一致。

在 `client_reports` 中提供独立的客户端报告时，`TestAcceptanceAdmissionArchiveProof` 验证命令能发现审阅与归档同时漏掉的已确认操作、只有审阅无归档的操作、项目不符及云盘摘要差异。对应失败不会输出可签名草稿。核对通过的草稿包含客户端报告摘要。

`admission-archive audit` 以独立客户端的 202 和归档持久化确认核对故障时点覆盖。在三云物理演练中，针对同一笔已返回 202 的操作，发布器启动前报告缺失。回执到达后重新使用相同截止点，报告改为迟到并继续失败。验收还覆盖写入早于截止点而确认迟到、旧记录缺少确认、批量计数、截止时点相等、响应跨过截止点、结果不确定和跨项目字段隐藏。

`TestAcceptanceAdmissionArchiveAudit` 使用真实 PostgreSQL 核对版本 2 归档与客户端摘要。正确匹配计入 `client_receipts_matched`。分别替换客户端实例、云盘或受理时间时，审计失败并返回请求序号、操作 ID 和 `archive_client_receipt_mismatch`。

`TestAcceptanceOperationAdmissionArchive` 覆盖登记前的迁移检查、跨租户和项目隔离、审批转队、同键重试、入队失败回滚和关闭订阅。工单补发验收检查同一首次事件同时产生工单和受理回执。三云物理恢复使用可部署的归档接收处理器和导出仓储。接收端验收另外覆盖过期签名、正文身份冲突、重复 JSON 字段、不同来源的相同操作 ID、导出时间端点、存储损坏和数据库故障。

独立进程验收在空库上重复迁移，接收角色只具有归档和确认所需的权限，并发重投同一回执只保存一行。进程收到 SIGTERM 后完成排空，随后用只读角色执行 CLI 导出。归档库未创建云管操作账本。

持久化确认验收将数据库会话默认设为异步提交，并在归档表和确认表的写入触发器核对当前事务采用同步提交。确认事务注入失败后接收端返回 503，已经持久化的原正文仍可查到，确认时间留空。原样重投补齐确认并保留首次写入时间，历史截止点判为迟到。

在独立 PostgreSQL 17 归档库中复现相同故障，收到 503 后立即中止 PostgreSQL。数据库崩溃恢复后仍保留正文和待确认记录，重投得到 204，原截止点的覆盖核对继续失败。关闭 `fsync` 时，就绪探针和签名回执接收均返回 503。

在恢复库启动发布器前，读取独立接收库持久化的终态回执。云端只读观测前，对账应将原启动标为 `matched`、关机标为 `source_unsettled`。只读结算后对账应报告一个 `matched` 和一个 `regenerated`。CLI 验收还覆盖缺失操作、跨项目隔离、摘要冲突和已结算但缺少发件箱记录。

为接收端导出声明完整的 `coverage` 窗口后，核对另一侧的缺失回执。CLI 验收覆盖同一时刻的不同终态、窗口起止、本地四种投递状态、时间冲突、重新生成的投递、跨项目空清单，以及过大窗口拒绝。

对账检查重建投递的原回执时间，覆盖操作受理和本地终态的两个端点，以及刚好落在两端之外的回执。即便异常时间落在接收端导出窗口内，仍报告 `conflict`，对应的预期效果为 `receipt_unverified`。报告保留本地终态时间供复核。

演练也独立保存预期结算的操作 ID 和预期终态，并通过 `expected_effects` 加入覆盖清单。只读接管前，应显示在途操作的回执尚未核实。接管结算后，原投递和重建投递对应的预期效果均应通过。将故意留在恢复点之后的已受理操作加入同一清单时，对账须报告该操作缺少回执。处置完恢复库内所有旧任务后，带有这笔独立受理记录的解冻核验仍必须失败。目标环境归档故障前的受理记录、预期终态和接收端实际导出，按相同窗口核对缺失与终态差异。

恢复前保存两个终态事件的序号和指纹。确认恢复点前的事件通过续读校验，恢复点后丢失的终态先因游标超前返回 409。只读接管重新生成终态后，日志序号已追上原游标，旧指纹仍因历史分叉被拒绝。CLI 通过 HTTPS 核对旧指纹返回非零且无事件输出，重新读取历史并使用新指纹后按终态成功退出。

每家通过后输出一条 `physical_pitr` JSON，记录恢复点、停主、来源隔离、API 就绪、租约接管、云端结算以及回执对账完成的时间。`recovery_point_lag_ms` 是恢复点至停主的时间差，`api_recovery_ms`、`cloud_settlement_ms` 和 `receipt_reconciliation_ms` 分别记录三个恢复阶段的耗时。报告保留已确认、已接管和缺失的操作 ID。`event_continuity` 记录保留、丢失、回退和重新结算后的十进制字符串序号。

在 4 CPU 的 Linux arm64 容器内以 PostgreSQL 17 并行运行三家演练，API 恢复就绪耗时 428–526 毫秒，就绪至云端结算耗时 105–134 毫秒，结算至回执复核完成耗时 59–62 毫秒。每家预先留出一条恢复点后受理，三份含该受理的覆盖报告均标记回执缺失。

本地 PostgreSQL 18 在竞态检测下通过三家云协议夹具的续读演练。三条 `physical_pitr` 记录均报告保留序号 4、丢失序号 9、回退后最后序号 6 和只读接管后序号 35。原终态指纹在 6 和 35 两个阶段均被拒绝。

目标环境验收还需核对存储和归档连续性、旧实例隔离、恢复点之后有无未入账的云端效果、对外发件箱接收方状态，以及实际 RTO 和 RPO。

## API 滚动升级与回退演练

在基线和候选各自的源码根目录运行 `make cloud-manager-console`，再各自执行 `go -C reference/with-cloud-manager build -o "$ROLLOUT_BINARY" ./cmd/cloud-manager`。为两次构建分别指定不同的输出路径，记录源码版本、构建配置和产物 SHA-256。使用非 root 环境，并将同版本 PostgreSQL 的 `initdb`、`pg_ctl` 和 `pg_basebackup` 加入 PATH。进入候选源码的云管模块后运行。

该用例校验终态事件首次引入 `effect_id` 时的兼容性，使用已验证的历史基线 `1c2e1e45`。在 Linux 上用独立进程运行两版 Worker，使各自使用与迁移匹配的 SQL。

```sh
CLOUD_MANAGER_TEST_ROLLOUT_BASELINE=/absolute/path/baseline/cloud-manager \
CLOUD_MANAGER_TEST_ROLLOUT_CANDIDATE=/absolute/path/candidate/cloud-manager \
CLOUD_MANAGER_TEST_ROLLOUT_PROCESS_WORKERS=1 \
  go test -race -count=2 -timeout=150s -v ./app/integration/cloud \
  -run '^TestAcceptanceCloudManagerAPIRolloutAndRollback$'
```

基线进程先迁移和受理，再与候选进程共用同一临时 PostgreSQL。候选启动后先通过存活探测，在迁移前返回未就绪。候选迁移期间持续探测基线就绪及操作读取，再核对两版 API 同时可用。候选用原幂等键读取基线的待执行请求，校验原操作 ID、目标、动作、状态和受理时间。随后候选受理新的操作，基线读取其结果。停止候选并在同一监听地址启动基线，保留候选的数据库迁移。

核对两个版本的操作时间线、管理员审计及项目隔离。比较已有终态事件的投递 ID 和原始正文，候选迁移后生成的终态在回退后保留原效果标识。候选留下一项已到期的开机请求，基线 API 用原幂等键找回同一操作，随后由回退后的 Worker 结算。三次预期写入各发生一次。一项到期时间更晚的基线请求贯穿演练并保留零尝试次数。

演练启动基线和候选各自的 `worker` 子命令，分别在腾讯云、阿里云和华为云协议夹具上执行。启动基线 Worker 之前，先让候选的 `observe-only` Worker 完成一次 PostgreSQL 队列轮询并退出，再检查已到期的未派发操作仍处于排队状态且尝试次数为零。

独立进程模式也演练启用放量策略后的回退。候选先设置白名单、受理一笔操作，再冻结策略并关闭账号写入。基线 API 拒绝新申请，基线 Worker 将原排队任务结算为失败，厂商写入计数保持不变。恢复候选后，先验证空策略继续拒绝新申请，再逐项放行并核对旧操作回执未复活，新请求只产生一次厂商效果。

独立进程模式使用临时 CA，证书信任限定在各 Worker 子进程。测试 HTTPS 代理仅接受当前夹具的厂商主机名，并始终连接同一回环 TLS 监听器。在容器中复跑时，可用 `go test -c` 构建与容器架构一致的测试程序，将它与两个产物放入带 PostgreSQL 工具的 Linux 容器，以非 root 用户在 `--network none` 下运行测试。

在限额 4 CPU 的 Linux arm64 容器中使用 PostgreSQL 17，以 `1c2e1e45` 为基线运行独立进程演练，三家优先云均通过。候选迁移和就绪耗时 213–372 毫秒，回退就绪耗时 57–62 毫秒。演练启用默认初值的派发预算，验证首次派发能结算并更新下一次允许派发的时间。进程回退仍阻止冻结账号写入，重新升级并放行后只产生一次新的夹具效果。

目标环境使用拟上线和可回退版本复跑，并核对真实流量切换、实际 Worker 副本的排空和接续、下游接收方对事件字段的兼容，以及批准账号的逐档放量和写入冻结。

队列租户索引的在线迁移单独验证。保持一个持有队列表写入锁的事务，让索引创建进入等待阶段。在等待期间通过既有 API 受理开机，观察共享 Worker 领取、写入和结算，核对厂商夹具仅接到一次派发。中断后校验迁移未记账及首个索引无效。释放等待事务后同时运行两个迁移实例，确认修复后两个索引可用，只有一条完成记录，并用原幂等键找回同一操作。目标环境另测较大队列及长事务下的构建时长、CPU、I/O 和受理尾延迟。

## 资产接管滚动升级与回退

使用 `2edc0f102` 为基线，按 API 滚动升级演练的方法独立构建基线和候选，并将同版本 PostgreSQL 工具加入 PATH。在候选源码的云管模块运行。

```sh
CLOUD_MANAGER_TEST_TAKEOVER_ROLLOUT_BASELINE=/absolute/path/baseline/cloud-manager \
CLOUD_MANAGER_TEST_TAKEOVER_ROLLOUT_CANDIDATE=/absolute/path/candidate/cloud-manager \
  go test -race -count=1 -timeout=240s -v ./app/integration/cloud \
  -run '^TestAcceptanceCloudManagerTakeoverRolloutAndRollback$'
```

三家云分别使用独立的临时 PostgreSQL 和本地资产夹具。先验证基线能直接恢复云盘平台写权限和缩小实例限制范围，再恢复受限状态。候选就绪前执行 `0249_management_takeover_constraint`，迁移期间持续读取基线的就绪和实例策略。两版就绪后，基线对同样的直接写入返回 `503`，候选对应接口返回 `409`，模式和版本保持不变。通过候选提交并独立审批后，基线能读取新策略，再次提交同一审批决定仍返回原申请。数据库中只登记一次已应用版本。

基线重新收紧策略后，停止候选并在该监听地址启动基线。保留全部数据库迁移，核对回退后仍拒绝扩大写权限，且可读到原限制。

本地 macOS arm64 使用 PostgreSQL 18.4，以 `2edc0f102` 为基线、`9ba9e35e2` 为候选，在竞态检测下通过三家用例。迁移期间腾讯云、阿里云和华为云的基线分别完成 84、123 和 76 轮就绪与策略读取，全部返回成功。目标环境使用拟上线和可回退版本复跑，验证生产负载下的迁移等待时间，以及负载均衡是否将审批流量路由到现版 API。

## 实例网络策略回退演练

使用 `d8dce585d` 为基线，按 API 滚动升级演练的方法构建两版 Linux 二进制。在同一个 Linux 环境准备 PostgreSQL 工具，并以非 root 用户在隔离网络运行。

```sh
CLOUD_MANAGER_TEST_LAUNCH_ROLLOUT_BASELINE=/absolute/path/baseline/cloud-manager \
CLOUD_MANAGER_TEST_LAUNCH_ROLLOUT_CANDIDATE=/absolute/path/candidate/cloud-manager \
  go test -count=1 -timeout=200s -v ./app/integration/cloud \
  -run '^TestAcceptanceCloudManagerLaunchNetworkRollback$'
```

三家优先云分别在迁移前创建一笔已排队和一笔待审批的实例操作，并使用旧版设置外部管理。保留 `0250_launch_network_policy` 回退 API 后，数据库拦截旧版的模板发布、直接创建、模板启动、审批和未结操作涉及的模式切换。同键重试可读取原回执。验收同时核对拒绝的事务没有新增模板、操作或审批记录。

启动旧版 Worker，观察其尝试派发登记并返回队列轮询，核对任务保留租约、操作仍为排队且厂商夹具写入为零。停止旧版 Worker 后用测试时钟边界模拟租约到期，启动候选 Worker，核对原操作以 `dispatch_unavailable` 结案、配额预留释放且没有派发登记。目标环境用拟上线及可回退版本复跑，并核对实际派发排空和迁移期间的锁等待。

断网 Linux arm64 容器使用 PostgreSQL 17，腾讯云、阿里云和华为云各自的子网、安全组用例共六组全部通过。每组核对两个版本各自的 Worker 过程以及厂商 TLS 夹具的零写入计数。

## 盘点跨版本接续与回退

使用 `51bf88c02` 为基线，并按上一节的方法构建基线和候选 Linux 二进制。在同一个 Linux 环境准备 PostgreSQL 工具和两份产物，再运行三云数据库盘点演练。测试为每个厂商建立独立的临时数据库，TLS 代理仅访问该厂商对应的回环夹具。

```sh
CLOUD_MANAGER_TEST_INVENTORY_ROLLOUT_BASELINE=/absolute/path/baseline/cloud-manager \
CLOUD_MANAGER_TEST_INVENTORY_ROLLOUT_CANDIDATE=/absolute/path/candidate/cloud-manager \
  go test -race -count=1 -timeout=120s -v ./app/integration/cloud \
  -run '^TestAcceptanceCloudManagerInventoryRolloutAndRollback$'
```

基线收到续页 429 后保留检查点。候选在基线 API 持续读资产时应用 `0238_inventory_page_write_id` 和 `0239_inventory_missing_confirmation`，然后从原游标继续盘点。候选也创建一次续页受阻的检查点，由基线在保留迁移的数据库上接管。两个方向都须保留盘点代次和凭据绑定，首页各只读取一次。最后由候选确认缺失，基线回退后继续读取、盘点并重新发现同一资产，移除与恢复各保留一条历史。

本机断网 Linux arm64 容器使用 PostgreSQL 17 和 4 CPU，三家优先云协议夹具均通过。基线在迁移期间完成 17–23 轮就绪与资产读取，期间的请求全部成功。

## 混合负载下 Worker 进程丢失演练

从干净的 Git 提交在 Linux 用 `go build -buildvcs=true` 构建候选云管二进制，准备 `initdb`、`pg_ctl` 和 `pg_basebackup`，以非 root 用户运行。演练为腾讯云、阿里云和华为云各创建两套临时 PostgreSQL，分别承载操作账本和受理回执归档。厂商协议 TLS 夹具和归档接收端均只监听回环地址。

```sh
CLOUD_MANAGER_TEST_WORKER_LOSS_BINARY=/absolute/path/candidate/cloud-manager \
  go test -count=1 -timeout=160s -v ./app/integration/cloud \
  -run '^TestAcceptancePriorityCloudWorkerLossUnderLoad$'
```

候选 CLI 在 15 秒内每秒发出 20 次资产查询，并采样盘点新鲜度。同一候选的 `operations measure-admission` 在窗口开始和第 8 秒各提交一笔开机。首次开机在厂商夹具生效，厂商回执暂扣。演练启动第二个 Worker，确认两者都已连接 PostgreSQL，再强制终止第一个进程。签名门禁核对客户端在终止前已观测到 API 的 HTTP 202。API 保持就绪，第二个 Worker 为另一实例派发窗口内的新操作。使用原幂等键重试获得同一受理 ID，操作账本仍只有两笔记录。

保留原操作的 90 秒租约直到自然到期，记录第二个 Worker 接管时点。旧租约确认须被拒，接管仅通过远端读取收敛，两台实例各产生一次预期写入，并保留终态审计和发件箱投递记录。演练从候选 API 读回事件，重算事件指纹并核对两笔首次派发的 Worker 构建。另一租户凭据无法读取这两笔操作。

结算后，独立归档从签名发件箱接收两笔首次受理记录。候选的 `prepare-release-evidence` 和 `verify-release` 逐笔比对归档与原始受理报告，把资产查询、盘点、派发、租约到期及只读接管关联到同一容量窗口。策略启用 `require_ledger_lease_expiry`，把终止 Worker 前从队列读到的租约到期时间与在线观察事件精确对账。用临时审阅密钥对草稿原字节签名后，核验须返回三项实际时延和 `ledger_lease_expiry_verified: true`。将证据中的原租约到期时间改到接管之后，或仅调早 1 毫秒且保持其他时延均在门槛内，生成草稿都须失败，重新编码并签名的材料也须被拒绝。测试输出的 `worker_loss_capacity` JSON 保存故障及 HTTP 受理观测、厂商写入、租约和结算时点，以及写入次数和在线事件引用。目标沙箱还需使用批准规模和实际厂商环境复跑。 [Worker 减员签名合同](release.md#worker-减员与租约接管)

在 4 CPU 的断网 Linux arm64 容器中用 PostgreSQL 17 并行运行三家严格核验用例。每家完成 300 次资产查询及 10 轮盘点采样，查询 p95 为 10.46–13.19 毫秒。签名报告记录存活 Worker 于原进程消失后 7,150–8,128 毫秒独立写入，包含等待第二个提交时隙的时间。原租约到期至接管首次读回耗时 881–939 毫秒，读回至结算耗时 57–58 毫秒。三份原证据均通过在线租约核对及签名验证。每家对租约做两种改动，共六份重新签名的材料均被拒绝。

## 通过真实集群视图采集 AOF

2026-12-17 在 Colima 上分别验证 Redis 7 Alpine 和 Valkey 8 Alpine 的三主节点采集与恢复。镜像分别固定为 `redis@sha256:7f7d30b7fdd09467bac58198a1f166dd69789d348d4fe859cccb20e0cf287fbe` 和 `valkey/valkey@sha256:bed06242130285d540e3ab29a3a4128b72a05aeef0753d89320d5c1bd9a3998f`。每次使用隔离容器中的三个进程、回环地址和独立内存盘。源容器移除后使用全新容器恢复。没有连接生产集群。

1. 在端口 7100、7101、7102 启动开启集群、AOF 和逐次同步的实例，禁用截断容错。按序分配 0–5460、5461–10921、10922–16383，通过 `CLUSTER MEET` 组网。在三个节点确认 `cluster_state:ok`、`cluster_slots_ok:16384` 和 `cluster_known_nodes:3`。
2. 用客户端集群模式从非归属节点分别写入 `key:{b}`、`key:{c}`、`key:{a}`，值分别为 `one`、`two`、`three`。指定同一小时后的绝对毫秒过期时间。各节点的 `DBSIZE` 应为 1。停写后导出三份节点视图，正常关闭实例，取出各自的 `appendonlydir`。
3. 按[离线采集说明](../operations/cache-aof-backup.md)填写 `cluster_views`，不手填槽位。运行 `cache-aof-backup`，移走三个源目录后使用生成的 `restore.json` 执行 `cache-aof-stage-restore`。两次回执逐项相同。
4. 在空白环境仅加载暂存的 AOF，不复制旧节点身份。根据回执补齐各节点尚未持有的槽位并重新组网。两种引擎均通过步骤 1 的三项检查，三个分片各有一个键，从其他节点经重定向读到原值，`PEXPIRETIME` 与源端逐毫秒一致。

`go test ./app/delivery -run TestCacheAOFBackup` 覆盖视图冲突、迁槽、缺失、重复主节点、副本归属变化和手填槽位冲突等。以上实测验证本地采集、暂存和集群数据读回。审批、回执续办与多机部署按下节独立验收。

### 迁入制品与审批配置交接

同日使用以上两个三主节点集群的真实 AOF 和原始回执，迁移备份目录并移走原 `restore.json`。运行 [cache-aof-prepare](../operations/cache-aof-backup.md#从异地备份生成审批配置)，核对回执原始文件摘要与输出的绑定。提取生成配置中的分片字段进行隔离暂存和读回，两个引擎的键值、`DUMP` 摘要和绝对过期时间均与源端一致。

分别创建临时 Docker 内部隔离网络，生成绑定真实引擎和网络的目标配置。首次运行 `cache-aof-restore-plan` 得到申请，异或第三个分片增量文件末字节后命令失败且无申请输出。恢复原字节后生成的申请与首次逐字节相同。本次未将该申请提交到在线审批系统。

`TestCacheAOFPrepareCommand` 覆盖备份标准输出到单节点私有配置的交接与漏参拒绝。`TestCacheAOFPrepareRelocatedBackup` 覆盖两种引擎的三分片迁入、错误摘要、容量不符、已有目录和控制台登记。Linux 专用 `TestGeneratedCacheAOFRecovery` 已改为使用实际采集与迁入命令的底层实现构造审批配置。

## Redis 与 Valkey 的 AOF 恢复续办

本地验收可分别用 `PLUMEGO_REDIS_AOF_RESTORE`、`PLUMEGO_VALKEY_AOF_RESTORE` 和 `PLUMEGO_STANDALONE_AOF_RESTORE` 运行 `TestLiveCacheAOFRestore`。使用可丢弃环境，测试会短暂改写一个后置分片的 AOF。`PLUMEGO_CACHE_AOF_NETWORK_DRIFT=1` 在集群写授权期间加入未登记容器。`PLUMEGO_CACHE_AOF_READBACK_DRIFT=1` 在单节点的最终授权期间加入一个测试键。两个用例均验证相应变更阻止发布成功回执。`TestAcceptanceLocalCacheAOFRecovery` 配合 `CLOUD_MANAGER_TEST_DATABASE_URL` 和 `PLUMEGO_API_AOF_RESTORE` 可联测审批 API 与真实连接器。

实际验收可对可丢弃的目标手工准备独立 profile，将 `PLUMEGO_REDIS_AOF_CONSOLE`、`PLUMEGO_VALKEY_AOF_CONSOLE` 或 `PLUMEGO_STANDALONE_AOF_CONSOLE` 指向对应配置，配合 `CLOUD_MANAGER_TEST_DATABASE_URL` 运行 `TestLiveCacheAOFConsoleWorkflow`。测试会短暂修改最后一个分片的增量制品，检查损坏拦截、独立审批、槽位和数据读回，以及丢失回执后的对账。

在隔离 Colima 中以 Redis 7.4.12 三分片、Valkey 8.1.13 三分片和 Redis 7.4.12 单节点运行 `TestLiveCacheAOFRestore`。授权中断后，未启动分片的源归档离线会阻止新写入。已启动分片的源归档离线后，控制台预检及重新审批仍可继续加载剩余分片。两个集群最终分别读回全部 16,384 个槽位和每个分片的数据样本。所有源归档离线后，仍能复用原计划核对已完成的回执。Colima 数据盘空间耗尽，本次真实引擎测试使用绑定内存文件系统的专用 Docker 卷。

### 自动生成三分片恢复数据

在隔离的 Linux 测试机上准备独立 PostgreSQL 测试库和专用 Docker 引擎。引擎需要支持内部桥接网络的 `isolated` 网关模式。将 `CLOUD_MANAGER_TEST_DATABASE_URL` 和 `CMP_TEST_AOF_SOCKET` 分别设为测试库连接地址和 Docker 套接字绝对路径。`CMP_TEST_REDIS_IMAGE`、`CMP_TEST_VALKEY_IMAGE` 分别指定本地已有的可信镜像，使用带完整 SHA-256 摘要的引用。镜像须包含对应的服务端与命令行工具。测试不会拉取镜像。

在云管模块目录执行下列命令。

```sh
go test -count=1 -v -timeout 12m -run '^TestGeneratedCacheAOFRecovery$' ./app/integration/api
```

两个引擎各执行 API 直接提交和控制台预检提交。每组启动三个无外部网络的单机源，写入常驻键和一小时后过期的键，首个源另做 RDB 快照。停止写入后采集真实 AOF 清单、文件摘要和样本。迁移备份目录，移走源分片并删除源配置与旧 `restore.json`，仅用迁入制品、单独保存的回执及目标配置重建审批资料。核对字节数、分片数及目标预检返回的绑定摘要，再恢复到新建的隔离集群，核对 16,384 个槽位、数据、过期时间和台账。控制台流程注入增量文件损坏、撤销授权和成功回执丢失，检查只读对账不会重启或替换目标容器。测试通过 HTTP 接口驱动控制台流程，不操作浏览器。结束后清理本次生成的容器、匿名卷、网络和临时目录。若进程被强制终止，应销毁专用测试环境。

2026-12-17 在不挂载宿主目录的 Ubuntu arm64 临时虚拟机上运行以上四组用例，Docker 29.1.3、PostgreSQL 16.16，合计 156.02 秒。两个镜像由镜像站按以下固定摘要提供。

- Redis 7.4.12 使用 `redis@sha256:7f7d30b7fdd09467bac58198a1f166dd69789d348d4fe859cccb20e0cf287fbe`。
- Valkey 8.1.13 使用 `valkey/valkey@sha256:bed06242130285d540e3ab29a3a4128b72a05aeef0753d89320d5c1bd9a3998f`。

| 引擎 | 审批入口 | 台账 RPO（毫秒） | 台账 RTO（毫秒） |
| --- | --- | ---: | ---: |
| Redis | API | 7435 | 9845 |
| Redis | 控制台 HTTP | 6663 | 31475 |
| Valkey | API | 6622 | 8508 |
| Valkey | 控制台 HTTP | 6653 | 30427 |

以上数值包含生成样本或等待审批的时间，仅用于复核本次台账。结束后容器、卷和自定义网络数量均为零。本次通过同一虚拟机内的目录迁移模拟源路径不可用，未验证跨机房传输。

## 本地备份保留的手动保护

在 Darwin arm64 的独立本地仓库通过实际 `site-delivery snapshot-retention-plan` 和 `snapshot-retention-apply` 验证最新备份、过期恢复基线和另一份到期备份。固定基线的清单 SHA-256 后，旧计划摘要被拒绝。重新预览和应用后，基线的载荷原样可读，未固定的到期备份已回收。运行 `go test -race ./app/delivery -run TestSnapshotRetentionPinsProtectApprovedManifests` 可复现摘要不符、保护项缺失、回收中断、重复编号和移除保护。 [本地仓库策略](../operations/application-delivery.md#本地仓库配额与保留)
