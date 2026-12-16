# 项目操作、审计、服务目录和告警

[返回云管文档目录](../../README.md)

## 项目操作中心

`GET /v1/tenants/{tenant}/projects/{project}/operations` 查询该项目收到的实例、网络、子网和安全组操作。具备项目查看权限的成员可查询历史，包括云账号后续停用后仍保留的操作。每次请求都会复核服务凭据和项目权限。

- `account`、`region`、`kind`、`action` 和 `status` 支持精确筛选，可组合使用。
- `status` 可取 `awaiting_approval`、`queued`、`applying`、`observing`、`succeeded`、`failed` 或 `needs_review`。
- 列表按创建时间和操作 ID 倒序返回，`limit` 默认为 50，范围为 1 至 100。用返回的 `next` 作为下一页的 `cursor`，保留相同项目和筛选条件。
- 每页读取当前状态。新受理的操作从列表首部获取，按状态翻页期间仍可能有任务变更状态。
- `GET /operations/{operation}` 返回详情，`GET /operations/{operation}/events` 按序返回状态事件。这两条路径仍需带上相同的租户和项目前缀。

申请人或项目管理员可撤回仍待审批或已排队的操作。详情中的 `can_cancel_before_dispatch` 为 `true` 时，控制台显示撤回按钮。API 为 `POST /v1/tenants/{tenant}/projects/{project}/operations/{operation}/cancellation`，正文为 `{}`。

撤回原子结束待派发任务、释放活动额度和资源预约，并记录实际撤回人。返回 `status=failed` 和 `outcome_reason=canceled_before_dispatch`，重复撤回返回原回执。任何已记录派发或已进入结果观测的操作返回 409，继续沿用原任务跟踪结果。Webhook 的终态事件携带相同的 `reason`。

```sh
cloud-manager operations cancel TENANT PROJECT OPERATION
```

项目管理员可在「项目操作额度」设置 `approval_timeout_seconds`。填 `0` 使用不限时策略，或填入 60 至 604800 秒。通过 CLI 更新时，将该字段随额度 JSON 提交给 `operations set-budget --if-match REVISION`。省略该字段会沿用当前设置。新设置作用于之后受理的申请，详情通过 `approval_expires_at` 展示各申请自己的截止时间。

过期后提交审批返回 409。告警控制器每轮最多处理该项目的 50 条过期申请，释放额度和预约，并记录 `approval_expired` 审计结果及终态事件。截止前已通过审批的操作沿用正常派发流程。部署先运行 `cloud-manager migrate` 应用 `0195_operation_approval_deadlines`，再升级 API 和 `alert-controller`。

项目审批人在操作记录可切换「待我审批」，也可调用 `GET /v1/tenants/{tenant}/projects/{project}/operations?review=pending` 或 `cloud-manager operations list TENANT PROJECT --review pending`。有截止时间的申请优先按截止时间由近到远排列，其后是按受理时间由早到晚排列的不限时申请。列表排除自己的申请和数据库时间已到期的申请。续页游标绑定审批人、项目及筛选条件。该模式保留账号、地域、资源种类与动作筛选，并独立于状态和队列异常筛选。审批提交仍以当时的授权、资源版本和截止时间为准。

CLI 从 `CLOUD_MANAGER_API_URL` 读取 API 基址，接受 HTTPS 或数字回环地址的 HTTP。通过环境变量 `CLOUD_MANAGER_API_TOKEN` 注入服务凭据。命令将响应的 `data` 输出为一行 JSON，可交给脚本处理。

```sh
export CLOUD_MANAGER_API_URL=http://127.0.0.1:8096
go run ./cmd/cloud-manager operations list tenant-id project-id --status needs_review --limit 20
go run ./cmd/cloud-manager operations get tenant-id project-id operation-id
go run ./cmd/cloud-manager operations events tenant-id project-id operation-id --after 0 --limit 50
```

列表命令也接受 `--account`、`--region`、`--kind`、`--action` 和 `--cursor`。事件命令用结果中的 `next_after` 续读。

### 批量审批

项目审批人可在「待我审批」选中 1 至 25 条实例操作，核对每条操作及目标后统一通过或拒绝。支持启动、停止、重启、删除实例，以及挂载和卸载云盘。API 接收 `POST /v1/tenants/{tenant}/projects/{project}/operation-approval-batches`，每项的 `observed_at` 传入列表返回的 `updated_at`，首次尚未更新的操作传入 `created_at`。

服务在同一事务中复查每项版本、审批资格、截止时间及适用的工单和放量约束。任一项失败则整批回滚，逐项失败的响应包含从零开始的 `index`。版本过期返回 412，截止时间已过返回 409。审批记录、通过后产生的队列任务和批量回执一并提交。

`Idempotency-Key` 绑定租户、项目和审批人。以同一个键提交相同的审批决定和操作清单会返回原回执，改变决定或清单返回 409。响应丢失时可在控制台用原键查询，也可用相同请求头访问上述路径的 `/by-idempotency-key`。查询需要当前项目审批权限并从主库读取。回执按提交顺序保存审批提交时的状态，当前执行进度见各操作详情。

```sh
cloud-manager operations review-batch TENANT PROJECT --idempotency-key REVIEW_KEY < review.json
cloud-manager operations get-review-batch-receipt TENANT PROJECT --idempotency-key REVIEW_KEY
```

```json
{
  "decision": "approve",
  "items": [{"id": "operation-id", "observed_at": "2026-12-03T06:00:00Z"}]
}
```

部署前运行 `cloud-manager migrate` 应用 `0311_operation_approval_batches`。

配置 `CLOUD_MANAGER_OPERATION_STANDBY_DATABASE_URL`（或对应的 `_FILE`）时，提交和查询都要等物理备库核对相同的项目、审批人、幂等键、请求指纹及完整回执后才返回 200。备库故障、重放落后或记录不一致时，两条接口均返回 503。此时主库可能已提交决定或开始执行已批准的操作。使用原幂等键再次查询，或按原清单重试提交，以取回同一回执。备库只读账号需对 `cmp_operation_approval_batches` 有 `SELECT` 权限。

### 项目操作配额

运行 `migrate` 应用 `0173_operation_budget` 后，项目成员可在操作记录中打开「查看项目配额」，或请求 `GET /v1/tenants/{tenant}/projects/{project}/operation-budget`。响应从同一数据库快照返回活跃操作数、受管实例预留数和各自上限。未配置时两项上限均为 100，已有账本数值在升级时保留。

项目管理员使用同一路径的 `PUT` 整体更新两项限额，并在 `If-Match` 中传入当前策略 ETag。活跃操作上限为 1 到 10000，受管实例预留上限为 0 到 100000。活跃操作包含待审批、排队、执行、观测和待复核。实例占用来自尚未释放的创建预留。调低限额后，既有操作与预留继续保留。后续新增请求超过限额时返回 429，符合原幂等键及请求指纹的重试仍可读取原回执。并发修改时版本过期返回 412，原值重复保存沿用当前版本。实际修改与审计事件在同一事务提交。

```sh
cloud-manager operations budget TENANT PROJECT
cloud-manager operations set-budget TENANT PROJECT --if-match 1 < limits.json
cloud-manager audit list TENANT PROJECT --category operation_budget
```

```json
{"max_active": 60, "max_managed_instances": 200}
```

### 操作事件实时续读

项目操作详情的「实时跟踪」从当前时间线的最后一条事件继续读取。先加载完已有分页，再开启跟踪。收到成功或失败事件、关闭详情或切换项目时结束跟踪。收到新事件后，可用「读取最新详情」刷新操作及关联审批信息。

项目 API 提供 `GET /v1/tenants/{tenant}/projects/{project}/operations/{operation}/events/stream`。首次连接用 `after` 指定已读取序号，重连可发送 `Last-Event-ID`，它优先于查询参数。每个 `operation` 事件携带十进制字符串序号、状态和记录时间。`id` 对应相同序号。JSON 事件分页继续使用原路径。

操作详情、JSON 事件页和实时续读使用 PostgreSQL 主库。连接到热备时，详情、事件页和新建续读请求返回 503，等待主库可用后再读。

单次流最多持续 8 秒、最多返回 100 条事件。每一页的授权校验、查询和事件写入共用从查询开始计算的两秒期限。及时发送完毕时，服务在该期限到达后重新授权和查询。客户端读取受阻、剩余事件超过发送期限时，服务结束当前事件流。下次请求重新鉴权，并可从最后一条完整接收的事件继续。连接可写且复查检测到撤权时，服务发送 `access-revoked` 并结束事件流。

每个 API 进程最多同时处理 32 条流，满载时返回 503。同一租户在每个进程最多持有 8 条已授权实时流，跨项目共用。超过租户上限时返回 429 和 `Retry-After: 2`。HEAD 不占用租户实时流名额。反向代理需及时转发 `text/event-stream`，以免缓冲延迟。

控制台遇到断线、429 或 503 时自动续读。重连携带最后一条完整接收的事件序号，跳过重复事件，未收齐的事件留到下一次连接。默认每 2 秒重试，服务端提供 `Retry-After` 时在 2 至 60 秒范围内调整。收到 401、403 或 `access-revoked` 时停止跟踪。主动停止或离开操作详情会中止连接和等待中的重试。

CLI 和控制台发送 `Prefer: operation-terminal-status`。如果续读序号正好等于最后一条事件，并且该事件与操作账本均为同一终态，API 返回 204，`Operation-Status` 给出 `succeeded` 或 `failed`。客户端直接停止。CLI 按该终态返回退出码，且不会重复输出已经读过的事件。较早的游标仍会收到尚未读取的事件。

使用该偏好时，如果请求游标超过操作当前可见的最后事件，API 返回 409，`Operation-Event-Last-Sequence` 给出该操作在当前快照中的最后序号。没有事件时为 `0`。CLI 返回非零并报告两个序号。控制台停止跟踪，并提供重新读取详情的入口。恢复后先核对已保存的事件与当前账本，再决定从哪个游标继续。

事件分页和 SSE 都提供 `cursor_fingerprint`。用 `Operation-Event-Cursor-Fingerprint` 原样发送对应当前有效续读序号的 64 位小写十六进制指纹，并同时发送上述偏好。API 在同一授权快照中核对该事件，验证成功的 200 和 204 都带 `Operation-Event-Cursor-Verified: true`。即使恢复后新序号已经追上旧游标，原事件缺失或内容不同也会返回 409，并带 `Operation-Event-Cursor-Conflict: diverged`。带指纹的 CLI 和控制台会拒绝缺少验证确认的成功响应。仅有历史序号的客户端可继续按序号续读。

CLI 使用同一项目事件流，可从最近保存的序号继续。

```sh
cloud-manager operations watch TENANT PROJECT OPERATION --after 0 --timeout 10m
```

命令按序逐条输出 NDJSON，每行包含 `sequence`、`status`、`recorded_at` 和当前服务提供的 `cursor_fingerprint`。序号保持十进制字符串。断连或暂时不可用时每 2 秒重连，使用最后完整写出的一条的序号和可用指纹，跳过重复事件。收到 `succeeded` 后成功退出。收到 `failed` 时先输出终态再返回非零。收到撤权、认证失败或无效协议响应时停止跟踪。总超时默认 10 分钟，可用 `--timeout` 调整，也可用 Ctrl+C 中断。重新启动进程时，`--after` 填下游已保存的最后序号，并用 `--after-fingerprint` 提供同一条事件的指纹以核对连续性。

### 操作积压

项目成员可在操作中心打开「查看操作积压」，或调用 `GET /v1/tenants/{tenant}/projects/{project}/operation-backlog`。报告以数据库观测时间 `as_of` 为准，在同一只读快照返回项目汇总 `summary` 和厂商分组 `providers`，支持 `account`、`region` 精确筛选。控制台沿用已提交的账号和地域，统计范围涵盖所有非终态操作。

| 状态 | 计入条件 |
| --- | --- |
| 待审批、待复核 | 以操作账本状态计入，保留在各自队列之外的阶段 |
| 可领取 | 已到可领取时间且任务未超期。`earliest_ready_at` 提供最早就绪时间 |
| 延迟执行 | 下次可领取时间在未来。`next_deferred_at` 提供最早的下次到期时间 |
| 已有租约 | 当前租约仍有效，Worker 正持有该任务 |
| 可接管 | 租约已到期且任务可重新领取。`earliest_recovery_at` 提供最早可接管时间 |
| 队列异常 | 活动操作缺少对应任务，或其队列记录已超期、进入死信或已结束 |

“可领取”反映数据库队列的就绪状态。放量策略、账号模式和授权在实际派发前照常复核。CLI 可输出相同快照，按同一项目连续采样时使用 `as_of` 与最早就绪或接管时间计算等待时长。

```sh
go run ./cmd/cloud-manager operations backlog tenant-id project-id --account account-id --region region-id
```

应用 `0153_operation_queue_findings` 后，项目成员可在操作中心使用「队列问题」筛选。`GET /v1/tenants/{tenant}/projects/{project}/operations` 的 `queue_issue` 接受 `anomaly` 或 `overdue_recovery`，可与原有操作筛选组合。每项匹配结果都带 `queue_issue_reason`。异常原因包括 `missing_task`、`expired_task`、`dead_letter` 和 `finished_task`。`lease_recovery_overdue` 表示任务达到可接管条件至少两分钟。查询保留创建时间倒序和游标翻页，每页反映该次查询的队列状态。

```sh
cloud-manager operations list tenant-id project-id --account account-id --queue-issue anomaly
```

#### 修复异常队列并恢复只读观测

先执行 `migrate` 应用 `0154_operation_observation_queue_repair` 和 `0155_power_observation_authority`，升级 API 与操作 Worker。独立审批人可从受影响操作的详情提交证据引用，或向 `POST /v1/tenants/{tenant}/projects/{project}/operations/{operation}/retry-observation` 发送 `{"evidence_ref":"incident/queue-42","repair_queue":true}`。

修复仅适用于处于 `applying`、`observing` 且队列缺失、超期、死信或已结束的受支持操作。支持原有只读续查动作，以及实例开机、关机和重启。资源级证据条件和授权检查继续适用。未派发操作、仍可正常领取的任务和持有有效租约的任务会被拒绝。

审批、修复队列和操作转入 `observing` 同事务提交。平台保留原操作 ID、厂商回执、幂等记录及资源占用。原队列记录存在时沿用已有尝试计数，也保留仍可读取的尝试日志。续查沿用原动作的观测预算并只读取厂商状态。使用同一审批人和证据引用重试返回当前状态，改变请求中的修复选项会产生冲突。

```sh
cloud-manager operations retry-observation tenant-id project-id OPERATION --evidence-ref incident/queue-42 --repair-queue
```

开机和关机的续查由本次独立审批授权。在账号写入冻结或原申请人撤权后，Worker 仍可核对已记录派发的操作。实例须保持原归属。跨账号代次续查时，派发至审批之间的审计必须连续，且每次变更均为本项目的写入开关。腾讯云、华为云和支持作业回执查询的 OpenStack 也可凭原厂商回执续查重启。阿里云与 AWS 重启沿用人工核验。

Worker 在查询厂商状态前和提交结果前复核绑定的审批代次、账号代次和原实例归属。复核遇到撤权或换代时转为待复核。新的独立审批人可凭新证据再次申请。任务已由 Worker 正常确认结束时，直接使用 `retry-observation --evidence-ref REF` 即可恢复只读观测。回退到旧 Worker 前先排空新授权的观测任务。

### 操作阶段时延

`GET /v1/tenants/{tenant}/projects/{project}/operation-latency` 按操作受理时间选择 `[from, until)`，以同一数据库快照的 `as_of` 返回项目汇总及厂商分组。`from` 和 `until` 必填，使用带时区、至多微秒精度的 RFC 3339。每个窗口至多 31 天和 10,000 条操作。可用 `account`、`region`、`action` 收窄范围。窗口超出操作上限时返回 422。

`scope` 回显已授权的租户、项目及生效的账号、地域和动作筛选，供自动化核对证据归属。时延统计使用 PostgreSQL 主库，连接到热备时返回 503。

- `enqueue_to_first_lease` 从队列任务创建到首次成功领取。迁移 `0150_operation_first_lease` 随领取事务写入时间，重新领取沿用首次值，历史数据中缺少领取时间的记录省略耗时样本。
- `dispatch_to_observed_success` 从首次持久化派发标记 `applying` 到平台记录自动确认成功，包含发送、轮询和结算时间。人工结案、经过待复核阶段或缺少有效事件的操作只计入相应结果数量。
- 每段提供样本数和整毫秒的最近秩 p50、p95 及最大值。无样本时只返回 `samples: 0`。用 `accepted`、`enqueued` 和各结果数量核对样本覆盖。

```sh
go run ./cmd/cloud-manager operations latency tenant-id project-id \
  --from 2026-11-28T08:00:00Z --until 2026-11-28T08:15:00Z --action start
```

`cloud-manager operations verify-latency TENANT PROJECT < acceptance.json` 使用只读 API 核对批准清单。每项包含预期厂商、精确筛选和各自门槛。输出带清单 SHA-256 的报告，每项失败都使进程返回非零状态。清单及计算口径见[目标环境操作时延验收](../acceptance/release.md#目标环境操作时延验收)。

`cloud-manager operations verify-release TENANT PROJECT --policy FILE --artifacts DIR --signature FILE < evidence.json` 核对批准范围、独立签名、原始归档摘要及项目操作账本。签名证据包含每项的厂商 API 版本、负载档案、结果和回退记录。策略可按用例固定厂商 API 版本，门禁拒绝版本错配、原始结果复用及同一厂商账号和地域的重复回执。策略启用 `require_api_revision` 后，CLI 对每次账本读取检查 API 构建版本。再启用 `require_worker_revision` 可核对首次派发及 AWS 创建重放的 Worker 构建提交。报告按批准用例输出，全部通过时返回零。[目标环境操作发布证据](../acceptance/release.md#目标环境操作发布证据)

发布策略启用 `recovery` 后，同一命令分别检查恢复点滞后、API 恢复和云端对账耗时，并将旧主隔离至解冻的时间线与在线操作事件以及独立预期回执清单核对。两条代表操作的回执还须匹配在线动作、资源和事件时间。任何超限、缺失或错序都会导致恢复验收失败。[高可用与恢复证据](../acceptance/release.md#高可用与恢复证据随操作发布核验)

### CLI 变更与审批

下列子命令沿用相同的 API 连接和 JSON 输出。所有命令的前两个位置参数均为租户和项目。

| 子命令 | 参数与结果 |
| --- | --- |
| `preview-delete` | 传入 `--account`、`--region`、`--asset-id`，查询保护状态、已知卷关联和资源版本 |
| `submit` | 传入 `--idempotency-key`、实例当前 `--if-match`，从标准输入读取实例动作 JSON |
| `create-instance` | 传入 `--idempotency-key`，从标准输入读取实例创建 JSON |
| `create-snapshot` | 传入 `--idempotency-key` 和源卷归属版本 `--if-match`，从标准输入读取快照 JSON |
| `create-image` | 传入 `--idempotency-key` 和源实例归属版本 `--if-match`，从标准输入读取账号、地域、实例 ID 和镜像名称 |
| `copy-image` | 传入 `--idempotency-key` 和源镜像归属版本 `--if-match`，从标准输入读取源与目标坐标和镜像名称 |
| `delete-image` | 传入 `--idempotency-key` 和镜像归属版本 `--if-match`，从标准输入读取账号、地域与镜像 ID |
| `delete-snapshot` | 传入 `--idempotency-key` 和源卷归属版本 `--if-match`，从标准输入读取快照和源卷标识 |
| `restore-snapshot` | 传入 `--idempotency-key` 和源卷归属版本 `--if-match`，从标准输入读取快照来源与新盘规格 |
| `rollback-snapshot` | 传入 `--idempotency-key` 和源卷归属版本 `--if-match`，从标准输入读取快照、原卷和覆盖确认 |
| `create-network` | 传入 `--idempotency-key`，从标准输入读取网络、子网或安全组 JSON。创建子网或 AWS、阿里云安全组还需父网络的 `--if-match` |
| `delete-network` | 传入 `--idempotency-key` 和资产归属版本 `--if-match`，从标准输入读取 VPC、子网或安全组删除 JSON |
| `approve` | 传入操作 ID 及 `--decision approve` 或 `--decision reject` |
| `resolve` | 传入操作 ID、`--decision succeeded` 或 `--decision failed`、`--evidence-ref`。若原操作记录了厂商请求 ID，还需相同的 `--provider-request-id` |
| `retry-observation` | 提交操作 ID 和 `--evidence-ref`，申请继续只读核实。已派发且存在队列异常时使用 `--repair-queue` |

```sh
go run ./cmd/cloud-manager operations preview-delete tenant-id project-id --account account-id --region us-east-1 --asset-id i-01234567
go run ./cmd/cloud-manager operations submit tenant-id project-id --idempotency-key change-2026-001 --if-match 2 < request.json
go run ./cmd/cloud-manager operations approve tenant-id project-id operation-id --decision approve
```

`--if-match` 接受数字版本，CLI 会将其转换为带引号的强版本头。创建与实例操作受理后返回操作 ID 和当前状态，进度通过 `get` 和 `events` 查询。标准输入最多 4096 字节。提交后连接中断时，使用原幂等键和原请求重试可取得同一收据。审批和处置使用独立审批人的服务凭据，对应接口位于 `/operations/{operation}` 下的 `/approval`、`/resolution` 和 `/retry-observation`。

### 批量实例操作

`POST /v1/tenants/{tenant}/projects/{project}/operation-batches/preview` 在同一项目快照中预览 1 至 25 项实例动作。支持启动、停止、重启、删除、挂卷和卸卷。每项提供 `account`、`region`、`asset_id`、`action` 和当前的 `ownership_revision`。卷动作沿用单项请求的卷版本、设备及卸载确认要求。一个实例或卷在同一批次中只能出现一次。

预览按输入顺序返回从零开始的 `index`、可读取的当前版本、审批要求及 `reason`。原因包括 `ready`、`stale`、`volume_stale`、`protected`、`busy`、`unavailable`、`unsupported_parameters` 和 `rollout_blocked`。`rollout_blocked` 表示当前云账号的放量规则未开放该地域和动作，也包含规则为空时的账号冻结。只有每项就绪且 `remaining` 配额能容纳全批时，`can_submit` 为真。预览不会预留配额或创建操作。

向 `POST /v1/tenants/{tenant}/projects/{project}/operation-batches` 发送相同的 JSON，并附上单个 `Idempotency-Key`。服务重新核对当前授权、版本、保护、冲突、配额和放量规则。整批接纳或整批回滚，HTTP 202 返回批次 ID、按输入顺序排列的操作及 `Location`。错误定位到具体输入时会附带 `details.index`。同一主体使用原键和原请求可查询同一批次，修改内容或顺序会得到 409。项目成员可通过 `GET {Location}` 查看批次及每项当前状态。

提交后断连时，原提交人可调用 `GET /v1/tenants/{tenant}/projects/{project}/operation-batches/by-idempotency-key`，通过单个 `Idempotency-Key` 请求头找回原批次。`200` 返回批次 ID 和原顺序中全部成员的当前状态。`404` 表示主库当前查无记录，原提交仍可能在执行。`503` 表示主库查询不可用或当前连接为备库。需要重试时沿用原键、完整请求及成员顺序。备库持久化保障由提交回执独立确认。

批次事务只承诺原子受理。厂商写入仍由各项操作独立执行。删除、卸载或命中项目规则的子操作仍需分别审批。

```sh
go run ./cmd/cloud-manager operations preview-batch tenant-id project-id < batch.json
go run ./cmd/cloud-manager operations submit-batch tenant-id project-id --idempotency-key batch-2026-001 < batch.json
go run ./cmd/cloud-manager operations get-batch-receipt tenant-id project-id --idempotency-key batch-2026-001
go run ./cmd/cloud-manager operations get-batch tenant-id project-id batch-id
```

预览与批量提交的 JSON 上限为 32 KiB。

## 项目审计与导出

项目管理员可通过浏览器的「项目审计」、CLI 或 `GET /v1/tenants/{tenant}/projects/{project}/audit` 查询审计账本。记录涵盖云账号变更、资产归属、操作状态、审批、人工处置、创建续查和服务目录变更。归属转移或账号共享的双方项目各有一份记录。操作申请记载申请人，审批和处置记载实际审批人，系统状态事件留空主体字段。

可按 `category`、`account`、`subject_id` 和 RFC 3339 时间范围筛选。类别为 `account`、`ownership`、`operation`、`approval`、`resolution`、`observation`、`catalog`、`alert`、`console_access`、`billing_budget`、`billing_allocation`、`tag_policy` 和 `change_ticket`。时间区间含 `from`，截止于 `until` 之前。列表按发生时间和审计 ID 倒序返回，`limit` 默认 50，范围为 1 至 200。续读使用 `next` 及原筛选条件。操作和工单回执记录的 `subject_id` 可直接查询项目操作详情，目录、告警和原生控制台记录分别使用模板 ID、告警 ID 与访问授权 ID。标签规则和工单策略发布记录使用项目 ID 作为对象，并包含发布版本。

`GET /v1/tenants/{tenant}/projects/{project}/audit/export` 使用同样的筛选条件，在一个数据库快照内导出最多 2000 条 CSV。超限返回 422，可用时间或类别缩小范围。输出字段为事件 ID、时间、类别、动作、对象、账号、地域、主体、关联项目、结果及适用的修订号。可能被电子表格识别为公式的文本单元格会转成文本。凭据、请求指纹和原始证据引用保留在各自的存储边界。

```sh
go run ./cmd/cloud-manager audit list tenant-id project-id --category approval --limit 50
go run ./cmd/cloud-manager audit export tenant-id project-id --from 2026-01-01T00:00:00Z --until 2026-02-01T00:00:00Z > project-audit.csv
```

迁移 `0025_project_audit` 回填已有记录。之后，新审计行与来源事件在同一事务提交。升级时根据历史数据量评估回填窗口，完成迁移后再恢复写入。

## 项目服务目录

项目管理员可以发布腾讯云 CVM、阿里云 ECS、华为云 ECS、AWS EC2 或 OpenStack 的实例模板。成员可在控制台「服务目录」查看启用中的模板，具备执行权限的操作者只需提交模板版本和实例名称。管理员可同时查看停用模板、查询历史版本和发布新版本。

以下路径以 `/v1/tenants/{tenant}/projects/{project}/service-catalog` 为前缀。

| 方法与路径 | 返回与权限 |
| --- | --- |
| `GET` 目录 | `200`。项目成员可读。按模板 ID 分页，`limit` 默认 50，最大 100。使用响应中的 `next` 作为下次 `after`。管理员可添加 `include_disabled=true` |
| `POST` 目录 | `201` 和 `Location`。管理员创建模板并发布首版 |
| `GET /{template}` | `200` 和修订号 `ETag`。项目成员读取当前启用版本，管理员也可读取停用模板 |
| `PUT /{template}` | `200` 和新 `ETag`。管理员带当前 `If-Match` 发布新版本，停用模板可借此恢复 |
| `DELETE /{template}` | `200` 和新 `ETag`。管理员带当前 `If-Match` 停用模板，保留已有版本、审计和操作 |
| `GET /{template}/versions/{version}` | `200`。管理员读取指定历史版本 |
| `POST /{template}/launch` | `202` 和操作 `Location`。操作者带 `Idempotency-Key` 提交 `{ "version": 1, "name": "worker-01" }` |

首版发布需要 `id`、`title`、`account`、`region`、`image_id`、`size`、`network_id` 和 `security_group_id`。发布后续版本使用相同规格字段，模板 ID 取自路径。发布与停用都递增修订号，只有发布递增版本号。过期修订号或对非当前启用版本的新申请返回 `412`。模板发布与新申请均重新校验账号写权限、规格和资源依赖。已受理操作保留原模板版本及实例参数，并继续遵守项目配额、独立审批、Worker 发送前校验及结果对账。权限仍有效时，使用原请求和幂等键重试可取回同一操作，即使模板已有新版本或已经停用。复用已用键提交不同名称或另一有权使用的已发布版本返回 `409`。

模板发布和停用写入 `catalog` 类项目审计，操作收据和详情提供 `catalog_template` 与 `catalog_version`。控制台在当前打开的页面内保留暂未确认的申请，可使用原键重试。CLI 使用 `CLOUD_MANAGER_API_URL` 和 `CLOUD_MANAGER_API_TOKEN`，可自行保存原请求和幂等键。

```sh
go run ./cmd/cloud-manager catalog create tenant-id project-id < template.json
go run ./cmd/cloud-manager catalog list tenant-id project-id --include-disabled
go run ./cmd/cloud-manager catalog get tenant-id project-id linux-small
go run ./cmd/cloud-manager catalog publish tenant-id project-id linux-small --if-match 1 < spec.json
go run ./cmd/cloud-manager catalog version tenant-id project-id linux-small 1
go run ./cmd/cloud-manager catalog launch tenant-id project-id linux-small --idempotency-key setup-001 < launch.json
go run ./cmd/cloud-manager catalog retire tenant-id project-id linux-small --if-match 2
```

## 项目告警

运行 `migrate` 后，以 `go run ./cmd/cloud-manager alert-controller` 启动告警评估器。进程使用 `CLOUD_MANAGER_DATABASE_URL` 读取本地盘点和操作状态。多个实例可并行领取不同项目。每个项目成功评估后，最早在 30 秒后再次评估。停止后重启会继续使用 PostgreSQL 中的评估计划和告警状态。

| 规则 | 触发条件 |
| --- | --- |
| `operation_review` | 项目操作进入 `needs_review` |
| `operation_delayed` | 当前 `queued` 状态持续至少 10 分钟，或 `awaiting_approval`、`applying`、`observing` 持续至少 30 分钟 |
| `operation_queue_recovery` | 活动操作的任务达到可接管条件后至少 2 分钟仍待接管 |
| `operation_queue_anomaly` | 活动操作缺少队列记录，或队列记录已超期、进入死信或已结束 |
| `scan_failures` | 同一启用的盘点计划在当前凭据代次下连续失败或限流至少 3 次 |
| `scan_stale` | 距计划启用时间与当前凭据代次最近一次有效完成时间中的较晚者达到 `max(3 × 扫描间隔, 15 分钟)` |
| `database_backup_coverage` | 启用备份采集的实例，经新鲜观测确认近期备份证据缺失或过旧 |
| `database_restore_coverage` | 启用恢复窗口采集的实例，经新鲜观测确认最近可恢复时间缺失或过旧 |
| `instance_power_drift` | 实例有明确的期望电源状态，并且有效观测确认实际状态与期望不一致 |
| `bare_metal_health` | 已启用 Redfish 裸金属盘点的设备，在当前凭据代次的完整盘点中呈现 Warning 或 Critical |
| `bare_metal_storage_health` | 同一份有效盘点报告至少一块在位物理盘健康为 Warning 或 Critical |
| `bare_metal_fan_health` | 已核验归属的机箱中，至少一个在位风扇上报 Warning 或 Critical |
| `bare_metal_power_supply_health` | 已核验归属的机箱中，至少一个在位电源模块上报 Warning 或 Critical |
| `bare_metal_temperature_health` | 已核验归属的机箱中，至少一个在位温度传感器上报 Warning 或 Critical |
| `bare_metal_memory_health` | 设备当前完整扫描中的内存集合报告至少一个在位模块的健康为 Warning 或 Critical。降级、恢复和确认无在位模块均要求所有槽位及在位模块的健康覆盖完整。 |
| `bare_metal_processor_health` | 设备当前完整扫描中的处理器集合报告至少一个在位 CPU 的健康为 Warning 或 Critical。降级、恢复和确认无在位 CPU 均要求完整覆盖，并与已报告的整机 CPU 数量一致。 |
| `kubernetes_node_not_ready` | 自建 Kubernetes / K3s 已启用节点采集计划，当前完整快照中的节点 Ready 为 False 或 Unknown |
| `kubernetes_node_condition` | 同一完整快照中，节点的内存压力、磁盘压力、进程号压力或网络不可用为 True |
| `kubernetes_deployment_rollout_deadline` | 自建 Kubernetes / K3s 的当前订阅快照确认 Deployment 超过发布进度期限 |
| `kubernetes_job_failed` | 自建 Kubernetes / K3s 的当前订阅快照确认 Job 在本次监控期达到失败终态 |

盘点告警归当前云账号所属项目。只有可读账号的启用计划可触发盘点告警。每条规则对同一对象至多保留一条未结案告警。确认记录管理员及时间。结案后同一问题再次出现时生成新的告警 ID。触发、确认和结案均写入项目审计。操作超时使用当前状态的最后更新时间，首次受理状态使用创建时间。

使用 `migrate` 应用 `0228_inventory_verified_success`，升级盘点控制器、工作负载控制器和告警评估器。普通盘点使用完整扫描的凭据代次，专项采集在成功结算时写入完成时间与凭据代次。对象桶配置只在整轮采集完成后更新该时间。旧版时间戳保留供回退，缺少代次的专项历史需由新控制器完成一次采集才能计为新鲜。凭据轮换后按当前代次重新评估过期状态。

应用 `0229_inventory_verified_failure` 后升级 API、盘点控制器、工作负载控制器和告警评估器。失败退避、计划 API 的 `failures` 和连续失败告警共用有凭据代次的结算记录。凭据轮换、通过计划接口重新启用或升级后缺少有效失败证据时，下一次失败从第 1 次累计。计划 API 的 `last_outcome` 和 `last_finished_at` 可继续查看最近的历史结算，当前代次有失败证据时才返回 `last_failure_reason`。工作负载订阅状态使用当前启用期和当前凭据的结算。

连续失败和盘点过期告警在凭据待验证或缺少当前代次成功证据时保持原状态。当前启用期有告警打开后的有效成功证据时，以 `aligned` 结案。过期告警要求完成时间仍在新鲜度窗口内，连续失败告警要求计划最近一次结算成功。按集群或资源执行的专项计划只采用该计划自己的完成记录。账号挂起、撤销、移交，或者计划停用、删除、重新启用时，旧监控期以 `monitoring_ended` 结案。如果新启用期已达到告警门槛，下一轮评估会生成新告警。API 和 Webhook 提供 `resolution_reason`，历史记录可能省略该字段。部署先应用 `0338_inventory_alert_resolution`，再升级 API 和控制台。切换告警评估器时先停止旧版本，再启动新版本。

两条队列规则与项目操作积压报告共用状态判定，按操作所属项目和云账号聚合所有地域。每个账号每条规则最多保留一条未恢复告警。待审批、待人工复核、租约有效和延后执行的操作不触发这两条规则。同一账号对应的问题全部解除后自动恢复。控制台可从告警详情打开该账号的积压汇总，或按规则查看当前受影响的操作及具体原因。

电源偏差告警与项目偏差清单共用观测判定，每个项目、账号、地域内的实例最多有一条未结案告警。过期观测、临时不可读和过渡状态保留已有告警。新观测确认符合期望后结案，`resolution_reason` 为 `aligned`。清除期望、确认移除或资源离开项目监控范围时以 `monitoring_ended` 结案。偏差再次出现会生成新告警。API 与 Webhook 均提供 `asset_id`，结案事件包含 `resolution_reason`。部署时先运行 `migrate` 应用 `0193_instance_power_drift_alerts`，再升级 API 和 `alert-controller`。

Redfish 硬件健康告警归设备当前所属项目，并要求该项目具有云账号读权限。评估使用计划最近启用后开始并完成的当前代次盘点，新鲜度窗口为盘点间隔的三倍与 15 分钟中的较长者。部分盘点、过期或缺失观测保留当前告警。有效观测变为 OK 时以 `aligned` 结案。计划停用、账号停用、设备移除或移出项目监控范围时以 `monitoring_ended` 结案。Warning 与 Critical 互相切换时以 `severity_changed` 关闭旧告警，并为新等级生成待确认告警。告警、审计和已启用的 Webhook 通知随同一事务提交。

部署先运行 `migrate` 应用 `0336_redfish_hardware_alerts`，再升级所有 API 副本与内嵌控制台，最后切换 `alert-controller`。此前已打开的控制台页面需要刷新，才能识别新的结案原因。

Redfish 磁盘健康告警按设备单独评估，可与整机健康告警同时存在。启用站点的 `inventory_storage` 及裸金属盘点计划后，当前凭据代次的完整盘点可触发该规则。任一磁盘明确报告 Critical 即触发严重异常。已报告的 Warning 可触发告警，已有严重异常时须等在位盘的健康状态全部上报，才可降级。等级变更以 `severity_changed` 关闭旧告警，并创建待确认的新告警。

当前完整盘点确认所有在位盘均健康时以 `aligned` 结案。完整盘点确认没有在位盘，或计划停用、账号停用、设备移出监控范围时，以 `monitoring_ended` 结案。存储摘要缺失、观测过期和凭据换代期间保留已有告警。控制台可按「裸金属磁盘健康」筛选并打开对应资产。API、审计与 Webhook 使用相同的告警规则、级别和结案原因。先运行 `migrate` 应用 `0340_redfish_storage_health_alerts`，再升级 API、控制台和告警控制器。

Redfish 风扇和电源模块告警按资产和组件类型独立评估。启用 `inventory_chassis_health` 和裸金属盘点计划后，使用符合整机告警要求的当前盘点证据。即使部分机箱未经核验，只要已核验机箱中有组件明确报告 Critical，就可触发或升级该组件类型的告警。已确认的 Warning 可在无活动严重告警时打开告警。

降级、恢复或按空集合结案需要所有关联机箱均完成独占核验、均报告该类组件且所有在位组件均报告健康状态。达到该覆盖条件后，全健康以 `aligned` 结案，确认零在位组件以 `monitoring_ended` 结案。严重程度改变时以 `severity_changed` 结束旧告警并创建新告警。缺少组件摘要、未知读数或过期证据时保留已有告警。停用盘点计划或资产移出监控范围时，两类告警均以 `monitoring_ended` 结案。

控制台可按组件类型筛选，并从告警详情打开资产。告警 Webhook 提供规则、资产、级别和结案原因。部署先运行 `migrate` 应用 `0347_redfish_chassis_health_alerts`，再升级 API 与控制台，最后切换 `alert-controller`。

温度告警独立于风扇和电源模块。启用 `inventory_chassis_temperature` 和裸金属盘点计划后，按相同的当前盘点与项目归属规则评估。缺少温度摘要、传感器类型未分类、状态未知或机箱覆盖不完整时保留活动告警。降级和恢复需要完整的状态证据，确认空集合或停止监控以 `monitoring_ended` 结案。部署温度规则时先运行 `migrate` 应用 `0351_redfish_temperature_alerts`，再升级 API、控制台和告警控制器。

CPU 健康规则按设备独立评估。启用 `inventory_processors` 和裸金属盘点计划后，项目告警可筛选「裸金属 CPU 健康」，从详情打开设备资产查看已报告的故障插槽。缺少处理器摘要、存在未分类成员、在位 CPU 健康未知，或在位数量与 `ProcessorSummary.Count` 不符时，保留未被更高等级替代的活动告警。非 CPU 成员不参与健康判定。确认同一设备的在位 CPU 全部健康后以 `aligned` 结案，确认无在位 CPU 后以 `monitoring_ended` 结案。部署先应用 `0375_redfish_processor_health_alerts`，再升级 API、控制台、盘点控制器和 `alert-controller`。CLI 可用 `cloud-manager alerts list TENANT PROJECT --rule bare_metal_processor_health`。 [处理器插槽盘点](../virtualization/bare-metal.md#处理器插槽盘点)

自建 Kubernetes / K3s 节点告警只在账号所属项目展示，父集群还须对该项目可见。评估使用节点采集计划最近启用后开始的完整快照，要求当前凭据代次，且快照年龄不超过采集间隔的三倍与 15 分钟中的较长值。False 和 Unknown 共用同一条未结案告警。快照过期、采集失败或凭据轮换时保留告警。当前快照确认同一 UID 恢复 Ready 时以 `aligned` 结案。确认 UID 已移除，或停用计划、停用账号、移出监控范围时以 `monitoring_ended` 结案。同名替换节点按新 UID 单独评估。API 返回父集群 `asset_id` 和 `node_uid`，Webhook 使用 `scope_id/cluster_id/node_uid` 形式的 `subject_id`。部署先运行 `migrate` 应用 `0337_kubernetes_site_node_alerts`，再升级 API、控制台及 `alert-controller`。

节点条件异常按节点 UID 和条件分别告警，使用相同的快照新鲜度、凭据及项目边界。只有同一 UID 的新鲜快照中 Ready 为 True，且对应条件明确为 False，才以 `aligned` 结案。条件缺失、为 Unknown 或节点失联时保留告警。节点移除、账号停用或监控范围结束时以 `monitoring_ended` 结案。API 与 Webhook 的 `source_status` 标识具体条件，Webhook 的 `subject_id` 格式为 `scope_id/cluster_id/node_uid/condition`。部署时先运行 `migrate` 应用 `0339_kubernetes_site_node_conditions`，再升级 API、控制台、盘点控制器及告警控制器。已存在的节点快照在下一次成功采集时补齐条件。

Deployment 发布超时按工作负载 UID 告警，使用账号归属项目可见的集群和启用的 `kubernetes-workload-watch`。最近一次订阅须成功结算，且快照须绑定当前凭据代次，并在当前启用期及新鲜度窗口内。窗口为订阅间隔三倍与 15 分钟中的较长者。当前 Deployment 控制器代次明确上报 `ProgressDeadlineExceeded` 才打开告警。未知状态、暂停、订阅失败和旧快照保留已有告警。

同一 UID 的当前代次确认发布完成，且总副本、已更新副本和可用副本均等于目标数量时，以 `aligned` 结案。确认缩至零或移除该 UID，或停用计划、账号、移出监控范围时，以 `monitoring_ended` 结案。告警详情返回集群 `asset_id` 和 `workload_uid`，Webhook 的 `subject_id` 为 `scope_id/cluster_id/workload_uid`。部署先运行 `migrate` 应用 `0348_kubernetes_rollout_alerts`，再更新 API、控制台、工作负载订阅进程及告警控制器。订阅进程升级后重新列举，补齐新投影字段。 [Kubernetes Deployment 状态](https://kubernetes.io/docs/concepts/workloads/controllers/deployment/#deployment-status)

Job 告警使用同一套账号归属、订阅成功和新鲜度检查。Job 须上报 `Failed=True` 和有效的终态发生时间。发生时间须处于近一个新鲜度窗口内，并从当前计划启用的秒起算。告警使用 Job 的失败终态。Pod 重试期间及 Kubernetes 仅上报 `FailureTarget` 时继续等待。采集只保留受控原因代码和时间。API 和 Webhook 的 `source_status` 可为 `backoff_limit_exceeded`、`deadline_exceeded`、`pod_failure_policy` 或 `failed`。 [Kubernetes Job 终态](https://kubernetes.io/docs/concepts/workloads/controllers/job/#terminal-job-conditions)

同一项目对同一 Job UID 只生成一次告警，结案后重复读到该 UID 也沿用原记录。另一次执行或重试成功时，原执行仍记录失败。完整快照确认原 UID 已移除，或账号、订阅停止监控时，以 `monitoring_ended` 结案。告警详情含父集群和 Job UID。

Job 的失败终态可来自当前快照，也可来自订阅已经收到但在本轮结束前消失的对象。后一种证据与订阅游标在同一事务保存，包含 UID、失败时刻和受控原因，并绑定账号归属项目、凭据代次及当前计划启用期。确认对象已经消失时，评估在同一事务创建告警、以 `monitoring_ended` 结案、记录两种通知并消费证据。失败证据按捕获时的新鲜度窗口到期。Kubernetes 的历史游标已过期且平台从未收到该终态时，追踪依赖集群事件或独立执行日志。部署先应用 `0349_kubernetes_job_alerts` 与 `0350_kubernetes_job_failure_observations`，再升级 API、订阅及告警进程。 [Kubernetes 订阅游标](https://kubernetes.io/docs/reference/using-api/api-concepts/#efficient-detection-of-changes)

项目成员可在控制台「项目告警」、CLI 或 `GET /v1/tenants/{tenant}/projects/{project}/alerts` 查看。列表默认返回未恢复告警，可用 `status` 和 `rule` 筛选。状态筛选支持 `active`、`open`、`acknowledged`、`resolved`、`all`。每页默认 50 条，最多 100 条。将响应的 `next` 用作下一页的 `after`。详情 `GET /alerts/{alert}` 返回当前 `ETag`。项目管理员以 `POST /alerts/{alert}/acknowledgement` 和当前 `If-Match` 确认告警，状态或修订号变更时返回 412。

```sh
go run ./cmd/cloud-manager alerts list tenant-id project-id --status active --rule scan_stale
go run ./cmd/cloud-manager alerts list tenant-id project-id --rule operation_queue_recovery
go run ./cmd/cloud-manager alerts list tenant-id project-id --rule database_restore_coverage
go run ./cmd/cloud-manager alerts list tenant-id project-id --rule instance_power_drift
go run ./cmd/cloud-manager alerts list tenant-id project-id --rule bare_metal_health
go run ./cmd/cloud-manager alerts list tenant-id project-id --rule bare_metal_storage_health
go run ./cmd/cloud-manager alerts list tenant-id project-id --rule bare_metal_fan_health
go run ./cmd/cloud-manager alerts list tenant-id project-id --rule bare_metal_power_supply_health
go run ./cmd/cloud-manager alerts list tenant-id project-id --rule kubernetes_node_not_ready
go run ./cmd/cloud-manager alerts list tenant-id project-id --rule kubernetes_node_condition
go run ./cmd/cloud-manager alerts list tenant-id project-id --rule kubernetes_deployment_rollout_deadline
go run ./cmd/cloud-manager alerts list tenant-id project-id --rule kubernetes_job_failed
go run ./cmd/cloud-manager alerts get tenant-id project-id ALERT_ID
go run ./cmd/cloud-manager alerts acknowledge tenant-id project-id ALERT_ID --if-match 1
```

在项目 Webhook 配置中将 `include_alerts` 设为 `true` 后重新执行 `event-register`，即可接收后续的 `project.alert.opened` 和 `project.alert.resolved`。通知使用与操作事件相同的签名、退避、失败查询和人工重投机制。接收端用通知 `id` 去重，用 `alert_id` 和 `revision` 关联告警状态。投递重试期间恢复通知可能先到达，接收端应保留同一告警的最新修订号。确认事件记录在审计中。将 `include_alerts` 改回 `false` 并重新登记可停止新增告警投递，已入队的记录继续处理。

项目可在同一个私有事件配置中登记独立 SMTP 接收端。先执行 `migrate` 应用 `0390_alert_smtp_destinations`，然后运行现有 `event-register` 和实时 `event-publisher`。SMTP 接收端设置 `include_alerts: true` 和 `smtp` 对象，其中 `address` 为 `主机:端口`，`tls_mode` 为 `starttls` 或 `implicit`，`from` 为发件地址，`to` 为最多十个收件地址。私有 CA 可填写 `ca_file`。需要认证时，在仅发布进程可读的配置中成对填写 `username` 和 `password`。SMTP 配置省略 Webhook 的 `endpoint` 和 `secret`。

一个接收端的发件地址、收件地址和服务器地址参与项目绑定，变更时登记新的接收端 ID。SMTP 投递只订阅项目告警及恢复，正文包含项目、告警 ID、修订号和规则。备份计划因快照数量或字节限制触发时，触发和恢复邮件还会包含对应的固定英文提示，不包含本地目录、配额数值或原始错误。`event-failures` 与 `event-retry` 适用于 SMTP。SMTP 服务接收邮件但确认丢失时可能重投，同一事件保持固定 `Message-ID`。

### 告警接收组

先运行 `migrate` 应用 `0395_alert_notification_groups`，再升级 API 和事件发布器。项目管理员可在「项目告警 → 告警接收组」指定订阅规则、启用状态和组标识。控制台显示已启用的接收端数量。API 使用 `GET /v1/tenants/{tenant}/projects/{project}/alert-notification-groups` 列出组，使用 `PUT .../{group}` 保存 `after`、`enabled` 和 `rules`。`after: 0` 创建，更新时使用当前修订号。单个 `"*"` 表示订阅全部规则。

在一个或多个私有 SMTP／Webhook／企业微信／飞书／钉钉／腾讯云短信接收端配置中设置 `"include_alerts": true` 和 `"alert_group": "组标识"`，再通过 `event-register` 登记。组必须在目标项目中已存在。组归属属于接收端的绑定，迁移现有接收端时先为新配置登记新 ID，再用 `event-disable` 停用旧 ID。未选择接收组的接收端沿用项目级订阅。 [企业微信接收端](wecom-alert-delivery.md) · [飞书接收端](feishu-alert-delivery.md) · [钉钉接收端](dingtalk-alert-delivery.md) · [腾讯云短信接收端](tencent-sms-alert-delivery.md)

接收组按告警打开时的订阅规则生成通知。已为该接收端记录打开事件时，后续恢复仍会投递，即使接收组已停用或调整规则。停用接收组会停止新告警进入该组，已入队的事件继续由事件发布器处理。

部署时先执行 `0028_project_alerts`，再升级事件发布器。确认所有相关发布器已升级后启用告警订阅。回滚旧版本发布器前，先停用告警订阅并排空告警投递。升级前应按实际发件箱和操作表规模评估迁移锁窗口。

启用队列告警前，先运行 `migrate` 应用 `0151_operation_queue_snapshot`、`0152_operation_queue_alerts` 和 `0153_operation_queue_findings`，再升级 API 与 `alert-controller`。数据库角色分离部署时，API 和告警控制器角色需具备 `cmp_operation_queue_snapshot` 的读取权限。
