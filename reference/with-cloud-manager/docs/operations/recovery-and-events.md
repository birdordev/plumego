# 操作执行、故障恢复和事件投递

[返回云管文档目录](../../README.md)

## 实例操作受理

`POST /v1/tenants/{tenant}/projects/{project}/instance-operations` 受理对已盘点实例的 `start`、`stop`、`reboot`、`delete`、`attach-volume` 和 `detach-volume`。正文包含 `account`、`region`、`asset_id`、`action`。请求要求实例当前 `ownership_revision` 对应的强 `If-Match`，以及调用方生成的 `Idempotency-Key`。

请求人须具备项目执行权限和账号写权限，实例须属于该项目并处于可操作的观测范围。成功返回 202 和 `Location`。通过 `GET {Location}` 查询项目操作账本。同主体、同项目、同键、同请求重放原操作。键已用于其他请求或实例已有活动操作时返回 409。项目活动操作上限默认为 100，可通过 `cmp_instance_operation_budgets` 配置。达到上限时返回 429。

操作和初始审计事件在同一事务写入。直接受理的操作在同一事务写入 Plumego SQL 队列，返回 `queued`。删除、卸载卷及命中项目审批规则的操作返回 `awaiting_approval`，批准后才入队。Worker 执行已入队操作并观测结果。

### 实例操作 Worker

`CLOUD_MANAGER_WORKER_PROFILES` 指向私有 JSON 文件，映射本地凭据引用到厂商配置文件。配置须与账号已校验的远端身份一致。使用独立的授权身份运行 `go run ./cmd/cloud-manager worker`。每个进程逐个领取队列任务，可通过多个进程并行。

`cloud-manager migrate` 应用 `0174_operation_account_cooldown` 后，腾讯云、阿里云和华为云的厂商 API 限流由操作 Worker 共享。HTTP 429 或厂商返回的限流码会延后同一租户、同一云账号的后续领取，冷却至少 15 秒。HTTP 错误响应中的 `Retry-After` 最多采用 24 小时。镜像复制受源账号和目标账号两边的冷却约束。其他账号照常领取，等待中的任务保留尝试次数，项目积压报表把未到期的等待计为延期。盘点控制器和直连 Kubernetes 集群使用各自的调度。已经取得租约的任务可完成当前尝试，派发结果不明时沿用原有只读续查规则。

分离数据库角色时，向操作 Worker 授予 `cmp_operation_cooldown_blocked_claims` 的读取权限，以及 `cmp_operation_account_cooldowns` 的读取、插入和更新权限。先运行迁移，再将所有派发 Worker 升级到当前版本，完成跨副本冷却切换。回退旧派发 Worker 会恢复该版本的领取策略。

应用 `0175_operation_worker_rotation` 后，未设置 `CLOUD_MANAGER_WORKER_TENANT` 的共享 Worker 在有可领取任务的租户之间轮转。未领取过的租户优先，其余按上次领取轮次排序，租户内仍按任务优先级和到达顺序。租约和轮次在同一事务提交。没有取得轮转租约时，Worker 尝试普通领取，避免游标竞争闲置执行槽。同账号冷却和只读 Worker 的领取限制均参与轮转的可领取判断。分离数据库角色时，共享 Worker 需要读取和更新 `cmp_operation_tenant_dispatch`，并对 `cmp_operation_worker_turn` 拥有 `USAGE`。创建租户的角色需要向轮转表插入行的权限。

应用 `0149_operation_worker_tenant` 后，为选定租户的 Worker 设置 `CLOUD_MANAGER_WORKER_TENANT` 等于租户 ID，即可为该租户预留进程执行容量。专用 Worker 仅领取该租户的新任务与到期租约，并将自动超期清理限制在同一租户。专用领取保留共享轮次。共享 Worker 同时服务有专用进程的租户。`dispatch` 和 `observe-only` 均可组合租户范围。跨进程租约与提交前权限复核照常生效。恢复时为每个需要对账的租户安排可领取其任务的只读 Worker。

`cloud-manager migrate` 先执行事务内迁移，再用独立的 30 分钟窗口并发建立这两个索引。迁移连接使用 PostgreSQL 直连或会话池模式。构建期间 API 可继续受理，共享 Worker 可继续领取。迁移只在两个索引都可用时记账，专用 Worker 在此之后才能启动。中断后重跑同一命令即可复用已完成的索引，并重建构建中断留下的同定义无效索引。遇到同名异定义时迁移会报冲突，保留现有对象。

上线前在目标队列规模下测量在线构建增加的 CPU、I/O 和写入延迟。回退到支持专用 Worker 之前的版本时，先排空并停止专用副本，再按回退版本的共享容量计划启动 Worker。

#### 执行池与连接预算

运行 `cloud-manager migrate` 应用 `0176_operation_worker_pools` 后，可分别部署 `CLOUD_MANAGER_WORKER_POOL=short` 和 `CLOUD_MANAGER_WORKER_POOL=long` 的 Worker。短操作池处理云实例启动、停止和重启。长操作池处理其余操作，包括数据库恢复、镜像复制和 Kubernetes 工作负载伸缩。默认值 `all` 继续消费原队列的全部操作。

两个池按原操作账本识别任务归属，使用同一队列与租约协议。租约接管和超期清理也受池范围约束。两个池均支持独立副本数、租户专用 Worker 和只读恢复模式。分离数据库角色时，短池和长池的 Worker 分别需要读取 `cmp_operation_short_tasks` 和 `cmp_operation_long_tasks`。升级时先运行迁移，启动两个专用池后排空共享 Worker。回退时排空专用池，再恢复共享 Worker。

PostgreSQL 领取事务内的过期清理会跳过被其他事务锁住的行，其余到期任务照常结算，就绪任务仍可领取。跳过的过期任务继续排除在领取范围外，行锁释放后由后续领取或批量清理结算。已有有效租约的任务保留原租约。

迁移 `0354_operation_worker_pool_rotation` 从原轮次初始化短池和长池的独立租户游标。两个池各自更新轮次，`all` 继续使用原游标。迁移先安装租户登记触发器，再在同一事务补齐已有租户。分离数据库角色时，在启动新版共享短池和长池前，分别授予对应角色 `cmp_operation_short_tenant_dispatch` 或 `cmp_operation_long_tenant_dispatch` 的 `SELECT` 和 `UPDATE` 权限，并沿用 `cmp_operation_worker_turn` 的 `USAGE`。负责创建租户的引导角色需要向两张新表 `INSERT` 的权限，迁移后先完成授权再创建租户。租户专用 Worker 的领取不更新轮次。旧版可在保留迁移的数据库上继续使用原游标。所有短池和长池的共享副本升级并排空旧版后，按池独立轮转在全部副本生效。

盘点、短操作、长操作和账单使用独立进程，各自配置 `CLOUD_MANAGER_DB_MAX_OPEN_CONNS`。该值限制单进程的 PostgreSQL 打开连接数，须为正整数。未设置时，操作 Worker 默认 2 条，普通盘点控制器、账单控制器和事件发布器默认各 4 条，实时工作负载控制器默认 8 条。项目 API 的数据库池可用同一变量独立配置。部署容量按各进程上限乘以副本数求和，并为滚动发布额外预留新旧副本的并发连接。

普通盘点控制器每个进程运行四个执行槽，同一租户最多同时占用三个。达到上限的租户等待本进程结算在途计划，其余槽继续按数据库中的租户轮次领取。只有一个租户有到期计划时，该进程并发盘点上限为三个账号。其他副本各自计算执行槽，同一云账号在所有副本间只持有一个普通盘点租约。各槽遵守请求期限和账号冷却。关闭进程会取消在途请求，并在原租约约束下释放或结算计划。

运行中的操作 Worker 遇到 PostgreSQL 短暂断连、只读切换及可重试事务冲突时退避，领取每次最多等待 5 秒。已取得的厂商回执、操作状态流转及队列结算在原租约下重试落库。提交响应丢失时，Worker 核对账本是否已记录相同结果，避免重复写入事件。重试窗口结束后，持久状态及租约仍决定由谁接管，厂商结果不明的操作沿原有观测或人工复核路径处理。

应用 `0237_operation_consecutive_evidence` 后，VPC、子网、安全组及其规则、镜像、快照、云盘和弹性公网 IP 的删除或释放，以及弹性公网 IP 的绑定和解绑、负载均衡后端解绑，均要求相邻两次 Worker 尝试提交完整证据。缺失的尝试会中断累计，同一尝试重试落库只计一次。部署时先排空旧 Worker，再迁移和启动新版本。升级前未绑定尝试号的在途证据从新一轮开始累计，人工恢复观测时也从新一轮开始。

实例删除、保盘删除和退役在原租约内重试观测落库。保盘删除和退役对同一尝试只记录一轮完整证据。终态或待复核已提交但响应丢失时，用账本中的状态和原因核对原结果，再按原租约确认队列。厂商删除和退役请求仍按既有单次派发规则执行。

DNS 记录创建、修改、启停和删除也在原租约内重试观测落库。删除需要相邻两次完整观测确认记录缺失，同一尝试的数据库重试只计一次。已提交的终态或待复核结果可从账本恢复队列结算，数据库重试复用已取得的厂商证据。

负载均衡后端挂载和权重调整复用已取得的厂商证据，在原租约内重试拓扑、操作终态与事件的原子提交。提交响应丢失时，Worker 核对账本中的状态和原因，再结算队列。

负载均衡实例、监听器和目标组改名也在原租约内重试落库。Worker 分别核对三类改名的终态及原因，复用本轮厂商证据。名称更新、旧盘点失效、终态及事件一并提交。

#### 三云写入派发预算

`cloud-manager migrate` 应用 `0177_operation_dispatch_budgets`。升级并排空旧派发 Worker 后，由部署方在 `cmp_operation_dispatch_budgets` 配置腾讯云、阿里云或华为云的派发间隔。规则按厂商、租户、云账号、地域和平台操作动作匹配。账号规则须指定租户。租户、账号和动作列的空字符串表示全部，地域 `*` 表示全部地域，地域空字符串表示全局操作。初始规则表为空。

同一请求须同时获得所有匹配规则的额度。额度与租约检查、持久化派发记录在同一事务提交，云商调用随后发出。达到上限的任务在积压中显示为延期。若任务已领取但在最终提交点用尽额度，Worker 释放租约并恢复此次领取扣减的尝试次数。已派发的操作可继续只读确认结果。

```sql
INSERT INTO cmp_operation_dispatch_budgets
    (provider,tenant_id,account_id,region,action,min_interval_ms)
VALUES ('tencent-cvm','tenant-id','account-id','ap-guangzhou','start',2000)
ON CONFLICT (provider,tenant_id,account_id,region,action)
DO UPDATE SET min_interval_ms=EXCLUDED.min_interval_ms;
```

`min_interval_ms` 范围为 1 到 3600000，代表同一规则两次新派发记录之间的最小间隔。运维修改间隔时保留已记录的下一次可用时间，删除规则后下次领取使用剩余规则。分离角色时，操作 Worker 需要读取该表及更新 `next_at` 的权限，规则维护由部署角色执行。旧版无法执行该提交点的预算检查，回退前先冻结受预算约束的云端写入。

#### 三云操作读取预算

应用 `0179_operation_read_budgets` 并排空旧 Worker 后，可在 `cmp_operation_read_budgets` 配置共享读取额度。同一读取请求需要同时取得对应厂商、租户、账号、操作地域和动作的所有匹配额度。跨账号或跨地域镜像复制分别使用源端和目标端的作用域。租户、账号和动作的空字符串表示全部，地域 `*` 表示全部，地域空字符串表示全局操作。

```sql
INSERT INTO cmp_operation_read_budgets
    (provider,tenant_id,account_id,region,api_class,action,min_interval_ms)
VALUES ('huawei-ecs','tenant-id','account-id','cn-north-4','observation','start',250)
ON CONFLICT (provider,tenant_id,account_id,region,api_class,action)
DO UPDATE SET min_interval_ms=EXCLUDED.min_interval_ms;
```

`identity` 用于厂商身份校验，`preflight` 用于派发前读取，`observation` 用于派发后的只读对账。已提交派发的发送阶段使用写入派发预算。同一次尝试中，某一类的首个请求额度不足时，Worker 按数据库时间延期并归还此次尝试次数，保留操作状态、派发记录和厂商回执。后续请求在操作执行期限内等待额度。厂商返回的限流仍参与账号冷却。

规则初始为空，间隔范围为 1 到 60000 毫秒。配置多请求操作的间隔时，需为同一次尝试的完整前置读取或只读对账预留容量。分离角色时，操作 Worker 需要读取该表和更新 `next_at` 的权限。自建站点按下一节配置，公有云托管集群的直连 Kubernetes API、手工 CLI 和账单沿用各自的读取路径。

#### 自建 Kubernetes 操作读取预算

应用 `0328_kubernetes_site_operation_read_budgets` 并排空旧 Worker。`cmp_operation_read_budgets` 使用厂商 `kubernetes-site`，可分别为 `scale-workload`、`restart-workload`、`set-node-scheduling` 和 `drain-node` 配置规则。两种 ServiceAccount 的锚点 GET 都计入 `identity`。资源读取按处理阶段计入 `preflight` 或 `observation`，同时从 `cmp_cloud_read_budgets` 取得同一站点的共享 `control-read` 额度。每次准入核对任务租约和账号凭据版本。

登记派发之前及只读对账中，额度无法在本次期限内取得时，操作延期并归还本次尝试次数。派发已登记后，最终核验仍需额度。确认尚未发送写入时，单次变更以 `dispatch_unavailable` 结束，驱逐撤回当前 Pod 的派发登记并进入 `node_drain_dispatch_blocked` 待复核。前序成功步骤保留。原租约失效时，接管 Worker 按账本只读对账。给定时盘点、持续订阅与操作配置共享额度时，应计入节点驱逐的逐 Pod 核验和发出请求前的版本检查。

### 恢复期间冻结云端派发

应用 `0139_operation_observation_worker`、`0211_operation_recovery_fence` 和 `0212_operation_recovery_proofs`。恢复前先隔离旧主库和旧 Worker，停止它们继续发送已持久化的在途请求。恢复后，在接入任何能够派发的 Worker 前，使用连接**恢复库**的部署角色关闭派发。数据库角色负责运维授权，命令不使用项目 API 凭据。

```sh
cloud-manager operation-recovery status
cloud-manager operation-recovery freeze incident-2026/recovered-writer
cloud-manager operation-recovery preview --signature proof.sig < proof.json
cloud-manager operation-recovery thaw 1 incident-2026/recovered-writer incident-2026/approved-readback \
  --signature proof.sig < proof.json
```

`freeze` 使用数据库时间和当前非终态操作的最晚受理时间确定截止点，并增加恢复代次。即使时钟回拨，现有排队项也会纳入本次核对。已有的 `applying` 或 `observing` 操作可继续只读结算。冻结后即使普通 Worker 已领到任务，数据库也会拒绝新的派发记录和 AWS 创建重放。已提交派发的请求仍需通过停机和出站隔离收尾。也可将 Worker 设为 `CLOUD_MANAGER_WORKER_MODE=observe-only`，让进程只领取已派发的操作。

腾讯云、阿里云和华为云的实例创建、启停、重启、变配、保盘删除和退役在提交派发账本后，由适配器在构造请求并检查读取额度后、交给 HTTP 客户端前复核任务租约、当前凭据、审批、放量及恢复冻结。电源纠偏还复核期望状态的版本、资产归属与观测时间。

复核被拒绝且原租约仍有效时，操作以 `dispatch_unavailable` 结案，派发账本保留拦截前的记录。创建释放预留配额，退役释放实例和系统盘的预留，保盘删除保留已登记的云盘计划及原资产记录。启停或变配被拒绝时不登记厂商发送见证。发出过的请求和接管的派发记录仍按只读对账处理，恢复演练继续以旧主库与旧 Worker 的出站隔离为前提。

三云云盘挂载、卸载、新建、扩容和释放也在适配器将写请求交给 HTTP 客户端前复核。被拦截的挂卸盘保留盘点中的原挂载状态，扩容和释放保留盘点中的原容量与资产记录。挂卸盘已发出但结果未知时，沿用实例与云盘的双向只读核对。

适配器发出快照创建、删除、回滚或恢复云盘的写请求前，按已批准的意图复核源快照、源云盘及恢复目标。原租约仍有效时，被拦截的操作以 `dispatch_unavailable` 结案并保留源资产记录。已发送的快照操作按厂商回执或资源证据继续只读核对，证据不足时保留待复核状态。

三云镜像创建、删除和复制在适配器发送写请求前复核。镜像复制使用源账号发送，最后一次复核同时检查两端凭据和配对放量规则，并核对源镜像归属与目标账号所属项目。原租约仍有效时，拦截以 `dispatch_unavailable` 结案，释放创建或复制预留并保留源资产。

三云 VPC 和子网的创建、删除在适配器把写请求交给 HTTP 客户端前复核。复核检查当前授权、凭据、放量规则及已预检的网络意图。原租约仍有效时，被拦截的操作以 `dispatch_unavailable` 结案。删除释放本地预留，并保留目标及父网络资产。已发出的删除请求仍通过连续两次完整的只读观测确认资源缺失。

三云安全组的创建、删除，规则的创建、撤销，以及弹性公网 IP 的分配、绑定、解绑和释放，也在适配器把写请求交给 HTTP 客户端前复核。复核将已预检的意图与当前账本核对，并检查租约、独立审批、凭据、放量规则及恢复冻结。原租约仍有效时，被拦截的操作以 `dispatch_unavailable` 结案。安全组删除预留随结案释放，原安全组、规则和公网 IP 绑定状态保留。已发出的请求继续按厂商回执和只读证据收敛。

三云 DNS 记录的创建、修改、启停和删除，在适配器把写请求交给 HTTP 客户端前复核租约、审批、凭据、放量和恢复冻结，并核对已预检的原记录与目标意图。原租约仍有效时，被拦截的操作以 `dispatch_unavailable` 结案，释放 DNS 区域写入预留并保留已存快照。已发送的请求仍按厂商回执和只读观测收敛。

三云负载均衡实例、监听器、目标组的改名，以及后端挂载、权重调整和解绑，也在适配器把请求交给 HTTP 客户端前复核。挂载与解绑同时核对本次预检得到的绑定标识和账本中的登记。原租约仍有效时，被拦截的操作以 `dispatch_unavailable` 结案，释放变更预留并保留资产和拓扑快照。已发送的操作沿用厂商回执和只读观测，解绑仍需要相邻两次完整证据。

三云数据库和缓存改名在适配器把请求交给 HTTP 客户端前复核租约、授权和已预检的旧名及目标名称。原租约仍有效时，被拦截的操作以 `dispatch_unavailable` 结案，释放改名预留并保留原资产名称。已发送的改名请求按原作用域只读核实厂商实例名称，结案事务同时更新名称、使旧盘点失效并写入终态事件。

三云数据库恢复到新实例时，在交给 HTTP 客户端前复核租约、凭据、审批、放量、恢复冻结及已预检的恢复参数。腾讯云 MySQL 的 dry run 在正式派发登记前执行。原租约仍有效时，被拦截的正式请求以 `dispatch_unavailable` 结案并释放源实例预留。正式请求发出后若结果不明，仍按各厂商要求凭回执或资源证据只读核实。

观察开始前和登记新实例的事务内，Worker 都复核申请绑定的 VPC、子网及适用的安全组，检查项目归属版本、当前凭据、子网关系和待删除状态。结案事务也核对本次读回使用的恢复参数及目标资源回执。若观察前发现漂移，操作以 `observation_unavailable` 进入待复核。若读回后发现漂移，操作以 `database_recovery_requires_evidence` 进入待复核。平台保留源实例预留和已有回执，经独立复核、重新取得与原审批一致的放置证据后，可凭新的证据引用继续只读核实。归属版本发生变化时，先对账原厂商恢复请求和目标实例，再按项目变更流程处置。

腾讯云 SQL Server 恢复到已有实例时，`RestoreInstance` 与 `RollbackInstance` 在请求预算检查后、交给 HTTP 客户端前复核授权。复核覆盖源和目标的作用域及预留、目标项目归属版本和已预检的恢复参数，适用于同地域与跨地域的整库、选库、备份文件及时间点恢复。原租约仍有效时，被拦截的请求以 `dispatch_unavailable` 结案并释放两端预留。发送后结果不明时，继续按回执或目标库证据只读核实。

三云缓存恢复完成厂商预检后，在适配器把实际写请求交给 HTTP 客户端前复核授权、凭据、放量、恢复冻结及已预检的恢复参数。华为云导入使用已有目标时，在同一次复核事务中记录目标已消费。原租约仍有效时，被拦截的请求以 `dispatch_unavailable` 结案，释放源和目标预留，被拦截的华为云目标仍可供新的合规申请使用。已发送的操作继续按回执和资源证据只读确认。

三云数据库和缓存的备份创建，在适配器把请求交给 HTTP 客户端前复核租约、授权、凭据、放量、恢复冻结及已预检的备份意图。原租约仍有效时，被拦截的请求以 `dispatch_unavailable` 结案并释放源资产预留。已发送的请求按已取得的厂商回执或适用的备份证据只读核实，证据不足时进入待复核状态。

对象存储和托管 Kubernetes 的变更也复核操作与账号绑定。需要在适配器内部完成最终检查的操作沿用适配器的发送前回调。

`status` 返回冻结状态、截止点、代次、证据引用，以及截止点前未派发和待对账的数量。`status` 和 `preview` 在同一个只读事务内确认 PostgreSQL 主库角色再读取账本。连接仍处于热备状态的节点时，命令报错退出且不输出报告。恢复库中看似尚未派发的旧任务，可能已在丢失的时间线上产生云端效果。截止点前的待审批项也会保留，审批自动超期不能消除待核对记录。请先按项目账本、独立受理清单、厂商回执和接收端回执逐项核对，再通过原操作的取消或复核流程登记处置。对已核实无云端效果且仍需执行的请求，取消原任务后，以新的幂等键按正常审批流程受理。

`thaw` 必须提交当前代次、原冻结引用和独立审阅人签名的受理清单。命令使用部署端 `CLOUD_MANAGER_RECOVERY_REVIEWER_KEY_FILE` 指定的 Ed25519 公钥，文件内容为 32 字节公钥的十六进制编码。签名为对 `proof.json` 原始字节生成的 64 字节二进制分离签名。公钥由部署方预置，私钥由独立审阅人保管。命令在解冻事务内核对恢复库的待处置数量，以及清单中的操作 ID、作用域、受理时间、终态和已知厂商回执。缺失、冲突或漏列都会阻止解冻。

```json
{
  "version": 2,
  "generation": 1,
  "freeze_evidence_ref": "incident-2026/recovered-writer",
  "evidence_ref": "incident-2026/approved-readback",
  "cutoff_at": "2026-11-28T10:00:00Z",
  "coverage_from": "2026-11-28T08:00:00Z",
  "expected_operations": [
    {
      "operation_id": "OPERATION-ID",
      "tenant": "lab",
      "project": "compute",
      "account": "tencent-lab",
      "region": "ap-guangzhou",
      "resource_kind": "instance",
      "action": "start",
      "accepted_at": "2026-11-28T09:00:00Z",
      "status": "succeeded",
      "provider_request_id": "provider-request-id"
    }
  ]
}
```

`cutoff_at` 沿用 `status` 返回的时间。`coverage_from` 使用独立受理档案确认的最早受影响时间，账本核验包含该时间和截止点。在冻结后处置的截止点前操作也必须列入清单。`accepted_at` 对应原始受理回执的 `created_at`，时间精度最多为微秒。终态可为 `succeeded` 或 `failed`。云端回执未知时省略 `provider_request_id`，已知无回执时可填空字符串。清单上限为 16 MiB 和 50,000 项。只有独立受理档案和恢复库都没有须核对的操作时才使用空数组。接收端回执及厂商效果仍按 [恢复证据验收](../acceptance/release.md#高可用与恢复证据随操作发布核验) 由审阅人核对。

第 2 版清单的每笔操作必须携带 `resource_kind`，预览和实际解冻都将它与恢复库比对。类型不符报告为 `admission_mismatch`。已有第 1 版签名清单仍按原字段核验。使用支持第 2 版的 `cloud-manager` 生成、预览和提交新清单。

从第 3 版起，清单可为每笔操作同时绑定 `asset_id` 和 `volume_id`。预览和实际解冻用同一账本查询核对原资产和云盘，目标差异归入 `admission_mismatch`。受理时尚未分配资产 ID 的创建操作可在 `asset_id` 填空字符串，原来没有云盘的操作在 `volume_id` 填空字符串。挂盘和卸盘须同时给出非空实例和云盘 ID。签名清单启用 `require_archive_resource_binding` 时，每笔操作都须携带这两个字段。

`preview` 使用同一签名和比较规则。在一个只读快照内输出 `counts`、当前页 `findings`、核对时点、清单摘要和 `ready_to_thaw`。每页默认最多 100 条差异，可用 `--limit` 调整至 1–1000 条。设有 `next_after` 时，将其传给 `--after` 并沿用原签名和清单继续读取。每页重新核对恢复库的当前状态。命令成功输出报告即返回零，自动化以 `ready_to_thaw` 判断是否满足当前解冻条件。实际解冻会重新核对账本。

| 状态 | 含义与处置 |
| --- | --- |
| `matched` | 已匹配签名清单，只计入总数。 |
| `missing` | 清单中的受理 ID 在恢复库找不到。继续冻结，使用独立受理记录及 WAL 核实恢复范围。 |
| `pending_readback` | 账本仍处于派发、观测或复核阶段。沿原操作只读查询云端，按支持的动作恢复观测。`provider_receipt_recorded` 仅表示账本是否已有回执。 |
| `undispatched` | 恢复库仍显示未派发或待审批。先检查原时间线及云端证据，再按原任务的取消或复核流程处置。 |
| `admission_mismatch` | ID 存在，但受理时间或作用域不符。报告保留签名清单中的坐标，供核对原受理记录。 |
| `terminal_mismatch`、`receipt_mismatch` | 账本终态或厂商回执与清单不符。核对原操作和独立证据。 |
| `terminal_event_mismatch` | 操作状态与清单相符，但按事件序号取出的最后一条事件缺失、状态不符，或时间早于受理、晚于本次数据库核验。须核对恢复库的事件历史后才能解冻。 |
| `uncovered` | 恢复库中有必须核对的操作，清单尚未列入。补齐原受理和处置证据后重新签名。 |

通过后保存签名原文的 SHA-256、核对数量、数据库登录身份和时间。重复执行同一份已批准清单会返回原结果，改换清单或恢复代次会被拒绝。解除冻结后，截止点及其以前受理的旧任务仍无法首次派发或重放。冻结后新受理的操作可以排队，解冻后按常规规则派发。恢复库缺少原始受理时，保持冻结并核对 WAL 归档或独立受理与厂商证据，待修复后使用完整清单重验。

分离数据库角色时，操作 Worker 须能读取 `cmp_operation_cooldown_blocked_claims`、`cmp_operation_observation_blocked_claims` 和 `cmp_operation_recovery_fence`，并持有后者 `singleton` 列的 `UPDATE` 权限以获取共享行锁。该列只能为 `true`。冻结状态、代次、截止点及审计的写权限留给部署角色。[PostgreSQL 行锁权限](https://www.postgresql.org/docs/17/sql-select.html)

该模式只领取 `applying` 或 `observing` 的操作，使用只读查询确认远端状态，并按原有规则更新本地账本、资产、审计和发件箱。恢复库内仍为 `queued` 的任务保留原状态和尝试次数。AWS 创建的自动重发在该模式下暂停。

KVM 站点代理、事件发布器和独立直连云端的维护命令使用各自入口，恢复期间须分别隔离。演练步骤见 [PostgreSQL 时间点恢复演练](../acceptance/local-recovery.md#postgresql-时间点恢复演练)。

Worker 发送前核对账号写权限、请求人的当前成员代次及实例归属版本，并提交 `applying`。启动、停止、重启和删除各发一次。厂商超时或领取到已进入 `applying` 的任务时，继续只读观测。启动或停止以目标状态确认为准。重启需要独立完成证据。Nova 支持操作详情和 2.51 微版本时，Worker 按厂商请求 ID 轮询完成事件。AWS 重启和缺失可信证据的 Nova 重启进入 `needs_review`。观测耗尽或原授权失效时进入待复核。Worker 在取得任务行锁后和事务提交前使用数据库时钟复查租约。等待任务行锁或操作行锁期间租约到期时，本次账本和回执写入会回滚，由新 Worker 接续。

AWS 和 OpenStack 的 Worker 确认开关机目标状态后，会在同一事务发布资产状态、操作结果和终态事件，并使同作用域的旧盘点领取失效。

`GET {Location}` 返回状态、最近转换时间、可用的厂商请求 ID 及结果原因。生产验证需在已授权的厂商沙箱验收。

#### 腾讯云、阿里云和华为云实例电源操作

三家均通过实例操作 API、CLI 和批量操作受理 `start`、`stop` 和 `reboot`。账号须具备本地写授权。Worker 的私有配置通过 `"allow_instance_power": true` 启用开关机，通过 `"allow_instance_reboot": true` 独立启用重启。云端身份须获得点查和所启用动作的权限。Worker 绑定已核验的账号、地域及项目。含审批的操作在点查后重新核对审批人代次及申请人的当前权限，再记录发送。

关机使用正常关机。腾讯云显式选择 `SOFT` 和 `KEEP_CHARGING`，阿里云显式选择 `ForceStop=false` 和 `KeepCharging`，华为云使用 `SOFT`。平台接收华为云任务 ID 作为厂商回执，统一根据目标实例的实时状态确认操作结果。 [腾讯云启动](https://cloud.tencent.com/document/api/213/15735) · [腾讯云关机](https://cloud.tencent.com/document/api/213/15743) · [阿里云关机](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-stopinstance) · [华为云关机](https://support.huaweicloud.com/api-ecs/ecs_02_0303.html)

开关机发送后断连时，Worker 用只读点查恢复。确认目标状态后，资产状态、操作结果和终态事件同事务提交，并使旧盘点领取失效。

应用 `0253_operation_power_evidence` 后，派发登记、发出后回执结论及只读结案事件会保存写入时的原因和厂商回执是否存在。事件分页和 SSE 通过 `power_evidence.outcome_reason` 和 `power_evidence.provider_receipt_present` 返回这份快照。部署迁移前的事件省略该字段，已有游标仍可继续使用。启用发布核验后应重新采集验收样本。 [签名发布校验](../acceptance/release.md#开关机回执丢失后的只读回查)

重启采用软重启，每项任务只发送一次。腾讯云核对同一实例的最新操作名和操作请求 ID，华为云核对项目内的任务 ID 和任务中的目标实例。阿里云保留请求回执，由独立审批人提供与回执匹配的完成证据并处置。无法确认匹配回执或观测证据的重启进入 `needs_review`。 [腾讯云重启](https://cloud.tencent.com/document/api/213/15742) · [腾讯云实例详情](https://cloud.tencent.com/document/api/213/15728) · [阿里云重启](https://www.alibabacloud.com/help/zh/ecs/developer-reference/api-ecs-2014-05-26-rebootinstance) · [华为云重启](https://support.huaweicloud.com/api-ecs/ecs_02_0302.html) · [华为云任务详情](https://support.huaweicloud.com/api-ecs/ecs_02_0901.html)

华为云批量重启的回读要求原回执对应 `serversAction` 任务。存在子任务时，其类型须为 `serverActions`，且整个任务只允许一个子任务。父子状态和目标证据须一致。类型缺失或不符时保留原任务 ID 并进入待复核，独立审批人可凭新证据续查原任务。该类型只标识批量电源操作，重启关联以原重启请求返回的任务 ID 为准。 [华为云批量重启](https://support.huaweicloud.com/api-ecs/ecs_02_0302.html) · [华为云任务响应结构](https://support.huaweicloud.com/api-ecs/ecs_02_0901.html)

TLS 协议夹具和真实 PostgreSQL 已覆盖发送前撤权、断连后只读恢复、旧盘点隔离、重启证据匹配和人工复核。真实账号沙箱验收保持待验证。

#### 腾讯云、阿里云和华为云实例规格变更

实例盘点和变化历史返回厂商规格 ID，例如腾讯云的 `S5.LARGE8`、阿里云的 `ecs.g6.xlarge` 或华为云的 `c6.xlarge.2`。在项目资产列表中可按规格检索，并为已关机且归属明确的实例提交申请。Worker 私有凭据配置使用 `instance_resize_sizes` 列出允许的目标规格，空列表关闭变更。云端身份须具备实例点查、规格变更及相应任务读取权限。执行前应协调厂商侧的其他操作方，厂商写接口没有提供原规格比较条件。

`POST /v1/tenants/{tenant}/projects/{project}/instances/resize` 需要 `Idempotency-Key` 和实例归属版本 `If-Match`。请求体填写 `account`、`region`、`asset_id`、`current_type` 和 `target_type`。腾讯云还须设置 `accept_auto_start: true`。以下示例是腾讯云请求体和对应 CLI 调用。

```json
{"account":"tencent-prod","region":"ap-guangzhou","asset_id":"ins-example","current_type":"S5.MEDIUM4","target_type":"S5.LARGE8","accept_auto_start":true}
```

```sh
cloud-manager operations resize-instance TENANT PROJECT --idempotency-key REQUEST_KEY --if-match 7 < resize-instance.json
```

| 厂商 | 前置条件和验收证据 |
|---|---|
| 腾讯云 CVM | 使用受支持云硬盘的已停止按小时实例。发送 `ResetInstancesType` 时指定 `ForceStop=false`。厂商变更完成后会启动实例。已知回执时核对同一请求 ID、目标规格和运行状态。回执丢失时拒绝派发前已知的请求 ID，并查询 CloudAudit 核对候选请求的派发标识、账号、地域、实例、规格和事件时间。成功后将厂商请求 ID 写入操作账本。 [调整实例配置](https://cloud.tencent.com/document/product/213/15744) · [查询操作审计日志](https://cloud.tencent.com/document/product/629/54488) |
| 阿里云 ECS | 普通停机模式下的按量非抢占实例。使用同步 `ModifyInstanceSpec`，关闭跨可用区变配，并发送派发前持久登记的 `ClientToken`。回执丢失时，从 ActionTrail 核对同一令牌、账号、地域、实例和规格的成功记录，然后确认实例仍处于普通停机状态且显示目标规格。后续单独启动实例时应用新规格。 [修改实例规格](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-modifyinstancespec) · [ActionTrail 查询事件](https://www.alibabacloud.com/help/en/actiontrail/developer-reference/api-actiontrail-2020-07-06-lookupevents) |
| 华为云 ECS | 已关机、未锁定且无活动任务的按需实例。使用 `ResizePostPaidServer`。回执正文丢失且 HTTP 202 响应头保留唯一 `X-Request-Id` 时，可从 CTS 匹配原请求找回 `job_id`。父任务和存在的子任务均须为 `resizeServer`，目标实例和任务终态须一致。任务成功后再核对已关机、未锁定实例的目标规格。 [变更按需实例规格](https://support.huaweicloud.com/api-ecs/ecs_02_0210.html) · [查询任务](https://support.huaweicloud.com/api-ecs/ecs_02_0901.html) · [CTS 查询事件](https://support.huaweicloud.com/api-cts/cts_api_0311.html) |

申请需独立审批。平台在派发前重新检查权限、归属、原规格、停机、厂商计费条件及当前可变配列表，持久登记后最多派发一次。与同实例其他活动操作及系统盘镜像制作预约互斥。回执丢失时只读检查目标实例，证据不足进入 `needs_review`，独立复核可以重新触发只读核验。确认后同事务写入当前规格、电源状态、差异历史、终态和发件箱，并废弃先前的盘点领取。

升级时应用 `0355_instance_resize_evidence` 和 `0356_instance_resize_audit`，再排空旧的变配 Worker。腾讯云派发前的请求 ID、随机标识和派发时间与派发登记同事务提交。丢失回执后用于续查的云端身份需要 `cloudaudit:DescribeEvents`。查询在实例地域使用候选请求 ID 定位审计事件，受操作读取额度约束。旧任务缺少本次派发标识、审计未到达、无读取权限或证据冲突时，任务保持观测或进入待复核。原生回执仍可直接核对。审计原文、关联标识和会话字段不进入操作响应或发件箱。现场应验证目标地域会在审计中保留客户端标识及写请求字段。 [腾讯云查看实例列表](https://cloud.tencent.com/document/api/213/15728) · [腾讯云操作审计事件字段](https://cloud.tencent.com/document/product/629/56259)

阿里云须同时应用 `0357_instance_resize_alibaba_token`。丢失回执后由拥有 `actiontrail:LookupEvents` 的云端身份在实例地域续查。每轮按服务、实例和派发时段查询，最多读取四页，受操作读取额度约束。出现重复匹配、无效游标或扫描未完成时保留待复核。旧任务仍可使用已登记的同步回执。现场需验证目标地域的 ActionTrail 会保留未遮盖的 `ClientToken` 和成功响应的请求 ID。 [ActionTrail 查询权限与分页合同](https://www.alibabacloud.com/help/en/actiontrail/developer-reference/api-actiontrail-2020-07-06-lookupevents)

华为云须应用 `0358_instance_resize_huawei_trace` 并排空旧变配 Worker。续查身份需具备 `cts:trace:list`。平台使用同项目、同地域的系统追踪器按 ECS 实例、变配事件和时间窗口查询，每轮最多四页。平台从响应头采集的请求 ID 存在私有派发账本，CTS 审计原文与会话字段留在厂商侧。响应头也丢失或原回执与审计均不足时进入待复核。真实账号需核对各启用地域的响应头、CTS `request_id` 对应关系及事件中的任务 ID。 [华为云支持审计的 ECS 动作](https://support.huaweicloud.com/usermanual-ecs/ecs_03_1101.html) · [CTS 查询权限与分页合同](https://support.huaweicloud.com/api-cts/cts_api_0311.html)

##### 查询可变配规格

控制台打开规格申请时，控制器按当前停机实例查询厂商支持的目标规格。控制器和派发 Worker 的对应私有配置需设置相同的 `instance_resize_sizes`，两类角色都需具备规格查询权限。腾讯云读取同可用区可售规格，阿里云读取同可用区可用且无需调整系统盘的规格，华为云按 ECS 实例分页查询兼容规格。返回值与各进程配置的目标规格取交集。 [腾讯云查询实例可调整配置](https://cloud.tencent.com/document/product/213/60294) · [阿里云查询可变配资源](https://help.aliyun.com/en/ecs/developer-reference/api-ecs-2014-05-26-describeresourcesmodification) · [华为云查询支持的变更规格](https://support.huaweicloud.com/api-ecs/ecs_02_0402.html)

使用 `POST /v1/tenants/{tenant}/projects/{project}/instances/resize-options?account=…&region=…&asset_id=…` 请求采集，使用同地址的 `GET` 读取本地结果。接口返回 `pending`、`ready` 或 `unavailable`，结果含当前规格、归属版本及候选规格。就绪结果含可用区、观测时间和有效期。两种方法均要求项目操作者角色和当前实例归属。控制器在发送厂商请求前和发布结果前分别核对作用域，凭据变更会使旧结果失效。

```sh
cloud-manager operations refresh-instance-resize-options TENANT PROJECT --account ACCOUNT --region REGION --asset-id ID
cloud-manager operations resize-instance-options TENANT PROJECT --account ACCOUNT --region REGION --asset-id ID
```

同一实例的进行中查询与两分钟内的有效结果可重复使用。候选规格反映查询时的状态。审批后派发前会再次查询厂商，目标规格不再出现在厂商候选列表中时会阻止写入。

### 操作事件与 Webhook 投递

项目成员可通过 `GET {Location}/events?after=0&limit=50` 查询该操作的状态记录。响应包含 `events`、`next_after` 和 `has_more`。首次查询可省略 `after`，后续通读或轮询复用 `next_after`。序号用十进制字符串编码，页大小为 1 至 100。

需确认跨页连续性时，同时传入上一页末条事件的 `after` 和 `after_fingerprint`。指纹取自该事件的 `cursor_fingerprint`。也可用 `operations events TENANT PROJECT OPERATION --after SEQUENCE --after-fingerprint SHA256`。验证成功的响应含 `verified_after_fingerprint`。历史回退或该序号对应的事件改变时返回 409。

为项目登记接收端后，`succeeded`、`failed` 和 `needs_review` 会与操作状态、审计和资产变更同事务写入发件箱。Webhook 正文为 UTF-8 JSON，包含 `schema_version`、`id`、`sequence`、`type`、`tenant`、`project`、`operation_id`、`action`、`status`、`occurred_at`，以及适用的 `asset_id`、`volume_id` 和 `reason`。新事件附带 `resource_kind`。事件类型示例包括 `instance.operation.succeeded`、`network.operation.succeeded`、`subnet.operation.succeeded` 和 `security-group.operation.succeeded`。接收端按 `sequence` 核对同一操作的事件顺序，按 `id` 去重。

应用 `0140_operation_effect_id` 后，新生成的 `succeeded` 和 `failed` 事件在签名正文中包含 `effect_id`，格式为 `cmp-op-final-v1:<operation_id>`。恢复时，同一操作的终态可生成新的投递 `id`，其 `effect_id` 保持一致。接收端在验签及校验项目后，按来源环境、租户、项目和 `effect_id` 建立唯一约束，在登记处理结果的同一事务应用业务变更。相同效果标识的状态、动作或资源归属发生冲突时应拒绝并进入对账。

历史终态事件可从已验签正文中的 `operation_id` 按相同格式计算效果标识。重复投递原记录时继续校验 `id` 对应的原正文。可重复出现的 `needs_review` 和独立的工单、告警事件继续按各自的事件合同处理。恢复点前已持久化的操作可以使用此标识去重，恢复点后丢失操作记录的请求仍需用下游账本和厂商证据核对。

将接收端列表写入权限为 `0600` 或更严格的私有 JSON 文件，并令 `CLOUD_MANAGER_EVENT_PROFILES` 指向它。每个接收端使用独立的随机签名密钥，长度至少 32 字节。URL 使用 HTTPS，认证走 HMAC。

```json
[
  {
    "id": "project-a-audit",
    "tenant": "tenant-id",
    "project": "project-a",
    "endpoint": "https://audit.example.com/events",
    "secret": "<从密钥管理注入至少 32 字节的独立随机密钥>"
  }
]
```

```sh
go run ./cmd/cloud-manager event-register project-a-audit
go run ./cmd/cloud-manager event-publisher
go run ./cmd/cloud-manager event-failures project-a-audit
go run ./cmd/cloud-manager event-retry project-a-audit EVENT_ID
go run ./cmd/cloud-manager event-disable project-a-audit
```

接收端 ID 持久绑定租户、项目和 URL。登记后自动接收新事件。暂停后停止新增投递和领取，已领取的事件仍可能发送并完成。以原配置登记可继续处理积压。更换目的地使用新 ID。轮换签名密钥时停止旧发布进程，更新接收端和发布配置后重启。

运行 `cloud-manager migrate` 后，可用以下命令补回晚登记或暂停期间漏掉的成功、失败终态。窗口按账本事件时间计算，包含 `--from` 并排除 `--until`，时间精度最多为微秒，终点须已到达。命令只补当前启用且绑定一致的接收端。

```sh
cloud-manager event-backfill-terminal project-a-audit \
  --from 2026-11-28T08:00:00Z --until 2026-11-28T09:00:00Z --limit 100
```

每批默认 100 条，上限 500 条。输出 `queued` 为本批新增投递数。重复运行会跳过已有投递，保留其当前状态。同一终态已有其他接收端的投递时，复用原投递 ID 和正文字节。首次补入时沿用实时投递的正文格式及稳定 `effect_id`。命令只写发件箱，由现有发布器签名发送。若同窗有并发补入或迟提交的事件，等相关事务结束后用同一窗口复跑，再以接收端回执对账确认结果。

`0234_event_delivery_lanes` 为新补入的终态保存投递分类，`0235_event_delivery_lane_index` 在线建立领取索引。`event-publisher` 默认给实时投递和终态回补各分配两个发送槽。需要独立控制副本数时，可分别运行 `event-publisher live` 和 `event-publisher backfill`。历史接收端的慢响应和重试只占用回补槽位。未带分类的旧积压归入实时投递，新补投记录在失败、退避及人工重投期间保留原分类。

`0236_event_receiver_turns` 在 PostgreSQL 中为每个接收端、每类投递保存轮转顺序和租约。同一类里，可领取且最久未获发送机会的接收端优先领取，同一接收端在多副本之间最多持有一个有效租约。单个慢接收端只占用这一类的一个槽，另一个槽可继续发送其他接收端的事件。30 秒租约到期后可以接管，旧租约无法结算投递或释放新租约。先迁移，再滚动升级发布器。所有发布器升级且旧发布器的在途租约结算或到期后，跨副本接收端限额生效。

发布器使用至少一次投递。同一事件的 ID 和正文字节在重试时保持一致。接收端按 `X-Webhook-Timestamp` 与原始正文验证 `X-Webhook-Signature`，签名为 `v1=` 加 HMAC-SHA256 的十六进制编码，签名输入为 `timestamp.body`。接收端应限制时间戳偏差、校验签名正文中的项目，并在去重记录和业务效果持久提交后返回 2xx。`X-Webhook-Delivery` 等于正文 `id`。

连接异常、408、429 和 5xx 进入退避重试。发布器遵守最长 10 分钟的 `Retry-After`，每轮最多尝试 10 次。重定向和其他拒绝转入失败记录。`event-failures` 展示最近 100 条失败的原因及可用的 HTTP 状态。人工重投保留同一事件 ID。发布器按租约并发领取，过期租约无法确认投递。数据库保留事件及每个目的地的最新投递状态。

发布器启动时校验接收端绑定。运行期间，短暂数据库断连、只读切换和可重试事务错误会触发带抖动的退避，单次领取最多等待 5 秒，两次领取重试之间最多等待 5 秒。进入退避的发送槽在首次失败和恢复时记录所属投递类别。接收端已响应时，发布器最多花 5 秒用原租约重试数据库结算。超过该窗口而结算未提交时，发布器可在租约到期后用同一投递 ID 接管。绑定、权限、结构等持久错误仍会退出进程。

#### 独立归档受理回执

运行 `cloud-manager migrate` 后，在项目接收端配置中设 `"include_admissions": true` 并执行 `event-register`。之后新操作的首次受理与 `operation.admission.accepted` 的发件箱记录在同一事务提交。首次状态可以是 `queued` 或 `awaiting_approval`。同键重试和审批后转队沿用首次受理。一笔待审批操作可同时生成工单和受理回执。将配置改回 `false` 再登记会停止新增回执，已入队记录继续投递。

签名 JSON 使用 `schema_version: 1`，包含投递 `id`、事件 `sequence`、`type`、`occurred_at`、数据库受理时间 `accepted_at`、`operation_id`、`tenant`、`project`、`account`、`region`、`action`、`resource_kind` 和首次 `status`。`admission_id` 固定为 `cmp-op-admission-v1:<operation_id>`。正文省略幂等键、主体凭据、原始请求及厂商回执。

需要独立留存受理目标时，先升级接收端以及导出和核验归档的 CLI，再对发送端执行 `cloud-manager migrate` 应用 `0240_operation_admission_targets`。在已启用受理回执的项目接收端配置中设置 `"admission_schema_version": 2` 并执行 `event-register`。之后新受理事件包含 `asset_id` 和 `volume_id`，两字段均明确给出，受理时尚无对应资源则为空字符串。挂盘和卸盘均须携带实例和云盘 ID。两个版本共用同一事件主题、HMAC 格式和受理标识，发布器按发件箱中已保存的正文字节投递。新接收端支持同时归档两个版本。新登记的目的地默认选择版本 1。已登记的目的地省略此项时使用上次选择的版本。重新登记版本 1 可让后续受理采用原格式。

接收端应使用与云管恢复相互独立的存储。验证原始正文签名，并核对接收端、租户和项目后，按来源环境、租户、项目及 `admission_id` 去重，持久保存投递 ID 和正文摘要，然后返回 2xx。生成恢复清单时，用已归档的受理身份和 `accepted_at` 建立预期操作集合，分别从只读观测、终态回执或批准的处置记录核对预期终态。

`202` 表示云管已提交受理。配置操作备库核验时，操作 API 还会从备库核对受理记录。外部归档在接收端提交后可作为单独的时间点恢复证据。故障窗口包含尚未投递的记录时，继续使用独立的客户端受理记录和下游证据核对覆盖范围。首次登记只覆盖后续受理。

#### 部署受理归档接收端

使用 `CLOUD_MANAGER_ADMISSION_ARCHIVE_DATABASE_URL` 或 `CLOUD_MANAGER_ADMISSION_ARCHIVE_DATABASE_URL_FILE` 连接独立故障域的 PostgreSQL。部署或升级时，先用迁移角色执行 `admission-archive migrate`，再用服务角色运行接收进程。PostgreSQL 需要启用 `fsync`。服务角色需要对 `cmp_archived_admissions` 和 `cmp_archived_admission_confirmations` 的 `SELECT`、`INSERT` 权限，对确认表 `confirmed_at` 列的 `UPDATE` 权限，以及对迁移账本的 `SELECT` 权限。启用严格模式时，还须授予确认表 `standby_verified_at` 列的 `UPDATE` 权限。导出、清单草稿和核对用只读角色，该角色仅需读取归档表及确认表。

将以下配置保存在权限为 `0600` 或更严格的 JSON 文件中，并将 `CLOUD_MANAGER_ADMISSION_ARCHIVE_PROFILE` 指向该文件。各项目的 `sink` 与对应发布端配置的 `id` 一致，`secret` 使用该接收端的独立签名密钥。同一云管环境的项目绑定使用同一个 `source`，不同环境使用不同的 `source`。直连使用 TLS。由受信任的反向代理终止 TLS 时，接收进程可以监听回环地址。

```json
{
  "listen": "127.0.0.1:8098",
  "certificate_file": "/etc/cloud-manager/receiver.crt",
  "private_key_file": "/etc/cloud-manager/receiver.key",
  "require_synchronous_standby": true,
  "bindings": [
    {
      "source": "production-region-a",
      "sink": "project-a-audit",
      "tenant": "tenant-id",
      "project": "project-a",
      "secret": "<与对应发布端一致的签名密钥>"
    }
  ]
}
```

```sh
cloud-manager admission-archive migrate
cloud-manager admission-archive serve
cloud-manager admission-archive export production-region-a \
  2026-11-29T00:00:00Z 2026-11-29T01:00:00Z > admissions.json
```

接收路径为 `POST /events`。归档事务同步提交后，接收端另起事务记录确认时间。两个事务的 `synchronous_commit` 至少为 `on`，保留已配置的 `remote_apply`。同一来源的原样重投保留正文、写入时间和已生成的确认，并经过归档事务的同步提交。如果归档事务收到 PostgreSQL 警告，例如数据库取消同步等待，接收端返回 503，发布端可按原投递身份重试。投递身份或正文冲突返回 409。通过校验的同范围其他事件返回 204，独立终态归档由相应接收端维护。`/readyz` 检查迁移、写权限和 PostgreSQL 持久化设置，`/healthz` 检查进程。

多节点归档部署用 `synchronous_standby_names` 配置同步备库，以便确认等待备库刷盘。连接串可使用高可用写入端点，或列出候选节点并设置 `target_session_attrs=read-write`。隔离旧主后提升备库，并重建同步组。

启用 `require_synchronous_standby` 时，再通过 `CLOUD_MANAGER_ADMISSION_ARCHIVE_STANDBY_DATABASE_URL` 或 `CLOUD_MANAGER_ADMISSION_ARCHIVE_STANDBY_DATABASE_URL_FILE` 连接独立故障域的物理备库。备库角色对两张归档表只需 `SELECT` 权限。可在读写连接串和备库连接串中列出相同候选节点。备库连接只接受 PostgreSQL 恢复中的节点，并要求启用 `fsync`。在发布验收窗口开始前，为全部归档接收实例启用同一保护策略。

严格模式使用 `remote_apply`。每笔新回执先从备库核对原始正文、摘要和受理时间，再记录确认时间。首次投递和重投都须从备库读回相同确认，且首次核验时间 `standby_verified_at` 已同步提交，才返回 204。同步组为空、提交期间配置重载或备库尚未读到相同回执时返回 503，发布端可按原投递身份重试。缺少同步组或备库连接不可读时 `/readyz` 返回 503。备库可读但落后时，每笔投递仍按实际读回结果决定。省略开关时沿用现有单节点和多节点提交规则。上线前在目标故障域运行[受理归档库切换与重投演练](../acceptance/local-recovery.md#受理归档库切换与重投)。[PostgreSQL 同步复制](https://www.postgresql.org/docs/17/warm-standby.html#SYNCHRONOUS-REPLICATION)

`export` 按 `source` 和 `accepted_at` 读取已落库的回执，包含两个时间端点。时间参数采用微秒精度的 RFC 3339 格式。单次导出最多 50,000 笔，超出时缩小窗口。导出时重新核对原始正文和摘要。`received_at` 是首次写入时间，`confirmed_at` 是归档事务完成 WAL 刷盘后取得的时间上界。历史回执和未完成确认的回执可能缺少 `confirmed_at`。原样重投可为它们生成当时的新确认。归档中的 `status` 是首次受理状态。恢复清单中的 `expected_operations[].status` 由审阅人使用后续证据填写，之后按恢复流程签名。

`standby_verified_at` 记录首次从备库读回相同确认之后的时间。迁移保留历史确认，原样重投可补记实际核验时间。后续重投保留首次核验时间。

#### 用归档生成恢复清单草稿

`admission-archive proof SOURCE` 使用归档库的只读凭据。从恢复库的 `operation-recovery status` 取冻结代次、引用和截止点，并从下游回执或已审阅的处置记录取终态。审阅输入使用第 1 版格式。操作的租户、项目、账号、地域、资源类型、动作和原受理时间均取自归档。常规审阅纳入版本 2 受理事件时生成第 3 版清单草稿，保留原资产和云盘。全为版本 1 受理事件时生成第 2 版清单。审阅输入启用 `require_archive_resource_binding` 时，一笔旧事件即可阻止生成草稿。[回查补证](#回查客户端未收到的受理回执)使用第 4 版清单。

```json
{
  "version": 1,
  "generation": 1,
  "freeze_evidence_ref": "incident-2026/recovered-writer",
  "evidence_ref": "incident-2026/approved-readback",
  "coverage_from": "2026-11-28T08:00:00Z",
  "cutoff_at": "2026-11-28T10:00:00Z",
  "outcomes": [
    {
      "operation_id": "OPERATION-ID",
      "tenant": "lab",
      "project": "compute",
      "status": "succeeded",
      "provider_request_id": "provider-request-id"
    }
  ]
}
```

```sh
cloud-manager admission-archive proof production-region-a < review.json > proof.json
```

命令核对覆盖窗口内的所有回执，包含两个时间端点。审阅输入显式列出的更早操作也会纳入，例如冻结后才结算的历史操作。清单中缺少归档记录、缺少终态、重复 ID、越过截止点或租户项目不一致时，命令失败并且不写出草稿。先保留独立归档和原审阅材料，再由独立审阅人核对覆盖范围、签署 `proof.json` 并执行 [恢复预览](#恢复期间冻结云端派发)。未送达归档的受理须凭其他独立证据按同一格式审核。

审阅输入可在 `client_reports` 数组中嵌入 `operations measure-admission` 生成的报告对象，每个项目可提供独立报告。对于这些报告中在截止点前确认的每笔操作，草稿生成器要求同项目的审阅结果和已完成持久确认的版本 2 归档，并逐笔核对 `receipt_sha256`。归档可以在故障后补齐。客户端结果不确定、报告中断、同一操作重复或证据不一致都会阻止输出。生成的第 3 版草稿在 `client_report_sha256` 中按字典序记录嵌入报告原始 JSON 字节的摘要，供独立审阅人与签名一起留存。未提供报告时继续沿用归档审阅流程。核验仅覆盖所提供报告观测到的请求。

#### 核对故障时点的受理归档覆盖

保留独立客户端运行 `operations measure-admission` 生成的报告，用实际事故或演练故障时点作为截止时间。客户端、云管源库、归档库和故障时点记录方应使用同步时钟。归档核对使用归档库的只读凭据。

```sh
cloud-manager admission-archive audit production-region-a 2026-11-29T01:00:00Z \
  < admission.json > archive-audit.json
```

报告将截止时点前客户端确认受理的操作按 ID 核对，分别统计按时确认、迟到、缺少持久化确认、缺失，以及作用域或受理时间冲突。批量提交按操作计数。截止时点后才收到的 202 单独统计。截止前已发出但结果不明、回执无效或重复的请求单独列为不确定。报告附客户端文件及原负载清单的 SHA-256。

客户端报告含 `receipt_sha256` 且对应版本 2 归档按时确认时，命令重算摘要。匹配计入 `client_receipts_matched`。实例、云盘、受理时间或作用域有差异时，报告 `archive_client_receipt_mismatch`，并以非零退出。旧报告或版本 1 归档仍可核对覆盖时间。若创建操作归档时尚无资产 ID，而客户端在重放时已读到新 ID，独立审计会报告摘要差异。恢复发布门禁可结合恢复终态核对该 ID。

至少确认一笔操作、截止时点前确认的每笔受理均有同时点或更早的 `confirmed_at`、没有不确定请求且客户端采集未中断时，命令返回成功。覆盖不足时仍输出报告并返回非零。迟到重投或补齐确认后，原事故时点的覆盖结果继续失败。该报告对应独立客户端实际观测的请求范围。归档库自身的跨节点接管和故障域隔离仍按部署环境验证。解冻继续使用签名清单、恢复库和云端只读证据核验。

发布策略可启用 `admission_coverage`。`operations verify-release` 从签名证据的负载清单、客户端报告和归档导出重新计算覆盖，并与已批准的终态集合和恢复账本比对。`admission_coverage.require_api_standby_receipt=true` 要求故障前的受理响应有操作库备库核验标记，并带有批准的 API 构建版本。`admission_coverage.require_standby_verification=true` 要求每笔计入覆盖的归档回执有不晚于故障截止点的 `standby_verified_at`。两个选项可以同时启用。[发布验收流程](../acceptance/release.md#高可用与恢复证据随操作发布核验)

#### 回查客户端未收到的受理回执

使用原服务主体的凭据，把原负载清单和 `measure-admission` 输出交给只读对账命令。使用原 API 地址，将该地址指向恢复后的主库 API。可用 `--api-revision COMMIT` 核对成功读回响应的构建版本。

```sh
cloud-manager operations reconcile-admission lab compute --workload admission-workload.json \
  < admission.json > admission-reconciliation.json
```

命令先核对清单摘要、租户项目、采集窗口和样本位置，再对 `unknown` 或 `invalid_receipt` 的请求按原键回查。单项操作同时核对操作详情的 ID、受理时间和清单目标。批次须读到同一批次中按原顺序排列的全部成员。报告按样本顺序标注 `committed_visible`、`not_visible`、`read_unverified` 或 `receipt_mismatch`，发现重复回执或重复操作身份时保留待核查状态。任何待核查项均返回非零。报告包含原清单及客户端文件的摘要，省略请求正文、幂等键和凭据。

`committed_visible` 表示恢复库中可见同键且与清单目标匹配的已提交记录。`not_visible` 仅表示这次回查未读到记录。命令只发送 GET、保留原客户端报告和归档审计判定。故障前客户端是否收到 202、归档是否按时确认及解冻条件继续按独立证据核验。

需要把回查结果纳入待签恢复清单时，在原审阅 JSON 中增加 `reconciliations`。每项三个字符串分别保存负载清单、客户端报告和回查报告的原始 UTF-8 文本，保留原换行以便重新计算文件摘要。同一客户端报告放在 `client_reports` 或 `reconciliations` 中使用一次。

```sh
jq --rawfile workload admission-workload.json --rawfile client admission.json \
  --rawfile result admission-reconciliation.json \
  '.reconciliations = [{workload: $workload, client_report: $client, reconciliation: $result}]' \
  review.json > reconciled-review.json
cloud-manager admission-archive proof production-region-a < reconciled-review.json > proof.json
```

截止点前的未确认请求须有匹配的主库回查，且原操作在截止点前已受理。每笔须有已持久确认的版本 2 独立归档，同项目的人工终态审阅，以及与原计划一致的操作和目标。批次按原成员顺序逐项核对。晚于截止点完成的归档可供恢复审阅，按时归档率仍由独立审计计算。缺少归档、查无记录、重复身份、原采集中断或终态缺失时无法生成草稿。

草稿采用第 4 版，在 `admission_reconciliation_sha256` 记录回查报告的原始文件摘要。回查报告同时绑定原负载清单和原客户端报告。归档时尚未分配资源、回查时已记录资源 ID 的操作，会把该 ID 纳入恢复账本核验。用支持第 4 版清单的 CLI 生成、预览和提交，并交由独立审阅人签署。恢复解冻仍须通过账本终态和原有冻结代次核验。

#### 恢复时核对接收方回执

隔离旧发布器并保持恢复库的云端写入冻结时，可用接收系统已验签、已提交的终态回执核对恢复库。命令使用 `CLOUD_MANAGER_DATABASE_URL` 和 `CLOUD_MANAGER_EVENT_PROFILES` 中已绑定的接收端。对账在同一个只读事务内确认 PostgreSQL 主库角色再获取账本快照。连接到热备节点时，命令报错退出且不输出报告。

```sh
cloud-manager event-reconcile project-a-audit < receipts.json
```

清单是一个 UTF-8 JSON 对象，包含 `sink`、`tenant`、`project` 和 `receipts`。所有层级都拒绝重复字段，只有大小写不同的字段也视为重复。每个回执提供 `delivery_id`、`operation_id`、`effect_id`、`body_sha256`、`type`、`action` 和 `account`。有值时同时提供 `region`、`asset_id` 和 `volume_id`。从接收端保存的原正文计算小写十六进制 SHA-256，`delivery_id` 取正文的 `id`。历史终态可以按上文规则补算 `effect_id`。每批最多 1,000 条且 JSON 最大 1 MiB。

| 报告状态 | 含义 |
|---|---|
| `matched` | 恢复库保留同一投递，正文摘要和操作终态一致。 |
| `regenerated` | 操作终态和资源一致，恢复库记录了新的投递 ID。提供原发生时间时，该时间须介于操作受理与恢复库对应终态之间，含两个端点。 |
| `source_unsettled` | 接收方已有终态回执，恢复库中的操作仍待派发、观测或复核。 |
| `source_missing` | 当前项目缺少回执对应的操作记录。 |
| `outbox_missing` | 操作终态一致，当前接收端缺少本地投递记录。 |
| `conflict` | 操作、资源、终态、回执发生时间或相同投递 ID 的正文摘要不一致。 |
| `receiver_missing` | 声明窗口内，本地账本有终态，接收端清单缺少对应业务效果。 |

应用 `0141_operation_terminal_event_time` 后，可在清单增加 `coverage` 对象，声明接收端完整导出的 `from` 和 `until`。两者均为 RFC 3339 时间，包含起点并排除终点。每条回执同时携带签名正文里的 `occurred_at`，清单窗口按该时间导出，终点须在数据库观测时间之前或与之相等。相同投递的时间也参与一致性核对。接收端在该窗内没有终态回执时使用 `"receipts": []`。

带覆盖窗口时，命令读取当前项目的终态账本，再匹配该接收端的发件箱。对账按 `effect_id` 识别重新生成的投递。报告在清单结果后按事件发生时间和序号列出缺少回执的记录，并区分本地已投递、失败、已领取、待投递及从未入队的 `not_enqueued`。若缺失超过 1,000 条，命令返回错误，需缩小窗口后复跑。

可在带 `coverage` 的清单中增加 `expected_effects`，纳入从故障前受理记录及独立核对结果留存的操作。例如 `"expected_effects": [{"operation_id": "op-123", "status": "succeeded"}]`。最多 1,000 项，操作 ID 须唯一，状态为 `succeeded` 或 `failed`。每项须有窗口内的接收端回执，且恢复库确认同一效果和预期终态。报告的 `expected_effects` 逐项给出 `verified`、`receipt_missing`、`receipt_unverified` 或 `status_mismatch`。只要有一项未核实，命令便以非零状态退出，即使两边都已丢失该操作。

报告记录来源数据库的观测时间。找到同一操作的本地投递时，`source_occurred_at` 给出该投递在本地账本中的事件时间。所检查的记录全部一致时退出成功，有差异会先输出报告再以非零状态退出。省略覆盖窗口可以仅核对一批已知回执。恢复放行仍须核实接收端导出范围和厂商实际资源状态。

### 处置待复核操作

`POST {Location}/resolution` 由同项目的独立审批人调用。提交 `decision`（`succeeded` 或 `failed`）、`evidence_ref` 和可用的 `provider_request_id`。厂商请求 ID 已记录时，提交值必须一致。证据字段填写可供人工核查的引用，服务记录审批人的判断和引用。

处置仅接受 `needs_review` 状态。原申请人即使后来取得审批权限，也不能处置自己的操作。同一审批人的完全相同请求可重放。处置结果、证据和审计事件同事务保存。完成后释放实例活动操作限制和项目配额。

Nova 重启回执需同时匹配项目、实例、动作和请求 ID。只有带完成时间的 `compute_reboot_instance` 事件可确认成功或失败。观测只读，过期或证据不足时转人工复核。[Nova 操作详情协议](https://docs.openstack.org/api-ref/compute/#show-server-action-details)

### 发送前审批

运维可在 `cmp_instance_approval_rules` 中为项目指定需要审批的实例动作。示例在某项目要求停止实例前取得批准。

```sql
INSERT INTO cmp_instance_approval_rules (tenant_id, project_id, action)
VALUES ('tenant-id', 'project-id', 'stop');
```

命中规则的操作以 `awaiting_approval` 受理，保留实例互斥与项目配额。独立审批人通过 `POST {Location}/approval` 提交 `{"decision":"approve"}` 或 `{"decision":"reject"}`。批准重新校验申请人的权限以及账号、成员和资源归属版本，并在同一事务保存决定、审计和队列任务。拒绝结束操作并释放配额。同一审批人可重放相同决定。原申请人即使角色变成审批人，也不能批准自己的申请。
