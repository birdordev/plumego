# 外部工单与 CMDB 同步

[返回云管文档目录](../../README.md)

## 外部变更工单

应用 `0101_change_tickets` 和 `0102_change_ticket_events`，升级 API、Worker 和事件发布器后再启用项目策略。为工单桥接器分配项目内仅有 `viewer` 角色的独立服务主体。桥接器持有该主体的服务凭据，用于向平台报告外部工单结果。

项目管理员可在控制台的「工单策略」页发布、修改或停用规则，也可调用 `/v1/tenants/{tenant}/projects/{project}/governance/ticket-policy`。首版使用 POST，后续使用 PUT 并携带当前强 `If-Match`。GET 可选 `revision` 读历史版本。策略的 `actions` 使用操作记录中的动作名，例如 `start`、`create` 和 `scale-workload`。单独的 `*` 覆盖全部操作，更新为 `{"actions":[]}` 停用新操作的工单要求，历史操作始终使用受理时固定的策略。

```sh
printf '%s\n' '{"actions":["start","scale-workload"],"verifier":"itsm-bridge"}' \
  | go run ./cmd/cloud-manager governance ticket-policy-create TENANT PROJECT
go run ./cmd/cloud-manager governance ticket-policy-get TENANT PROJECT
go run ./cmd/cloud-manager governance ticket-get TENANT PROJECT OPERATION
```

在项目 Webhook 接收端 JSON 配置中设置 `"include_change_tickets": true`，重新执行 `event-register` 后自动接收后续新申请的签名事件 `change.ticket.requested`。桥接器使用 `operation_id` 关联外部工单，按事件 `id` 去重，并校验签名、时间戳及正文的租户和项目。事件包含动作、资源类型、账号、地域、固定策略版本及可用的资源 ID。投递使用现有事务发件箱、退避、失败查询和人工重投。

应用 `0209_change_ticket_request_payload` 后，可为晚登记的接收端补发尚待审批、未超期且尚未绑定外部工单的申请。命令使用 `CLOUD_MANAGER_EVENT_PROFILES` 中的接收端绑定，每批默认 100 条，上限 500 条。输出的 `queued` 是本批新增的投递数。重复运行会跳过该接收端已有的投递，投递失败可用 `event-retry` 恢复。如果同一申请已经排给其他接收端，补发沿用原事件 ID 和签名正文。桥接器在建立外部工单前按项目和 `operation_id` 核对已有工单。

```sh
cloud-manager event-backfill-tickets SINK --limit 100
```

分离数据库角色时，执行补发的管理角色需要锁定项目接收端和待审批操作，读取操作事件、工单绑定和审批期限，并有发件箱的读和插入权限。并发补发跳过正在处理的操作，可在同期管理事务结束后重复执行。

外部系统核验工单后，桥接器以指定服务主体向 `POST /v1/tenants/{tenant}/projects/{project}/governance/change-tickets/{operation}` 登记结果。也可运行 `go run ./cmd/cloud-manager governance ticket-record TENANT PROJECT OPERATION < evidence.json`。正文包含不透明的 `ticket_id`、递增的十进制字符串 `source_revision`，以及 `decision`。有效的 `approved` 必须携带 24 小时内的 RFC 3339 `valid_until`，`revoked` 省略该字段。同一项目的工单 ID 只绑定一次操作。当前回执完全相同的重放返回已有状态，旧版本、同版本变更及更换工单 ID 返回 409。

项目成员可用 GET 查询固定策略版本、最新证据和当前有效性。操作详情在外部批准有效后开放「批准」，独立审批人可在等待期间拒绝申请。外部批准失效时尝试平台批准返回 409，错误详情的 `reason` 为 `change_ticket_required`。Worker 在首次发送及 AWS 创建同键重放前复核有效期、最新回执和核验主体代次。批准撤回或失效后，已发送的请求继续只读对账，仍未发送的排队操作以 `dispatch_unavailable` 终结。恢复核验主体的权限后需要新的回执版本才能重新满足闸门。

工单策略发布和工单回执与项目审计同事务提交。可用 `category=change_ticket` 筛选审计。企业特定工单系统的工作流映射、凭据轮换和生产投递由目标环境验收。

应用 `0208_change_ticket_dispatch_receipts` 后，首次派发与 AWS 创建同键重放会在同一事务固定各自采用的外部回执版本和核验时间。工单详情 API、`governance ticket-get` 和控制台展示这些记录及相应回执的有效期。后续的核验或撤回保留原派发记录。历史操作仅展示实际捕获的证据。分离数据库角色时，派发 Worker 需能插入 `cmp_change_ticket_dispatch_receipts`，查询工单的 API 角色需有该表的读取权限。这些记录用于核对平台的派发授权，厂商实际受理仍查阅操作回执和后续观测。

### 运行参考工单桥接进程

`cloud-manager ticket-bridge` 独立运行，每个实例绑定一个租户、项目和事件接收端，由 `CLOUD_MANAGER_TICKET_BRIDGE_PROFILE` 读取权限为 `0600` 的 JSON 配置。设置 `platform_url`、工单策略指定核验人的 `platform_token`、外部适配器的 `itsm_url` 和 `itsm_token`。两个上游都使用 HTTPS。配置还需要 `tenant`、`project`、`sink_id`、`request_secret`、`decision_secret` 和 `listen`。两个签名密钥须独立且各至少 32 字节。可在 TLS 入口后监听 `127.0.0.1:8091`，或配置 `certificate_file` 和 `private_key_file` 直接提供 TLS。

将项目接收端指向桥接器的 `POST /events`，其签名密钥应与 `request_secret` 一致。桥接器校验原始正文、签名、五分钟时间窗及接收端和项目。对 `change.ticket.requested` 再向云管核对操作状态和固定策略。其他已验签的同项目事件返回 204，不触发建单。健康检查使用 `GET /healthz`。

外部适配器实现以下两种方法，路径相对于 `itsm_url` 为 `/tenants/{tenant}/projects/{project}/change-tickets/{operation}`。

- `PUT` 使用租户、项目和操作 ID 作为持久化唯一键，原子建立或返回同一工单。请求正文包含 `tenant`、`project`、`operation_id`、十进制字符串 `policy_revision`、`action`、`resource_kind`、`account`、`region` 和可用的 `asset_id`。同一键的内容冲突返回 409。
- `GET` 读取该键的最新权威状态。两个方法成功均返回 HTTP 200 和 `{"data":{...}}`，内含租户、项目、操作 ID、策略版本、`ticket_id`、`decision` 和十进制字符串 `source_revision`。未决定时使用 `pending` 和 `"0"`，`approved` 带 `valid_until`，`revoked` 省略有效期。

外部决策变更时，适配器向 `POST /decisions` 发送 `tenant`、`project`、`operation_id` 和 `ticket_id`。使用 `decision_secret` 计算 `X-Webhook-Signature: v1=<hex>`，算法为 HMAC-SHA256，输入为 Unix 秒的 `X-Webhook-Timestamp`、一个点和原始正文。通知触发回读权威状态，再经云管现有回执 API 提交。重试保持同一工单键，并重新签发时间戳。桥接器返回 204 确认成功或已过时的同一工单通知，临时上游失败返回 503。适配器需要持久化回调重试，并在目标 ITSM 上验证建单去重和版本映射。

## CMDB 资产同步

CMDB 同步使用来源 API 的项目快照和独立 PostgreSQL 镜像。准备具有目标项目 `viewer` 权限的服务主体，将 `CLOUD_MANAGER_API_URL` 设为来源 API 的 HTTPS 地址，通过 `CLOUD_MANAGER_API_TOKEN` 提供服务凭据，并用 `CLOUD_MANAGER_CMDB_DATABASE_URL` 指向镜像库。

```sh
go run ./cmd/cloud-manager cmdb-migrate
go run ./cmd/cloud-manager cmdb-sync TENANT PROJECT
go run ./cmd/cloud-manager cmdb-status TENANT PROJECT
```

`cmdb-sync` 可以作为调度器中的单次任务运行。每次从 `GET /v1/tenants/{tenant}/projects/{project}/governance/cmdb-snapshot` 读取当前项目的完整清单。接口只接受服务凭据，每个 API 副本最多同时处理两个不同租户的快照请求，读取预算为 25 秒。同一租户的 CMDB 与大批量 CSV 共享数据库读取名额，适用于连接同一 PostgreSQL 主库并使用同一数据库模式的 API 副本。繁忙时返回 429 和 `Retry-After`。CLI 单次运行的预算为 45 秒。 [快照生成和下载名额](../inventory/project-assets.md#大批量资产导出)

响应媒体类型为 `application/x-ndjson`。首行 `manifest` 含租户、项目、`schema_version=1` 和数据库快照时间。之后每行 `asset` 含资产稳定坐标、厂商、名称、状态、归属版本及项目可见的拓扑边。凭据、网络地址和原始标签留在来源系统。末行 `complete` 含资产条数和此前所有行原始字节的 SHA-256，哈希包含每行的换行符。单次快照上限为 25 万条资产、256 MiB，每行上限为 256 KiB。服务在写末行前于同一新快照复核服务凭据、成员代次和租户资产可见范围。读取期间提交的账号变更、共享撤销或资产归属调整会使该轮快照缺少末行，接收端保留上次发布。其他租户的变更不影响该轮。升级来源库时先应用迁移 `0199_cmdb_visibility_revision`。

镜像以来源 URL、租户、项目隔离，资产以账号、地域、类型和资产 ID 去重。接收端校验边界、条数和哈希，再在同一事务中更新变化行、移除已不可见或确认移除的行，并保存发布回执。`missing_candidate` 继续在镜像中保留。截断、校验失败、超时、来源授权失败和发布事务失败时，最近一次已发布数据仍可用。旧领取代次或早于当前发布的来源快照无法覆盖已有版本。

可以先预览待移除的镜像资产。预览校验完整来源快照，报告当前发布代次、移除总数、最多 50 条资产坐标样本及覆盖全部待移除坐标的 `removal_fingerprint`，不领取发布代次。自动同步可用 `--max-removals` 限制本次允许的移除数，`0` 表示只允许新增和更新。需要核对已审核的移除集合时，把预览中的指纹传给 `--approve-removals`。

```sh
cloud-manager cmdb-preview TENANT PROJECT > removal-preview.json
cloud-manager cmdb-sync TENANT PROJECT --max-removals 0
cloud-manager cmdb-sync TENANT PROJECT --approve-removals "$CMDB_APPROVED_REMOVALS"
```

指纹绑定来源 URL、租户、项目和镜像发布代次，也绑定待移除的具体坐标。重新拉取快照时，仅采集时间变化仍可命中已有批准；镜像换代或同数量的移除对象被替换则须重新预览。同步锁定镜像后复核门槛，拒绝时保留已有资产和发布回执。保护选项可单独使用或叠加。

消费端从 `cmp_cmdb_assets` 按 `source_url`、`tenant_id` 和 `project_id` 读取 JSONB 资产投影，也可以读取 `cmdb-status` 返回的发布代次、来源时间、变更和移除数。镜像库由接收端管理，消费进程应使用与其来源、租户和项目范围对应的数据库授权。更换来源 URL 建立新的镜像范围，现有镜像可继续追溯。

### 按发布代次读取 CMDB 变更

镜像库执行 `cmdb-migrate` 后，可在每次同步时指定 `--retain-change-generations`，范围为 1 至 32。镜像资产、变更记录、发布回执和过期清理在同一事务完成。保留数量按实际记录过变更的发布代次计算，空变更发布也占一个代次。旧版或未启用保留的发布没有变更记录。

```sh
cloud-manager cmdb-sync TENANT PROJECT --retain-change-generations 12
cloud-manager cmdb-changes TENANT PROJECT LAST_APPLIED_GENERATION --limit 50
cloud-manager cmdb-changes TENANT PROJECT LAST_APPLIED_GENERATION --after-change LAST_SEQUENCE
```

每页只读取检查点之后最近一个已提交的发布。新增和更新使用 `upsert`，附带该代次的资产投影；移除使用 `remove`，只带资产坐标。分页时保持 `LAST_APPLIED_GENERATION`，将返回的 `next_after_change` 作为下一页的 `LAST_SEQUENCE`。消费者完成整批变更后才把 `publication.generation` 保存为新检查点。没有下一批时返回空列表和省略的 `publication`。读取命令直接访问镜像库，来源 URL 仍用于选择镜像范围。

首次建立基线或遇到断档时，可从当前镜像导出完整资产。导出在同一只读快照中读取发布代次、回执和资产。输出是 NDJSON，`manifest.mirror` 带来源 URL、发布代次和来源快照摘要。末行 `complete` 对本次导出的原始字节进行完整性校验。

```sh
cloud-manager cmdb-export TENANT PROJECT > baseline.ndjson
cloud-manager cmdb-verify-export TENANT PROJECT baseline.ndjson
```

离线校验使用 `CLOUD_MANAGER_API_URL` 核对来源，并检查租户、项目、唯一资产坐标、记录数和摘要，无需连接数据库。完整应用通过校验的基线后，使用 `manifest.mirror.generation` 作为 `cmdb-changes` 的起始检查点。尚无任何发布的镜像可从代次 `0` 开始。下一批记录已过期或从未捕获时，消费端须放弃尚未完整应用的那一批并重建基线。镜像中的历史发布回执仍可用。

### PostgreSQL 消费端

将 `CLOUD_MANAGER_CMDB_CONSUMER_DATABASE_URL` 指向独立消费库。从受信的镜像库导出全量基线，再加载到消费库。恢复命令在写入前校验来源 URL、租户、项目、资产坐标、记录数和文件摘要。镜像的来源标识继续使用 `CLOUD_MANAGER_API_URL`。首次加载可信基线可在离线环境执行。

```sh
cloud-manager cmdb-consumer-migrate
cloud-manager cmdb-export TENANT PROJECT > baseline.ndjson
cloud-manager cmdb-consumer-restore TENANT PROJECT baseline.ndjson
cloud-manager cmdb-consumer-status TENANT PROJECT
cloud-manager cmdb-consume TENANT PROJECT
```

`cmdb-consume` 使用 `CLOUD_MANAGER_CMDB_DATABASE_URL` 指定镜像库。消费进程只需要读取镜像的 `cmp_cmdb_reconciliations` 和 `cmp_cmdb_asset_changes`。每次调用在镜像的单个只读快照中读取下一份已提交发布的所有页，在消费库的单个事务中应用整批变更并推进检查点。空批次也推进代次，追平时返回 `advanced: false`。同一来源、租户和项目的并发任务按检查点串行，可从调度器重复调用。每次调用最多消费一份发布，预算为 45 秒。

应用前核对镜像中的前一代次摘要、捕获时间和资产数。镜像在发布事务中按变更序号生成 SHA-256 摘要，覆盖变更动作、资产坐标和 JSON 投影。消费端读完所有页后核对摘要和条数，再核对实际新增更新数、移除数及应用后的总资产数。核对失败时保留消费库原数据和检查点。

升级时先在镜像库运行 `cmdb-migrate`，再启用新版发布与消费命令。增量批次已过期、未记录或由旧版发布且缺少变更摘要时，消费命令按断档处理。重新从当前镜像导出最新基线并执行 `cmdb-consumer-restore` 后，可继续消费后续带摘要的发布。

已有检查点的恢复要求通过 `CLOUD_MANAGER_CMDB_DATABASE_URL` 连接当前镜像。恢复在同一个只读快照中核对检查点对应的历史回执、最新回执及完整资产摘要。镜像角色需对 `cmp_cmdb_mirrors`、`cmp_cmdb_reconciliations` 和 `cmp_cmdb_assets` 有读取权限。同代次且资产一致的恢复会沿用已有检查点。旧镜像继续发布后产生的基线，即使代次更高、捕获时间更新，也会在历史或资产校验时被拒绝。

业务读取方可按 `source_url`、`tenant_id` 和 `project_id` 查询 `cmp_cmdb_consumer_assets` 的 JSONB 资产投影。从 `cmp_cmdb_consumer_checkpoints` 同时读取检查点时，使用同一个 `REPEATABLE READ` 只读事务。消费命令和基线恢复使用消费库写权限，业务读取方使用对应作用域的只读权限。

### 镜像从备份恢复后的消费重建

当恢复的镜像缺少消费库当前检查点对应的回执，或同代次回执不同，先隔离原镜像的发布任务，并暂停该项目的增量消费。将 `CLOUD_MANAGER_CMDB_DATABASE_URL` 指向恢复后的镜像。从当前来源重新完成一次全量同步，其捕获时间须晚于消费库检查点。运行消费库迁移并导出恢复镜像当前基线。

```sh
cloud-manager cmdb-consumer-migrate
cloud-manager cmdb-sync TENANT PROJECT --retain-change-generations 12
cloud-manager cmdb-export TENANT PROJECT > recovery.ndjson
cloud-manager cmdb-consumer-rebase TENANT PROJECT recovery.ndjson
cloud-manager cmdb-consumer-rebase TENANT PROJECT recovery.ndjson --approve FINGERPRINT
cloud-manager cmdb-consume TENANT PROJECT
```

预览返回原检查点、候选基线的代次和摘要、预计移除数与 `fingerprint`。核对后将该指纹传给 `--approve`。预览和执行均从在线镜像的同一只读快照核对最新回执与全量资产内容。若镜像换代或消费检查点变化，请重新导出或预览。资产替换、检查点更新和 `cmp_cmdb_consumer_rebases` 恢复凭据在同一事务提交。提交结果丢失时，用 `cmdb-consumer-status` 核对新检查点及恢复凭据后再续读。消费库角色需能向恢复凭据表插入记录，镜像读取角色需能读取 `cmp_cmdb_mirrors`、`cmp_cmdb_reconciliations` 和 `cmp_cmdb_assets`。普通保留窗口断档继续使用 `cmdb-consumer-restore`。
