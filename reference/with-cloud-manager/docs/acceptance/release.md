# 目标环境发布证据和操作时延

[返回验收目录](../../acceptance.md)

## 目标环境操作发布证据

负载均衡 TLS 策略变更的批准用例和厂商只读回查见 [三云 TLS 变更发布验收](load-balancer-tls.md)。

对象桶版本控制、默认加密和桶级公共访问阻止的成功用例须绑定结案后的厂商读回。 [对象桶设置发布验收](bucket-setting.md)

托管数据库和缓存改名的成功用例须以同一实例的只读结果核对已批准的目标显示名。 [托管数据库改名发布验收](database-rename.md) · [托管缓存改名发布验收](cache-rename.md)

手动全量数据库和缓存备份的成功用例须核对厂商只读确认的备份摘要、源实例和派发证据。 [三云数据库备份发布验收](database-backup.md) · [三云缓存备份发布验收](cache-backup.md)

数据库恢复的成功用例须同时核验厂商控制面读回和独立签名的数据见证，证据须绑定同一恢复操作。 [三云数据库恢复发布验收](database-recovery.md) · [数据见证](database-recovery-data.md)

缓存恢复的成功用例须同时核对单次派发的厂商读回和独立签名的数据见证。阿里云经典分片路径还须核对备份任务和文件集合的摘要。 [三云缓存恢复发布验收](cache-recovery.md) · [Redis 数据见证](cache-recovery-data.md)

发布负责人直接保存批准策略。策略固定候选源码 Git 提交、沙箱环境、API 地址、租户项目及验收时间窗口，并登记证据审阅人的 Ed25519 公钥。列出此次发布允许的全部厂商、账号、地域及动作，并为每个组合至少指定一项成功用例。故障注入可增加预期为 `failed` 或 `needs_review` 的用例。单个策略支持 1 至 64 项。使用数据库可表示的微秒精度，窗口最长 31 天。

时延统计、操作详情和事件页分别从 PostgreSQL 主库读取。每个请求在自己的只读事务内确认数据库角色，连到热备则返回 503。即使策略未启用严格放量覆盖，任一账本读回失败也会阻止发布。环境使用多个 API 副本时，启用 `require_api_revision` 核对每次成功响应的候选构建。

跨页读取时，发布核验把上一页末条事件的序号和 `cursor_fingerprint` 一起提交。当前主库在读取下一页的同一事务中核对锚点，并在响应回传 `verified_after_fingerprint`。锚点在恢复后消失或被替换时返回 409。核验命令在锚点冲突、指纹缺失或回传不一致时报告 `terminal_event_unverified`。跨页发布核验需部署支持指纹分页的 API。

```json
{
  "version": 1,
  "revision": "0123456789abcdef0123456789abcdef01234567",
  "require_api_revision": true,
  "require_worker_revision": true,
  "require_rollout_coverage": true,
  "environment": "tencent-sandbox",
  "api_base": "https://cloud-sandbox.example.test",
  "tenant": "lab",
  "project": "compute",
  "reviewer_public_key": "替换为32字节Ed25519公钥的十六进制",
  "from": "2026-11-28T08:00:00Z",
  "until": "2026-11-28T09:00:00Z",
  "cases": [
    {"name":"start-normal","provider":"tencent-cvm","account":"tencent-lab",
     "region":"ap-guangzhou","action":"start","expected_status":"succeeded","provider_api_version":"2017-03-12"}
  ]
}
```

在批准窗口内运行真实厂商用例并归档负载档案、原始结果和回退记录。每项填写实际 API 版本、平台操作 ID、资产 ID、厂商请求 ID 和五类异常计数。账本无资产 ID 或厂商请求 ID 时，对应字段可省略。同一厂商、账号和地域下的非空厂商请求 ID 只可用于一项验收。计数按现场证据填报，五项均须明确为零才能通过。

在策略用例中填写 `provider_api_version`，即可固定批准版本。每个厂商、账号、地域、动作及已配置版本组合须有成功用例。签名证据中的版本与策略不一致时，核验报告返回 `provider_api_version_mismatch`。旧策略可省略该字段，此时继续记录签名证据中的实际版本。

对于审批时已知的资源，在用例中填写 `target`。例如，挂盘和卸盘用例应指定 `{"resource_kind":"instance","asset_id":"ins-example","volume_id":"disk-example"}`。启用后，命令逐项核对批准策略和在线操作账本的资源类型、资产 ID 与云盘 ID。挂卸盘的 `target` 必须包含 `volume_id`。其他用例省略 `volume_id` 时，账本的云盘 ID 须为空。即使签名有效，且操作 ID、终态和厂商回执都匹配，只要目标有差异就会报告 `operation_target_mismatch`。资源 ID 在执行后才由厂商分配时，可省略 `target`，继续核对签名回执与账本中的资产 ID。

资产标识尚未分配时，可在用例顶层固定 `resource_kind`，例如 `"resource_kind":"instance"`。在线账本类型不符时，发布门禁返回 `operation_resource_kind_mismatch`。同时填写 `target` 时两处类型须一致。镜像复制固定为 `image`。

`TestAcceptancePublicCloudInstancePower` 使用本地 PostgreSQL 和三家云的签名 TLS 夹具执行挂卸盘，并通过发布 CLI 核对匹配及替换实例、资源类型或云盘的策略。现场仍须结合厂商原始结果核对实际挂载关系和回退。

文件路径相对于归档目录，SHA-256 对原始文件字节计算。每个文件须为非空常规文件，最大 16 MiB。每项用例的原始结果须由独立路径和摘要标识。多个用例可在同一用途下共享负载档案或回退文件。对于这些用例材料，门禁拒绝跨用途复用文件或摘要，也拒绝同一路径声明不同摘要。将待核对文件冻结在归档目录中。

```json
{
  "version": 1,
  "policy_sha256": "替换为批准策略原始字节的SHA-256",
  "cases": [
    {
      "name": "start-normal",
      "operation_id": "替换为实际操作ID",
      "asset_id": "替换为实际资产ID",
      "provider_request_id": "替换为实际厂商请求ID",
      "provider_api_version": "2017-03-12",
      "load_profile": {"path":"load.json","sha256":"替换为该文件的SHA-256"},
      "raw_result": {"path":"start-result.json","sha256":"替换为该文件的SHA-256"},
      "rollback": {"path":"start-rollback.json","sha256":"替换为该文件的SHA-256"},
      "failures": {
        "cross_tenant_leaks": 0, "unintended_deletions": 0, "accepted_lost": 0,
        "duplicate_effects": 0, "stale_writer_success": 0
      }
    }
  ]
}
```

#### 从现场材料生成待签归档

在批准窗口结束后，用项目凭据和同一 API 地址运行 `prepare-release-evidence`。输入沿用上面的 `version` 和 `cases`。每条用例填写操作 ID、实际厂商版本、五项实测异常计数及归档相对路径。`policy_sha256`、`asset_id`、`provider_request_id`、用例文件和容量材料的 `sha256` 可以省略，命令会从批准策略、在线账本和原件取得这些值。手工提供的值也须匹配。项目隔离、容灾、厂商预检和资产保全归档使用各自约定的字段和摘要。 [三云盘点及指定资产保全](inventory-and-capacity.md#故障恢复后的指定资产保全)

```sh
cloud-manager operations prepare-release-evidence lab compute \
  --policy approved-policy.json --artifacts ./archive \
  < selection.json > evidence.json
```

命令按批准顺序输出用例，使用与正式发布相同的在线账本和证据核验。用例未结束、材料有误或任一验收失败时退出非零，且不输出待签 JSON。先保存未经改写的输出，再交独立审阅人核对厂商原始结果、异常计数及回退记录。采证命令不会替代审阅人的签名。

审阅人对 `evidence.json` 的原始字节生成 64 字节 Ed25519 分离签名。以下为 OpenSSL 3 示例。验证进程使用批准策略中的公钥及项目凭据。常规核验可用项目只读凭据。启用月结核验时使用项目管理员服务凭据。

```sh
openssl pkeyutl -sign -rawin -inkey "$REVIEW_KEY" -in evidence.json -out evidence.sig
cloud-manager operations verify-release lab compute \
  --policy approved-policy.json --artifacts ./archive --signature evidence.sig \
  < evidence.json > release-verification.json
```

验收时 `CLOUD_MANAGER_API_URL` 须与批准策略匹配。命令核对作用域与窗口已结束、操作终态、资产和回执，以及同一窗口内的最后一条操作事件。策略、签名或完整性合同无效时返回非零状态。可查证的用例按批准顺序输出结果和问题编号，任一失败都会返回非零。归档策略、签名、证据、原始文件和核验报告。报告中的签名覆盖及账本匹配证明材料关联。云端实际效果、负载和回退结论由签名审阅人根据现场原始证据核实。

所有用例都核对账本派发次数。普通用例须有且仅有一条 `applying` 事件。审批拒绝、取消等派发前失败，须将预期状态设为 `failed` 并在批准策略中声明 `expect_no_dispatch: true`。这些用例要求无派发事件、重放和厂商请求回执。AWS 创建的幂等重放沿用原首次派发标记。升级核验 CLI 后，须重新审批此前未声明的派发前失败用例。

启用 `require_api_revision` 时，从干净的 Git 工作区运行 `make cloud-manager-console`，再运行 `go -C reference/with-cloud-manager build -buildvcs=true -o /absolute/path/cloud-manager ./cmd/cloud-manager`。应让代理原样转发 `X-Cloud-Manager-Build-Revision`。CLI 对每次成功的时延查询、操作详情和事件分页响应验证一个版本头，值必须与策略的 `revision` 完全一致。缺失、重复或命中其他版本的副本会令 `api_revision_verified` 为 `false` 并拒绝通过。未启用的旧策略沿用原合同，报告省略该字段。版本头证明核验时响应 API 的提交。

`require_worker_revision` 须与 `require_api_revision` 一起启用。部署先运行 `cloud-manager migrate` 应用 `0196_operation_dispatch_revisions`，再升级 API 和 Worker，并用干净的候选提交构建两者。Worker 在既有租约事务为首次派发写入 `applying` 事件及 `dispatch_worker_revision`。AWS 创建发生幂等重放时，操作详情的 `dispatch_replayed` 标记重放，`replay_worker_revision` 记录当时的 Worker 提交。只读接管沿用原始证据。旧记录及缺少有效构建信息的 Worker 保留未知版本，不参与严格版本验收。

启用后，普通用例的首次派发版本须等于 `revision`。AWS 创建发生重放时，也须匹配重放版本。报告通过 `worker_revision_required` 标明启用状态，并为对应失败用例输出 `dispatch_worker_revision_unverified` 或 `replay_worker_revision_unverified`。这些记录关联获准派发的提交。实际网络送达、厂商结果、运行二进制摘要和回退版本由签名审阅人根据现场记录核实。

在带 PostgreSQL 工具的非 root Linux 环境，可用干净构建运行本地进程验收。该用例为三家云分别启动独立 API、Worker 和临时数据库，核对厂商 TLS 夹具只接到一次写入，事件账本记录同一构建提交。

```sh
CLOUD_MANAGER_TEST_WORKER_REVISION_BINARY=/absolute/path/cloud-manager \
  go -C reference/with-cloud-manager test -count=1 -timeout=90s -parallel=3 \
  ./app/integration/cloud -run '^TestAcceptancePriorityCloudWorkerRevision$' -v
```

### 托管资源恢复计时

托管数据库和 Redis 的成功恢复用例须在各自的 `data` 策略中预先批准两项正整数毫秒上限。已有策略须补齐这两项才可生成待签证据或继续验签。

| 策略字段 | 起止事件 | 验签报告 `cases[].recovery_timings` 字段 |
|---|---|---|
| `max_dispatch_to_completion_ms` | 在线账本首次派发到成功结案。 | `dispatch_to_completion_ms` |
| `max_dispatch_to_target_sample_ms` | 在线账本首次派发到独立签名见证所记录的目标取样时间。 | `dispatch_to_target_sample_ms` |

待签和正式验签均在核验账本、厂商读回和数据见证后重新计算耗时。结果向上取整到毫秒，达到上限时通过，超过上限时报告对应的 `completion_budget_exceeded` 或 `target_sample_budget_exceeded`，错误码带数据库或缓存恢复前缀。取样耗时包含等待取样的时间，回看独立演练记录可区分资源恢复耗时与取样准备耗时。业务故障起点、服务可用性和已确认数据丢失量由业务演练单独记录。

### 三云项目月结发布证据

在发布策略顶层加入 `billing_close`，并启用 `require_api_revision`。将 `manifest_sha256` 固定为独立批准的项目月结清单原始字节摘要。清单使用第 2 版，覆盖同一项目、账期和来源下所有符合条件的归属账号，腾讯云、阿里云和华为云各至少一个。清单包含原币种控制值、当前账单和分摊版本及每个成本中心的批准金额。若设置 `require_pull_evidence: true`，每个账号还须批准原始拉取批次的证据。[项目月结清单](../governance/cost-and-compliance.md#核对成本中心分摊)

在批准窗口内运行月结核验并保留原始清单和通过核验的报告。把以下字段加入待签或正式证据，将摘要替换为各文件的 SHA-256。

```json
{
  "billing_close": {
    "manifest": {"path": "approved-project-close.json", "sha256": "清单原始字节的摘要"},
    "report": {"path": "project-close-evidence.json", "sha256": "核验报告原始字节的摘要"}
  }
}
```

启用该检查时，两条发布命令都使用短期项目管理员服务凭据访问月结入口。它们把清单原件提交给候选 API，在当前 PostgreSQL 主库重放账单、获批拉取原件及分摊。门禁核对构建、项目、账期、来源、账号覆盖、原币种金额和版本。查询时间可以推进，其余月结结果必须与已归档报告一致。API 返回 422、429 或 503、报告超出批准窗口、账单或分摊换版，均阻止本次发布。该检查使用在线核验的容量限制，超出限制的月结仍可用直接连接主库的 CLI 对账。

### 双租户隔离发布证据

需要在发布时验证只读租户隔离时，先按[目标环境双租户隔离验收](project-isolation.md)准备清单和实际样本。清单的 `api_base` 与 `api_revision` 分别填写候选 API 地址及策略批准的 Git 提交。第一项必须对应发布策略的 `tenant` 和 `project`，第二项填写不同租户的对照项目。审阅人启用 `require_api_revision`，并在策略中批准对照项目和清单原始字节的 SHA-256。

```json
{
  "project_isolation": {
    "peer_tenant": "lab-b",
    "peer_project": "sandbox",
    "manifest_sha256": "<清单原始字节的 SHA-256>"
  }
}
```

把双租户验收的原始清单和输出报告存入归档，并在签名前将两个归档引用加入证据包。

```json
{
  "project_isolation": {
    "manifest": {"path": "isolation/manifest.json", "sha256": "<清单的 SHA-256>"},
    "report": {"path": "isolation/report.json", "sha256": "<报告的 SHA-256>"}
  }
}
```

`operations verify-release` 校验签名和文件摘要，核对报告的目标环境、时间窗、清单及候选构建，再重建两侧应有的 48 项探测。每个项目对资产、操作、事件、批次和控制台授权必须有完整的正向或跨边界结果。正向须为 200，跨边界须为 403，每条须有一致的候选版本和通过结论。缺失、重复、额外作用域、失败记录或版本不一致均会阻止发布。发布报告的 `project_isolation` 给出已核对的探测数和失败原因。双租户凭据只在采集报告时使用。

### 开关机回执丢失后的只读回查

在腾讯云、阿里云或华为云的 `start` 或 `stop` 成功用例启用 `require_receipt_loss_readback`，并在 `target` 固定实例 ID。顶层须启用 `require_api_revision` 和 `require_worker_revision`。应用 `0253_operation_power_evidence` 后部署候选 API 和 Worker，再运行目标环境的断连验收。证据条目省略 `provider_request_id`。

```json
{
  "name": "tencent-start-after-disconnect",
  "provider": "tencent-cvm",
  "account": "tc-sandbox",
  "region": "ap-guangzhou",
  "action": "start",
  "expected_status": "succeeded",
  "target": {"resource_kind": "instance", "asset_id": "ins-sandbox"},
  "require_receipt_loss_readback": true
}
```

门禁从候选 API 的主库事件分页读取一次派发登记、一次回执未知观测和只读成功结案，分别要求 `dispatch_recorded`、`submission_outcome_unknown` 和 `desired_state_observed`。三个时点均须明确记录没有厂商回执，且事件顺序、时间和目标一致。缺少历史快照、已有回执、额外观测或重新派发证据均无法通过。该核验确认平台经无回执的只读路径收敛。将厂商收到一次请求及断连时点的独立记录一起纳入签名用例的原始结果。

#### 独立观测厂商受理与断连

需要机器核验厂商收到了写请求时，在上述用例中同时固定 `provider_api_version` 和 `receipt_loss_witness_public_key`。观测公钥填写独立观测器的 32 字节 Ed25519 公钥，编码为 64 个小写十六进制字符。该公钥须与策略中的审阅公钥不同。

由独立观测器在获批的沙箱出口采集。观测窗口须覆盖平台派发登记至终态，记录同一厂商、账号、地域、实例和动作的全部出站写入。只有读到厂商受理响应及有效回执后，才记录受理。故障注入器丢弃回执时记录时间，并保留后续只读状态查询的时间。平台和观测器使用同步时钟。报告里的时间为观测器记录的 UTC 时间。

将下列格式的 JSON 作为该用例的 `raw_result`。摘要为 SHA-256 小写十六进制。`policy_sha256` 对批准策略的完整文件计算，`request_sha256` 对观测器的脱敏请求记录计算，`provider_receipt_sha256` 对厂商回执标识的原始 UTF-8 字节计算。报告省略认证头、凭据、完整请求和回执标识。

```json
{
  "version": 1,
  "policy_sha256": "<批准策略的 SHA-256>",
  "case": "tencent-start-after-disconnect",
  "operation_id": "op-sandbox",
  "provider": "tencent-cvm",
  "account": "tc-sandbox",
  "region": "ap-guangzhou",
  "action": "start",
  "asset_id": "ins-sandbox",
  "provider_api_version": "2017-03-12",
  "observed_from": "2026-11-12T01:00:00Z",
  "observed_until": "2026-11-12T01:02:00Z",
  "write_attempts": [
    {
      "request_sha256": "<脱敏写请求的 SHA-256>",
      "provider_receipt_sha256": "<厂商回执标识的 SHA-256>",
      "requested_at": "2026-11-12T01:00:10Z",
      "provider_accepted_at": "2026-11-12T01:00:11Z",
      "reply_discarded_at": "2026-11-12T01:00:12Z"
    }
  ],
  "readback": {
    "requested_at": "2026-11-12T01:00:20Z",
    "observed_at": "2026-11-12T01:00:21Z",
    "power_state": "running"
  }
}
```

观测器也可导出按时间排序的脱敏事件，由 CLI 生成上述报告。导出文件保留上述 JSON 的版本、策略摘要、用例、操作、目标作用域、厂商版本和观测窗口字段，使用 `events` 替换 `write_attempts` 和 `readback`。事件格式如下。

```json
{
  "events": [
    {"kind":"write_requested","at":"2026-11-12T01:00:10Z","sha256":"<脱敏写请求的 SHA-256>"},
    {"kind":"write_accepted","at":"2026-11-12T01:00:11Z","sha256":"<厂商回执标识的 SHA-256>"},
    {"kind":"reply_discarded","at":"2026-11-12T01:00:12Z"},
    {"kind":"read_requested","at":"2026-11-12T01:00:20Z"},
    {"kind":"read_observed","at":"2026-11-12T01:00:21Z","power_state":"running"}
  ]
}
```

输入上限为 64 KiB。写入阶段依序导出一次请求、受理和回执丢弃。丢弃后每次只读查询按请求、结果成对记录，结果归一化为 `running`、`stopped`、`transitioning` 或 `unknown`。CLI 读取候选 API 的操作和事件分页，核对 API 与派发 Worker 的版本，并选择回执未知之后、平台结案之前的首个目标状态读回。重复写入、缺失的事件、超出观测窗口、作用域不符或账本不符时命令失败。保留独立出口的原始观测记录，以便追溯报告来源。

```sh
cloud-manager operations build-receipt-witness TENANT PROJECT \
  --policy release-policy.json --case tencent-start-after-disconnect \
  < observer-trace.json > receipt-observer.json
```

调用方沿用 `CLOUD_MANAGER_API_URL` 与 `CLOUD_MANAGER_API_TOKEN`，使用能读取操作与事件的身份。报告生成命令只读取候选 API 并将待签名报告写入标准输出。

如果独立观测方控制一个隔离的验收租户和唯一可写的 Worker，可用采集子命令生成事件文件。先隔离其他持有同一目标写权限的 Worker 和云端客户端，再在候选 API 提交一个仍处于 `queued` 的开机或关机操作。策略版本须与干净源码构建的候选 API、Worker 一致。腾讯云 CVM 使用 `2017-03-12`，阿里云 ECS 使用 `2014-05-26`，华为云 ECS 使用 `v1`。

```sh
CLOUD_MANAGER_WORKER_TENANT=TENANT cloud-manager worker receipt-witness TENANT PROJECT OPERATION \
  --policy release-policy.json --case tencent-start-after-disconnect > observer-trace.json
```

采集子命令沿用 Worker 的数据库、凭据、预算和范围配置，并在启动前核对候选 API 上的待执行操作。使用 `short` 或共享执行池。队列领取、租约接管和事务内过期处理均限定到批准的租户和操作 ID。适配器仅为匹配租户、项目、操作、厂商、账号、地域、动作及实例的任务记录 HTTP 请求与响应。它在解析到有效厂商回执后丢弃一次回执，Worker 按未知结果继续只读确认。请求摘要取厂商、地域、API 版本、厂商动作与脱敏业务载荷按换行连接后的 SHA-256，回执摘要取回执标识原始字节的 SHA-256。

确认操作结案后，在策略窗口结束前正常停止采集 Worker。命令在退出时输出完整事件。没有受理回执、没有后续读回、重复派发或到期时，命令失败。改用独立出口观测可覆盖其他 Worker 或客户端的出站请求，并可验证网络层断连。本机子命令只覆盖被观测 Worker 中选定操作的适配器调用。

观测器用独立私钥签名报告原始字节。将 64 字节二进制分离签名放入归档，并在审阅人签名的用例条目中将其登记为 `receipt_loss_witness_signature`，填写相对路径和 SHA-256。报告上限为 16 KiB。签名完成后保留文件原字节。OpenSSL 3 可用以下命令生成分离签名。

```sh
openssl pkeyutl -sign -rawin -inkey observer-private.pem \
  -in receipt-observer.json -out receipt-observer.sig
```

门禁同时核对签名和在线事件。必须只有一次写入，顺序为平台派发登记、观测器发出请求、厂商受理、丢弃回执、平台登记回执未知、只读请求、读回目标电源状态、平台结案。开机读回 `running`，关机读回 `stopped`。同一厂商账号和地域的回执摘要只能覆盖一个用例。通过结果记录在 `receipt_loss_witness.passed`。观测到的厂商事实由策略批准的独立观测器签署。

### 三云实例生命周期联合验收

在 `verify-release` 的批准策略中启用 `require_api_revision` 和 `require_worker_revision`，并提供 `instance_lifecycles`。腾讯云 CVM、阿里云 ECS 和华为云 ECS 各至少提供一组。每组填写唯一 `name`、预先选定的独立数据盘 `data_volume_id`，以及八个 `cases` 名称。名称引用同一策略里已批准的成功用例。以下展示腾讯云的一组，完整策略同时包含阿里云和华为云的组。

```json
{
  "name": "tencent-instance-lifecycle",
  "data_volume_id": "disk-example",
  "cases": ["tc-create", "tc-attach", "tc-detach", "tc-stop", "tc-start", "tc-reboot", "tc-stop-for-cleanup", "tc-retire"]
}
```

依次执行创建、挂盘、卸盘、关机、开机、重启、清理前关机和清理。每一步成功结案后再提交下一步。每组固定同一云账号和地域，各用例分别批准 `provider_api_version`。腾讯云清理使用 `retire-instance`。阿里云和华为云可按独立批准的保盘策略选择 `delete` 或 `retire-instance`。用例始终遵守来宾文件系统卸载、系统盘及实例保护要求。 [实例变更与清理](../resources/instance-and-network-changes.md)

实例 ID 尚未分配时，用例在顶层填写 `resource_kind: "instance"` 并省略 `target`。门禁用创建结果中的实例 ID 锚定后续操作，挂卸盘复用批准的数据盘。每组至少一个 `start` 或 `stop` 用例设置 `require_receipt_loss_readback`，保留写入回执丢失和只读结案记录。

为动态实例启用独立观测器签名时，预先批准该用例的 `receipt_loss_witness_public_key`，继续省略 `target`。调用 `worker receipt-witness` 和 `operations build-receipt-witness` 时均传入 `--lifecycle-progress progress.json`。文件使用下文的进度格式，填写当前策略摘要，并按顺序列出见证用例之前的全部用例及实际操作 ID。文件的最后一条是见证用例之前的操作。命令会从候选 API 重新验证这些步骤的结案、实例、数据盘和顺序，再将本次见证绑定到创建步骤分配的实例。

三云实例变更放量策略在顶层启用 `require_instance_lifecycle_provider_witness`。启用后，每组至少有一个回执丢失用例预先批准独立观测公钥。准备和验证发布证据时，逐组核对观测签名、回执摘要和实际创建实例。任一组缺少已核验见证，联合验收失败。报告在每组的 `provider_witness_case` 中标明通过签名核验的用例。历史策略可以继续按原来的账本回查规则验证。

#### 查询下一项批准操作

使用项目只读凭据查询单组进度。首次把 `progress.json` 设为 `{"version":1,"steps":[]}`，后续填入报告的 `policy_sha256`，并按批准顺序登记每个已发起用例的 `{"case":"tc-create","operation_id":"实际操作 ID"}`。待审批或执行中的操作也登记为当前最后一项。

```sh
cloud-manager operations instance-lifecycle-progress lab compute \
  --policy approved-policy.json --lifecycle tencent-instance-lifecycle \
  < progress.json > lifecycle-progress.json
```

`ready` 时，`next` 提供批准的动作、账号、地域、厂商 API 版本和命令名称。创建成功后，后续操作使用该实例和策略指定的数据盘。卸盘会标记需要来宾卸载确认，清理会给出对应预览命令，开关机用例会标记是否要求回执丢失后的只读回查。`next.require_receipt_loss_witness` 为真时，在派发前准备独立观测。填写现有操作要求的最新资源版本、创建参数或确认字段后再提交。

如果提交后连接断开，使用原提交主体的凭据和 `next.idempotency_key` 回查 PostgreSQL 主库，再将返回的 `id` 登记到 `progress.json`。

```sh
cloud-manager operations get-receipt lab compute --idempotency-key "$IDEMPOTENCY_KEY"
```

对应 API 为 `GET /v1/tenants/{tenant}/projects/{project}/operations/by-idempotency-key`，通过单个 `Idempotency-Key` 请求头接收原键。`200` 返回已提交操作的 `id`、当前 `status` 和 `created_at`。`404` 表示这次主库读取时没有可见记录，原提交仍可能在执行。需要重试时使用原键、原请求体和原资源版本。副本或账本不可读返回 `503`，此时从主库恢复读取。该查询只覆盖项目操作账本，签名归档仍需独立采集各项用例要求的回执和观测证据。

命令核对候选构建、当前放量及已完成步骤。生成下一项前复查账号凭据和恢复代次。`waiting_for_window` 或 `waiting_for_operation` 时等待当前状态推进。错目标、冻结、放量规则关闭、凭据代次变化、操作待复核，或窗口关闭时仍有步骤未执行，都会报告 `blocked` 和问题编号。`complete` 表示本组的账本步骤已核对，可继续归档现场证据并交审阅人签名。查询命令只读取 API，实际操作仍通过现有提交和审批入口执行。

签名归档沿用各项用例原始结果及回退材料。门禁核对每步候选构建、在线事件顺序、一次派发及厂商观测结案。退役用例还核对系统盘标识及其归属版本，并要求系统盘与测试数据盘不同。报告在 `instance_lifecycles` 中列出每组实例、数据盘、通过步数和回执丢失用例。失败时附首个未通过用例和问题编号。现场人员还需核对真实厂商证据、数据盘保留和恢复记录。

### 三云实例变配放量

腾讯云、阿里云和华为云的 `resize-instance` 成功用例启用 `require_rollout_coverage` 时，必须在批准策略中提供 `instance_resize`。填写 `current_type`、`target_type`、`receipt_source`，并用 `target` 固定实例 ID 与 `resource_kind: "instance"`。同时固定厂商 API 版本，启用 `require_api_revision` 和 `require_worker_revision`。`receipt_source` 使用 `native` 验证原生响应回执，或使用 `audit` 验证从云审计恢复回执。分别用实际结案的新操作验收，两种路径可以使用不同测试实例。

按同一厂商、账号、地域、API 版本、原规格和目标规格登记 `native` 与 `audit` 两个成功用例。`check-release-plan` 在联系候选 API 前校验配对。对于每条已启用的变配规则，签名前后的门禁均要求每对各有一笔已验证操作，且操作的放量策略与凭据代次匹配主库当前快照，派发时间晚于最近一次恢复解冻。缺失一类当前证明时，部分覆盖会报告 `rollout_resize_receipt_source_unverified` 及需补证的用例。

在获批沙箱的同一观测窗口内采集全部变配写入和目标规格回读。用项目只读凭据生成该用例的 `raw_result`，再由审阅人随放量证据签名。

候选构建的定向 Worker 可以生成 `resize-observer.json`。先提交并独立批准变配，再让该 Worker 领取指定任务，避免普通 Worker 抢先派发。它沿用变配 Worker 的数据库和厂商凭据配置，使用 `long` 或共享池。命令先比对候选 API 与连接的主库，再等待结案并自动退出。`native` 保存原生回执摘要。`audit` 在收到完整回执后模拟业务侧回执丢失，华为云保留审计关联请求 ID。超时、进入待复核或关联失败时命令返回错误，不输出证据。此方式覆盖指定 Worker 的实际请求，其他进程的写入次数由独立出口观测或厂商原件核对。

```sh
CLOUD_MANAGER_WORKER_TENANT=lab CLOUD_MANAGER_WORKER_POOL=long \
  cloud-manager worker resize-witness lab compute "$OPERATION_ID" \
  --policy approved-policy.json --case huawei-resize-audit > resize-observer.json
```

```sh
cloud-manager operations build-resize-evidence lab compute \
  --policy approved-policy.json --case huawei-resize-audit \
  < resize-observer.json > resize-raw-result.json
```

`resize-observer.json` 使用版本 `1`，上限为 16 KiB。顶层填写 `policy_sha256`、`case`、`operation_id`、`provider`、`account`、`region`、`asset_id`、`provider_api_version`、`current_type`，以及覆盖账本派发至结案的 `observed_from` 和 `observed_until`。`writes` 数组登记窗口内的全部变配写入，每项填写 `target_type`、`provider_receipt_sha256`、`requested_at` 和 `provider_accepted_at`。`readback` 填写 `instance_type`、`power_state`、`receipt_source` 和 `observed_at`。时钟使用 UTC 并保持同步，回执仅保留 SHA-256 摘要。命令读取候选 API 上的实际操作及分页事件，验证目标、候选版本、独立审批、单次派发、终态和现场时间。严格放量还复核当前放量与凭据代次及最近解冻时间。命令只读，任何核验失败均不给出归档结果。

设置 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向独立 PostgreSQL 后，可用三家厂商的 TLS 夹具验证同一份严格策略、同一项目及同一批准窗口内的六条变配证据。用例核对计划、定向采证、待签归档、验签和规则换代后拒绝旧证据。签验在批准窗口结束后读取主库。

```sh
go -C reference/with-cloud-manager test -race -count=1 -timeout=120s \
  ./app/integration/cloud -run '^TestAcceptancePriorityCloudResizeSignedRollout$' -v
```

输出 JSON 与 `prepare-release-evidence`、`verify-release` 共用以下合同。

| 字段 | 记录内容 |
| --- | --- |
| `version`、`policy_sha256`、`case` | 格式版本 `1`、批准策略完整文件的 SHA-256、用例名称。 |
| `operation_id`、`provider`、`account`、`region`、`asset_id`、`provider_api_version` | 与本次操作相同的标识和作用域。 |
| `current_type`、`target_type`、`receipt_source` | 与策略匹配的原规格、目标规格和回执来源。 |
| `provider_receipt_sha256` | 最终厂商请求 ID 或任务 ID 的原始 UTF-8 字节的 SHA-256。华为云填写恢复后实际任务 ID 的摘要。 |
| `write_attempts`、`requested_at`、`provider_accepted_at`、`observed_at` | 现场覆盖完整写入窗口的次数，以及首次请求、厂商受理、读回目标的 UTC 时间。只允许一次写入。 |
| `power_state` | 腾讯云填 `running`。阿里云和华为云填 `stopped`。 |

使用同步时钟采集厂商写入、审计和实例回读。保留原件供审阅人核对，归档证据 JSON 只记录回执摘要，不包含关联令牌、会话字段或原始请求。`prepare-release-evidence` 和 `verify-release` 都会核对在线审批、候选版本、一次派发、观测、终态、回执来源和摘要。旧成功记录缺少审计恢复终态原因时无法用于 `audit` 用例。现场仍需以厂商记录确认审计关联和实际写入次数。

### Kubernetes 工作负载滚动重启发布证据

对腾讯云 TKE、阿里云 ACK、华为云 CCE 分别执行。批准策略设置 `require_api_revision: true` 和 `require_worker_revision: true`。每条 `restart-workload` 用例在 `workload_restart` 固定 `cluster_id`、`kind`、`namespace`、`name`、`uid`、字符串格式的 `generation`、`replicas` 和 `/version` 返回的 `kubernetes_git_version`。`provider_api_version` 填厂商集群盘点报告的版本。每个厂商、账号、地域、集群、工作负载类型和版本组合须有成功用例。

自建 Kubernetes/K3s 按每个站点执行同样的流程。`provider_api_version` 与 `workload_restart.kubernetes_git_version` 使用同一完整 `gitVersion`，包括 K3s 后缀。操作受理和只读采证须在该版本内完成。

在批准窗口内刷新厂商集群盘点和工作负载快照，由项目操作员提交重启，再由独立审批人批准。成功后用候选构建执行[只读采证命令](../resources/kubernetes.md#核对滚动重启的发布证据)。将报告的相对 `path` 和 `sha256` 写入对应签名记录的 `workload_restart`，每项成功用例独立归档。操作关联由工作负载标记与账本提供，签名记录的 `provider_request_id` 留空。

发布门禁从部署的 API 读取操作详情及事件，核对指定构建、审批事件、单次派发、成功终态、操作标记与控制器和 Pod 收敛，并核对签名报告中的受理绑定和两个版本来源。诊断见 `cases[].workload_restart` 与 `cases[].issues`。审阅人在签名前核对实际厂商环境、应用探针、原始结果与回退记录。

### 自建 Kubernetes CronJob 调度发布证据

在每个待放量的站点为暂停和恢复分别配置 `set-cronjob-suspension` 用例。厂商使用 `kubernetes-site`，`provider_api_version` 写入站点的完整 `gitVersion`。启用 `require_api_revision` 和 `require_worker_revision`，并在批准窗口开始后刷新站点盘点。每项用例的 `cronjob_suspension` 固定 `cluster_id`、`uid`、`namespace`、`name` 和显式布尔值 `suspended`。

在批准策略的 `cronjob_suspension_pairs` 中为每个验收对象声明一组配对，`pause_case` 和 `resume_case` 引用对应的用例名。启用配对后，每个成功的 CronJob 调度用例须恰好属于一组。仍可在单次动作验收中独立验证一份报告。

```json
{
  "cronjob_suspension_pairs": [
    {"name": "development-nightly", "pause_case": "nightly-pause", "resume_case": "nightly-resume"}
  ]
}
```

等待暂停的成功事件后，先用候选二进制执行 `verify-cronjob-suspension` 并归档，再刷新快照、提交并审批恢复，最后归档恢复报告。每项成功用例的签名记录须包含各自的 `cronjob_suspension.path` 和 `sha256`。待签归档只填写相对路径时，准备命令会计算摘要。门禁核对归档摘要、候选构建、作用域、受理意图、独立审批、单次派发、终态指纹和实时状态。采证须从操作终态起在批准窗口内完成。

配对门禁要求相同账号、地域、集群、Kubernetes 版本及 CronJob 身份。恢复受理须晚于暂停采证完成，恢复审批事件须排在暂停终态之后。恢复使用新的工作负载快照，受理代次须等于暂停报告中的集群代次，凭据与归属版本须保持一致。配对结果见暂停用例的 `cases[].cronjob_resume`，待签归档准备与正式验签使用同一检查。

现场演练还需记录成功写入后断开响应、撤下写凭据后依靠只读身份结案，以及暂停和恢复各自的真实写入次数。写入故障演练步骤及测试数据见 [CronJob 审批与持久执行](kubernetes.md#验证-cronjob-审批与持久执行)。

### 自建 Kubernetes 节点驱逐验收

为每个待放量站点选择专用验收节点和允许迁移的工作负载。先记录初始资产快照、应用健康和 PDB，再禁用调度、预检并独立审批。用站点实际运行的 Kubernetes 或 K3s 版本验证驱逐后原 UID 消失、新副本就绪和 PDB 仍满足。至少演练一次 PDB 延迟或丢失写响应后的恢复，采集应用探针、原始结果和恢复调度记录。

批准策略设置 `require_api_revision: true` 和 `require_worker_revision: true`。选择 `provider: kubernetes-site` 与 `action: drain-node`，将 `/version` 的完整 `gitVersion` 填入 `provider_api_version`。在 `node_drain` 中固定 `cluster_id`、节点 `uid`、`name` 和已批准的 `plan_fingerprint`。每个账号、站点、集群、节点及版本组合须有对应的成功用例。

成功后、恢复调度前，运行[只读采证命令](../resources/kubernetes.md#审批并执行节点驱逐)。在签名记录的 `node_drain` 填报告的相对 `path` 和 `sha256`，`asset_id` 填集群锚点 UID，`provider_request_id` 留空。采证要求每个获批 Pod 都经过持久化派发且已观测离开。门禁对照部署 API 的操作详情、审批、Worker 派发及成功事件、逐 Pod 步骤与两个版本来源。诊断见 `cases[].node_drain` 与 `cases[].issues`。应用探针和恢复调度证据由审阅人在签名前核对。

### Redfish 事件送达验收

应用 `0333`、`0334`、`0335`、`0359` 和 `0360`，更新 API、控制器及 CLI。在批准的发布窗口内，用候选构建先采集 [Redfish 硬件报告](../virtualization/bare-metal.md#版本与物理系统核验)，再让站点实际投递新事件，并执行 [事件送达核验](../virtualization/bare-metal.md#核验事件送达和盘点完成)。保留首次受理批次的完整 JSON 正文，不含 HTTP 认证头。送达延迟以首次符合条件的调度盘点完成时间计算。

在现有发布策略启用 `require_api_revision`，并按每个账号、站点和投递主体添加一条 `redfish_event_deliveries`。设置 `name`、`account`、`site`、`principal`、`service_uuid`、`system_uuid`、`redfish_version`、`bmc_firmware_versions` 及设备提供的 `bios_version`。将 `schedule_id`、`credential_revision` 和 `source_revision` 写作十进制字符串。用整数 `max_scan_latency_seconds` 固定从事件受理到盘点完成的最长时间。

只读站点可以在发布策略和待签记录中使用 `"cases": []`，并提供至少一条有效的 `redfish_event_deliveries`。这种验收使用项目管理员服务令牌，只读取送达回执，适用于无需测试 BMC 写操作的站点。只有操作用例才能满足 Worker 版本或写入放量覆盖要求。

待签记录使用同名 `redfish_event_deliveries` 条目，分别在 `delivery`、`verification` 和 `hardware` 给出原始事件、送达报告和硬件报告的相对路径。`operations prepare-release-evidence` 补齐摘要并读取主库送达回执，通过后由独立审阅人签名。`operations verify-release` 再次核对候选 API、当前授权、回执摘要、设备与固件绑定及扫描证据。主库回执不可验证时报告 `redfish_event_delivery_live_receipt_unverified`，与归档不符时报告 `redfish_event_delivery_live_receipt_mismatch`。门禁按接收端对 Redfish JSON 的同一序列化规则重新计算 `delivery_sha256`。旧回执缺少该摘要时，使用新事件验收。审阅人仍须对照站点实际的 BMC 或转发器日志核实投递来源。

### Redfish 裸金属电源验收

先执行 `cloud-manager migrate` 应用 `0319_redfish_power_evidence`，升级 API 和 Worker。该迁移为之后写入的 Redfish 开关机事件保存回执状态。此前的事件保留原样，发布门禁需要用新的验收操作采证。

对每个准备放量的设备和动作，使用批准的 BMC 站点、只读采证身份与独立审批人。在提交前用 [`verify-redfish-hardware`](../virtualization/bare-metal.md#版本与物理系统核验) 采集起始状态。独立审批并等待操作成功后，再采集同一设备的结束状态。两次报告均使用候选构建，主机、采证进程和 API 使用同步时钟。验收窗口内保留 BMC 审计或受控代理的实际写入记录、负载档案、访客健康检查及恢复记录。回执丢失用例应确认首次写入已到达 BMC，且只有响应返回路径被中断。

在批准策略启用 `require_api_revision` 和 `require_worker_revision`。将厂商设为 `redfish`，动作设为 `power-on-bare-metal` 或 `shutdown-bare-metal`。用例的 `target` 指定 `resource_kind: bare-metal` 与物理系统 UUID。将现场报告的 `redfish_version` 填入 `provider_api_version`，将服务 UUID、BIOS 版本（设备提供时）和按报告排序的固件版本填入 `redfish_power.service_uuid`、`redfish_power.bios_version` 和 `redfish_power.bmc_firmware_versions`。成功用例用 `redfish_power.dispatch_outcome` 区分 `accepted` 与 `receipt-lost`。失败用例可设置 `expect_no_dispatch: true`，省略 `dispatch_outcome`，并与同设备、版本和动作的成功用例一起验证。

成功用例的待签记录在 `redfish_power.before` 和 `redfish_power.after` 各填报告的相对 `path` 与 `sha256`。填入物理系统 `asset_id`，留空 `provider_request_id`。门禁核对签名、同一套设备和凭据绑定、电源状态确实改变、当前归属、独立审批、单次派发、回执状态与终态。设备已经处于目标状态时，仍可正常完成只读对账，账本标记 `power_already_in_state`，该记录不得用于证明写入。诊断见 `cases[].redfish_power` 和 `cases[].issues`。实际写入次数和访客关机结果由审阅人在签名前对照原始记录。

### Redfish 一次性 PXE 验收

执行 `cloud-manager migrate` 应用 `0320_redfish_pxe_evidence`，升级 API 和 Worker。为 `stage-bare-metal-pxe` 与 `cancel-bare-metal-pxe` 分别采集新操作。两次 [硬件采证](../virtualization/bare-metal.md#版本与物理系统核验) 都应来自同一台处于关机状态的设备。配置时 `boot_override` 从 `disabled` 变为 `once-pxe`，撤销时顺序相反。一次性覆盖由 Redfish 设备在成功启动后消费，采证须在另行发起开机前完成。 [DMTF Redfish 数据模型](https://redfish.dmtf.org/schemas/DSP0268_2026.1.html)

批准策略沿用裸金属电源的设备、构建和版本字段，改用 `redfish_pxe` 指定服务 UUID、固件及回执预期。签名记录在 `redfish_pxe.before` 和 `redfish_pxe.after` 分别绑定报告相对路径和 SHA-256。门禁核对独立审批、单次派发、回执类别、关机状态与实际覆盖位变化。设备已满足目标状态、强 ETag 被拒、持续覆盖和缺失启动态均不能替代成功写入证据。诊断见 `cases[].redfish_pxe`。在签名前对照 BMC 或隔离测试代理的原始记录，确认每次成功变更恰好发出一次带 `If-Match` 的 PATCH，并验证配置撤销与原有启动顺序。

### Redfish 裸金属部署验收

在同一批准窗口安排两条成功用例。先按 [一次性 PXE 验收](#redfish-一次性-pxe-验收) 记录配置操作及前后报告。完成 PXE 采证后，为部署开机另采一份开机前报告，再提交开机、登记部署并完成独立审批。开机后采集同机上电且一次性覆盖已解除的报告。安装器在部署到期前通过项目 API 提交安装结果和证据摘要。

开机用例使用 `action: power-on-bare-metal` 和 `redfish_deployment`。沿用同一设备的 Redfish、BIOS 与固件版本字段，在 `redfish_deployment` 内增加 `stage_case`、`deployment_id`、`image_sha256` 和 `installer_id`。每条配置用例只能关联一个部署。待签记录在 `redfish_deployment.before`、`redfish_deployment.after` 和 `redfish_deployment.installation` 填入报告及安装证据原件的相对路径与 SHA-256。安装文件摘要必须与安装器提交的 `evidence_sha256` 一致。

门禁从主库 API 读取两项操作和实际安装回执，核对同机、同版本和同代次，并检查配置、采证、开机审批、单次派发及安装回报的顺序。失败、过期、归属变化、镜像或安装器错配均会阻止通过。诊断见 `cases[].redfish_deployment`。签名前由现场审阅人核对安装原件、实际镜像和隔离网络记录。

### Kubernetes 工作负载扩缩容发布证据

`scale-workload` 用例须在批准策略中指定实际的 `provider_api_version`，并填写 `workload_scale`。以下示例批准在某个集群中将指定 Deployment 从 0 调整为 4。每个已批准的厂商、账号、地域、版本、父集群和工作负载类型组合都须有通过门禁的成功用例。

```json
{
  "name":"payments-scale",
  "provider":"tencent-cvm",
  "account":"tencent-lab",
  "region":"ap-guangzhou",
  "action":"scale-workload",
  "expected_status":"succeeded",
  "provider_api_version":"1.30.4",
  "workload_scale":{
    "cluster_id":"cls-example",
    "namespace":"checkout",
    "kind":"Deployment",
    "name":"payments",
    "uid":"fixture-approved-uid",
    "current_replicas":0,
    "replicas":4
  }
}
```

在签名证据中将 `asset_id` 填为父集群 ID。门禁从项目操作详情核对父集群、工作负载 UID、命名空间、类型、名称及两个副本数。成功用例须记录一次派发和 `workload_scale_observed` 回读结论。准备待签归档和正式验签都会核对事件账本中的待审批、独立批准入队、派发和成功结案顺序，以及这些事件与操作 ID 对应的指纹。审批缺失、顺序错误或指纹不符会报告 `workload_scale_lifecycle_unverified`。归档中仍须保留独立的厂商原始结果、API 版本及回退证据供审阅人签验。

缩至零的用例明确填写 `"replicas": 0` 和原正副本数，并使用支持该动作的 [Worker 配置](../resources/kubernetes.md#缩至零副本及恢复运行)。受理及回读条件与正副本用例一致，可把从零恢复至原副本数的操作独立归档。

#### 将 Pod 停运及恢复纳入签名验收

自建 Kubernetes/K3s 的每项预期成功的 `scale-workload` 用例都必须提供收敛报告。托管集群可通过批准策略的 `require_workload_convergence` 启用同一检查。策略须启用 `require_worker_revision` 和 `require_api_revision`。每项需要收敛证据的用例先等到终态事件，再使用同一候选构建执行 `verify-workload-convergence`。将通过的报告归档，在对应签名记录的 `workload_convergence` 中填写相对 `path` 和 `sha256`。准备待签归档时可只填写路径，由命令计算摘要。缩至零后先采集该用例的报告，再恢复，并为恢复操作单独采集报告。 [只读核对命令](../resources/kubernetes.md#核对-pod-停运与恢复)

门禁绑定候选构建、操作 ID、项目、厂商账号、地域、集群、工作负载 UID、期望副本数、受理时的快照和授权代次。它要求版本 2 报告，核对版本盘点时间、终态事件、观测窗口、Pod 数量和控制器副本计数。StatefulSet 恢复还须提供当前版本已收敛及 Pod 已更新的证据。升级前签发的版本 1 报告需用当前候选构建重新采集。诊断见 `cases[].workload_convergence`。现场审阅应核对厂商原始结果、应用探针和回退记录。账号凭据或归属在采集前发生变化时，重新安排用例并取得新证据。

自建 Kubernetes/K3s 的版本 2 报告还须提供 `kubernetes_git_version`，与批准的 `provider_api_version` 完全一致，包括 K3s 后缀。采集在读取控制器和 Pod 前后分别检查实际版本。缺少此字段的自建站点旧报告需要重新采集。签名门禁会以 `workload_convergence_live_version_unverified` 标明缺失或错配。

#### 将缩至零与恢复绑定到同一次演练

在已启用 `require_workload_convergence` 的批准策略中设置 `require_workload_zero_restore: true`。每个预期成功的缩至零用例都必须在 `workload_scale.restore_case` 填写一个独立恢复用例的 `name`。恢复用例指定同一厂商、账号、地域、Kubernetes 版本、集群、命名空间、类型、名称和 UID，填写 `current_replicas: 0`，将 `replicas` 设为停运前的副本数。单个恢复用例只可对应一次停运。在仍启用 `require_workload_convergence` 的策略内，也可以仅为指定的缩至零用例填写 `restore_case`。

先归档缩至零的 Pod 观测报告，再提交恢复申请。恢复用例须使用新的受理快照，并保持凭据和归属代次一致。完成恢复后采集第二份 Pod 观测报告。门禁根据签名报告和当前只读操作账本核对两次操作的顺序，以及恢复时已推进的工作负载代次。配对结果在缩至零用例的 `cases[].workload_restore` 中列出恢复用例和操作 ID。 [Kubernetes 对象代次](https://kubernetes.io/docs/reference/kubernetes-api/definitions/object-meta-v1-meta/)

#### 将扩缩容权限预检纳入签名验收

先应用 `0264_workload_scale_admission` 并升级 API 副本。已受理操作保留原有意图，新申请的详情增加 `workload_scale_admission`，记录提交时的工作负载快照、盘点所得 Kubernetes 版本、凭据代次和归属版本。

批准策略设置 `require_workload_access_preflight: true`，并启用 `require_api_revision`、`require_worker_revision`。每个预期成功的 `scale-workload` 用例须使用同一候选构建及 Worker 私有配置执行[扩缩容权限预检](../resources/kubernetes.md#扩缩容前核对-worker-权限)。在对应签名记录中填写 `workload_access_preflight`，值为报告的归档相对 `path` 和 `sha256`。每项成功用例使用自己的报告。

发布门禁验证归档摘要、候选构建、租户项目、厂商账号、地域、集群与工作负载目标，以及申请前后的账本关联。报告中的厂商盘点版本须同时匹配策略的 `provider_api_version` 和操作详情中的受理版本。盘点时间和预检时间须在批准窗口内，盘点先于或等于预检，预检完成须早于操作受理。快照、凭据代次或归属版本发生变化时，使用当前状态重新预检再申请。诊断记录在 `cases[].workload_access_preflight`。审阅人签名前需核对目标环境的原始报告，成功用例还需通过派发、回读及回退验收。

每个 `kubernetes-site` 成功扩缩容用例都需要该预检报告，并启用 `require_api_revision` 和 `require_worker_revision`。报告的 `kubernetes_git_version`、盘点版本、策略的 `provider_api_version` 和受理版本都使用同一个完整字符串，包括 K3s 后缀。旧报告缺少实时版本或版本不符时，门禁报告 `workload_access_preflight_live_version_unverified`。

#### 验证 HPA 托管目标在派发前被拒绝

在同一厂商、账号、地域、集群、工作负载类型和版本的成功用例之外，可添加一条 HPA 拒绝用例。在批准策略中启用 `require_api_revision` 和 `require_worker_revision`，将本用例设为 `expected_status: "failed"`、`expect_no_dispatch: true`，并在 `workload_scale` 中保留完整目标和副本数，再设置 `require_hpa_block: true`。

门禁必须读到从待审批到已排队的事件、`workload_scale_managed_by_hpa` 的操作结论，以及失败事件中同一原因和批准的 Worker 提交。事件指纹覆盖这两项证据。派发次数须为零，且无回放或厂商回执。缺少列表权限、操作撤回或其他原因造成的失败不能满足本用例。审阅人仍需签验归档中的 HPA 配置、目标标识、批准窗口和现场原始结果。缺失原因、审批、事件或版本分别报告 `workload_hpa_block_reason_unverified`、`workload_hpa_approval_unverified`、`workload_hpa_preflight_event_unverified` 或 `workload_hpa_worker_revision_unverified`。

先应用 `0261_workload_hpa_preflight_evidence` 并升级 API 读取端，再升级 Worker。来自干净提交的 Worker 会在拒绝时原子写入 `preflight_evidence`。采集使用升级后的新操作。既有事件保留原指纹。

#### 将订阅隔离证据纳入扩缩容发布

在批准策略中同时设置 `require_workload_isolation: true` 和 `require_api_revision: true`。每个预期成功的 `scale-workload` 用例须填写 `workload_scale.isolation_manifest_sha256`，取独立批准的[订阅隔离清单](kubernetes.md#目标环境-kubernetes-订阅隔离联合验收)原始文件字节的 SHA-256。也可只给选定的成功用例填写该摘要，此时同样须启用 API 构建核验。

在该用例的签名证据中填写 `workload_isolation`。其中 `manifest` 指向批准清单，`dispatch_log` 指向控制器 NDJSON，`fault_result` 指向故障注入的现场原始记录。三项均使用归档相对 `path` 和 `sha256`。清单上限为 2 MiB，其余两项各为 16 MiB。审阅人签名前核对现场记录中的断连方式、实际影响、厂商版本和解除时间。门禁验证原始记录的签名绑定和摘要，并从日志和只读 API 独立复算隔离结果。

批准清单的 `kubernetes_version` 须等于扩缩容用例的 `provider_api_version`。清单须绑定同一租户、项目、云厂商、受影响账号、集群及地域，预期工作负载集合须包含扩缩容目标的命名空间、类型、名称和 UID。故障开始至恢复期限须处于批准的发布窗口内。通过操作账本核验后，门禁复算故障窗口内健康集群的观测和受影响集群的已提交失败轮次，再复算期限内的恢复快照并读取指定 API 构建的当前状态。结果记录在 `cases[].workload_isolation`。任一核验失败，该用例无法用于放量覆盖或恢复验收。

清单中的 `api_revision` 和 `controller_revision` 均须等于批准的发布提交。批准窗口内两条计划的领取及已确认轮次缺少版本或来自其他版本时，门禁返回 `workload_isolation_controller_revision_unverified`。滚动部署完成后再采集这一窗口的证据。

清单还须指定 `cluster_version_observed_since`，时间不得早于发布窗口起点或晚于故障开始。进入故障窗口前先盘点两个集群。成功轮次和当前状态记录盘点得到的版本及观测时间。公有云两处均匹配 `kubernetes_version`。自建站点在 `healthy_account` 下核对 `healthy_kubernetes_version`，在受影响账号下核对 `kubernetes_version`。观测时间均须达到批准下限。历史证据缺失、过期或版本不同会触发 `workload_isolation_cluster_version_unverified`。当前健康或受影响集群不匹配时，证明分别报告 `healthy_cluster_version_unverified` 或 `affected_cluster_version_unverified`。

三云集成测试可在隔离 PostgreSQL 上执行。将同一提交构建的 `cloud-manager` 传入测试，使订阅控制器以独立进程运行。该测试使用厂商协议夹具，真实厂商沙箱应采集各自的签名归档。

```sh
CLOUD_MANAGER_TEST_DATABASE_URL="$TEST_DATABASE_URL" \
  CLOUD_MANAGER_TEST_WORKLOAD_CONTROLLER_BINARY=/absolute/path/cloud-manager \
  go -C reference/with-cloud-manager test -count=1 -timeout=90s -parallel=3 \
  ./app/integration/cloud -run '^TestAcceptancePublicCloudWorkloadIsolationEvidence$' -v
```

### 核对当前三云放量范围

在启写规则配置完成后、提交演练操作前，使用批准策略核对候选环境。

```sh
cloud-manager operations check-release-plan lab compute \
  --policy approved-policy.json > release-plan-check.json
```

策略须启用 `require_rollout_coverage` 和 `require_api_revision`，并包含至少一项三云成功用例。命令通过与批准策略匹配的 `CLOUD_MANAGER_API_URL` 和只读项目凭据读取主库放量快照。可在批准窗口开始前运行，要求命令和候选数据库的时间与读取区间相差至多 30 秒，且批准窗口尚未结束。

每项三云成功用例都需匹配已启用的厂商、账号、地域和动作。镜像复制同时匹配两端的定向规则。缺少规则时，`rollout_rule_not_enabled` 给出对应的用例名。存在额外启用规则时，`rollout_rule_unplanned` 给出实际启用的范围。报告还记录策略摘要、候选 API 版本、数据库时间、恢复代次、账号策略和凭据版本。任一检查失败返回非零。

开启 `require_rollout_preflight_coverage` 后，可在实际云写入前把已完成的厂商只读预检一起核验。按下列格式保存索引，其中各批条目可原样用于演练后的签名归档。

```json
{
  "version": 1,
  "policy_sha256": "<批准策略的 SHA-256>",
  "cloud_preflight": [
    {
      "name": "compute-preflight",
      "manifest": {"path":"preflight/manifest.json","sha256":"<批准清单的 SHA-256>"},
      "report": {"path":"preflight/report.json","sha256":"<预检报告的 SHA-256>"}
    }
  ]
}
```

```sh
cloud-manager operations check-release-plan lab compute --policy approved-policy.json \
  --preflight-index preflight-index.json --artifacts ./archive > release-plan-check.json
```

报告须在批准窗口内完成，且结束时间不晚于本次主库快照。命令核对已批准的全部批次、候选构建、凭据绑定和恢复代次，并按用例的 `target.resource_kind` 或顶层 `resource_kind` 检查资源覆盖。缺少类型时报告 `rollout_preflight_kind_unverified`。镜像复制分别检查源端和目标端的 `image`。结果记录在 `rollout_preflight_verified` 与 `cloud_preflight`，缺项报告对应的用例、账号和地域。未传入预检索引时仅运行规则核对。演练结束后运行 `verify-release`，核对实际派发、收敛结果和签名归档。

传入预检索引并通过归档和规则检查后，`check-release-plan` 在返回通过前复核放量规则和站点账号绑定。窗口已关闭、候选 API 版本变化、最新读数不可用或规则与账号绑定发生变化时，命令返回失败，`rollout_preflight_verified` 为 `false`，原因记录在 `issues`。成功报告的 `as_of` 使用最终放量快照时间。

`require_rollout_coverage` 与 `require_api_revision` 一起启用。`verify-release` 使用同一只读项目凭据，读取 `/v1/tenants/{tenant}/projects/{project}/operation-rollout`。快照覆盖腾讯云、阿里云和华为云当前启写的项目自有账号及可写共享账号，采用数据库时间。API 在读取授权和账号状态前确认 PostgreSQL 连接已退出备库恢复模式。连接到热备时返回 503，核验报告 `rollout_snapshot_unverified`。项目上限为 128 个账号、4,096 条规则。超出时 API 返回 422，核验失败。

每条生效规则都须对应通过核验的成功用例，按厂商、账号、地域、动作精确匹配。操作的 `rollout_binding` 须同时匹配当前策略版本和凭据版本，事件账本须有唯一的首次派发记录。未登记策略的启写账号返回 `rollout_allowlist_missing`。已显式冻结的账号允许保留零条规则。未覆盖的规则返回 `rollout_scope_unverified`，缺少或不匹配的版本返回 `rollout_revision_unverified`。用例缺少唯一派发时返回 `rollout_dispatch_unverified`。

快照和 `rollout_coverage` 一并返回全局恢复代次、冻结状态和本代次的解冻时间。恢复冻结期间，严格放量核验返回 `rollout_recovery_frozen`。解冻后，只有首次派发时间严格晚于解冻记录的用例能覆盖生效规则。历史用例仍可核验终态并作为恢复归档。证据仅覆盖解冻前的派发时，规则会显示缺少覆盖。严格放量核验需要支持恢复字段的 API。

成功的 `copy-image` 用例须额外在发布策略中提供 `source_account` 和 `source_region`。按 `0197_rollout_image_copy_pairs` 保存源端和目标端的定向规则。核验按同一成功用例匹配两个当前可写端点、方向、账号、地域及各自保存的策略和凭据版本。未定向的旧规则返回 `rollout_copy_pair_missing`，缺少对端规则或对应成功用例时返回 `rollout_copy_pair_unverified`，任一端的版本缺失或不匹配时返回 `rollout_copy_revision_unverified`。

报告 `rollout_coverage` 保留快照时间、各账号策略和凭据版本、已启用规则数量及核验问题。通过账本核验的用例记录自己的 `rollout_binding`。可用 `cloud-manager operations rollout TENANT PROJECT` 查看完整快照。启用严格放量核验时，应先部署包含这些字段的 API。策略换版、凭据轮换或账号写入模式切换后，在新版本下采集成功用例。共享关系变化后，重新核验当前可写范围。

#### 发布时核对完整启写范围

在批准策略中同时启用 `require_exact_rollout_coverage`、`require_rollout_coverage`、`require_api_revision` 和 `require_worker_revision`。批准的成功用例须至少覆盖一个可放量作用域。`prepare-release-evidence` 和 `verify-release` 将批准规则与生效规则双向核对。计划中的账号、地域或动作已停写时，`rollout_rule_not_enabled` 标明受影响的用例。镜像复制的源端和目标端分别核对。额外启用规则仍须有与当前策略及凭据版本匹配的成功证据。

两条命令会在读取验收证据前及返回通过前读取主库放量快照。每次快照的数据库时间须处于对应请求区间前后 30 秒内，并且不早于批准窗口结束。最终快照须具有更新的数据库时间及相同的恢复代次、账号范围、规则、策略版本、凭据版本和绑定指纹。回放相同时间的快照返回 `rollout_snapshot_not_advanced`，规则或绑定变化返回 `rollout_snapshot_changed`，超出时限或无法读取返回 `rollout_snapshot_unverified`。报告的 `rollout_coverage.exact_rules_required` 标明启用了双向核对，`as_of` 使用最终快照时间。

云预检或解冻证明提前读取过放量快照时，`prepare-release-evidence` 和 `verify-release` 在其余证据核验通过后再读一次主库。两次读数须覆盖同一账号范围，恢复代次、解冻摘要、共享状态、规则、策略版本、凭据版本和绑定指纹须一致。检测到变化时报告 `rollout_snapshot_issue: rollout_snapshot_changed`，无法验证最终快照时报告 `rollout_snapshot_unverified`。这种情况下签名前的命令不生成草稿，已签名的证据也无法通过。

从 `cloud-account-preflight-bindings` 读取的账号同样在签名前和签名验收时复核，包括使用站点快照探针的 Kubernetes 和 Redfish。复核只请求已批准的账号，相同账号只复核一次，每批最多 64 个。快照时间须递增或持平，且每批都须与首次读取的恢复状态和账号绑定一致。凭据版本、指纹、归属、访问模式或恢复状态发生变化时，报告的 `preflight_binding_snapshot_issue` 为 `cloud_preflight_binding_snapshot_changed`。授权撤销、主库不可用或快照时间回退时，报告 `cloud_preflight_binding_snapshot_unverified`。两种情况都拒绝通过发布门槛。

沿用同步备库提升演练的 PostgreSQL 工具和 Unix 套接字环境，验证发布门禁与凭据预检在备库延迟时的行为。

```sh
CLOUD_MANAGER_TEST_FAILOVER=1 go -C reference/with-cloud-manager test -race -count=1 -timeout=120s \
  ./app/integration/cloud -run '^TestAcceptanceReleaseRolloutRejectsLaggingStandby$' -v
```

腾讯云协议夹具先执行一次开机，核对主库和签名归档通过放量门禁。暂停备库 WAL 回放后在主库推进账号凭据代次，备库仍保留旧代次。放量快照和已纳管账号预检绑定拒绝使用备库。再分别将时延、详情或事件页请求单独路由到备库，保持其他请求访问主库，核对基础门禁分别报告 `provider_scope_unverified`、`operation_unverified` 或 `terminal_event_unverified`。回放追平、旧主停止且备库提升后，同一 API 恢复账本读取并返回当前快照。预检可以读取新代次，旧派发证据以 `rollout_revision_unverified` 拒绝。现场须验证数据库路由和旧主隔离。

将 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向允许创建临时 schema 的 PostgreSQL 测试库，运行恢复前后签名门禁回归。夹具保持相同账号、凭据和策略版本，先验证旧派发，再冻结、核对账本并解冻。旧派发只通过历史用例验证，解冻后的新派发恢复放量覆盖。

```sh
go -C reference/with-cloud-manager test -race ./app/integration/cloud \
  -run '^TestAcceptanceReleaseRolloutAfterRecovery$' -count=1
```

### 高可用与恢复证据随操作发布核验

对要求主备切换或时间点恢复的发布，在策略的 `recovery` 指定验收。最多 16 项，`kind` 为 `failover` 或 `pitr`。必须同时开启 `require_api_revision` 和 `require_worker_revision`。两个引用的用例须属于同一厂商、账号和地域，终态均为 `succeeded`。前者应在恢复点前已经确认，后者应在恢复点前完成首次派发，恢复就绪后通过只读观测成功结算。每次演练选择独立操作 ID。

核验目标环境最近一次实际解冻时，在相应 `recovery` 策略项开启 `require_live_thaw_proof: true`，并在同名签名证据项提供 `thaw_proof` 的 `{path, sha256}`。保留已通过 `operation-recovery thaw` 的签名证明原始字节。门禁读取当前项目的主库放量快照，核对解冻代次、实际解冻时刻以及主库提交的证明摘要，并逐笔比较批准操作的作用域、终态、受理时间和资源目标。受理时尚未分配的资产 ID 可沿用证明中的空字符串。新一轮冻结、当前证明缺失或与时间线不符时，报告 `recovery_live_thaw_mismatch`。证明本身无效或操作对不上时，分别报告 `recovery_thaw_proof_unverified`、`recovery_thaw_effect_mismatch`。历史演练可继续使用原有时间线规则。

主库放量快照同时提供当前代次的 `recovery_frozen_at` 和 `recovery_cutoff_at`。启用 `require_live_thaw_proof` 时，时间线里的 `writes_frozen_at` 须与前者一致，已提交解冻证明里的 `cutoff_at` 须与后者一致。冻结时刻取自冻结事件，受理截止点取自冻结状态，两者分别归档。旧 API 未提供这组字段，或时间线、解冻证明与有效快照不符时，待签和验签均报 `recovery_live_freeze_mismatch`。只返回其中一个字段的快照无效。现场采证须使用返回这两个字段的候选 API。

同时启用 `require_live_thaw_proof` 和 `admission_coverage.require_client_receipt_binding` 时，发布使用的客户端报告须与当时解冻证明签入的报告一致。将客户端报告对象原样嵌入解冻审阅的 `client_reports`，并将同一原始报告文件纳入发布归档。门禁比较 JSON 对象原文的 SHA-256，忽略对象外围的换行和空白，保留对象内的字段顺序和缩进。两份报告即使确认的是同一批操作，原文不同时也会返回 `recovery_thaw_client_report_mismatch`。客户端受理覆盖本身未通过时，返回 `recovery_thaw_client_report_unverified`。

实际解冻使用第 4 版清单时，恢复策略开启 `require_live_thaw_proof`，并在 `admission_reconciliation` 中批准归档 `source` 和原负载的 `workload_sha256`。同名签名恢复证据项的 `admission_reconciliation` 随附 `workload`、`client_report`、`reconciliation`、`archive_export` 四个 `{path, sha256}` 引用。负载摘要沿用受理覆盖的去首尾空白规则，其余引用及解冻证明中的回查摘要均核对完整原始字节。使用批准的构建执行 `operations reconcile-admission --api-revision COMMIT`，并保留原件。[回查与待签清单](../operations/recovery-and-events.md#回查客户端未收到的受理回执)

门禁要求回查发生在恢复 API 就绪与解冻之间，独立归档在解冻前完成持久确认，并核对回查对象和批准终态的资源目标、受理时间及作用域。结果见 `recovery[].admission_reconciliation_verified`。缺少补证报 `recovery_admission_reconciliation_required`，实际解冻证明签入其他报告报 `recovery_thaw_reconciliation_mismatch`。故障前 202 和按时归档仍由 `admission_coverage` 独立计量，可用单独批准的恢复用例验证。

```json
{
  "recovery": [
    {
      "name": "ecs-pitr",
      "kind": "pitr",
      "confirmed_case": "start-confirmed",
      "recovered_case": "stop-recovered",
      "expected_effects_sha256": "替换为独立预期清单摘要",
      "require_event_continuity": true,
      "admission_coverage": {
        "source": "production-region-a",
        "workload_sha256": "替换为获批受理负载清单的SHA-256",
        "require_standby_verification": true,
        "require_api_standby_receipt": true
      },
      "maximum_recovery_point_lag_ms": 30000,
      "maximum_api_recovery_ms": 60000,
      "maximum_reconciliation_ms": 120000
    }
  ]
}
```

用故障前独立留存的受理记录及批准的终态生成 `expected_effects`，明确包含两个引用用例以及窗口内须核对的其他操作。将操作 ID 按字典序排序，每行写入 ID、一个制表符、终态和换行，对这些原始字节计算 SHA-256。登记时即可固定预期效果集合，实际回执仍由接收端在演练期间导出。如下可用 `jq` 从包含这份独立清单的文件计算摘要。

```sh
jq -r '.expected_effects | sort_by(.operation_id)[] | [.operation_id, .status] | @tsv' expected.json | shasum -a 256
```

恢复操作结算后，在解除写入冻结前，使用目标环境的接收方归档及批准的独立 `expected_effects` 组成 `receipts.json`。要求包含完整的 `coverage` 窗口，从恢复点或更早开始，覆盖至云端对账完成。对已提升为主库的恢复节点执行只读回执对账，归档报告，归档时保留旧主隔离、接管、实际云端读回和解冻的原始记录。`operation-recovery status`、`operation-recovery preview` 和 `event-reconcile` 均拒绝在热备节点生成报告。

```sh
cloud-manager event-reconcile project-a-audit < receipts.json > reconcile.json
```

在 `timeline.json` 中记录 `version: 1`、策略中的 `name`、`kind`、`revision`、`environment`、`tenant`、`project`，以及两个用例的 `provider`、`account`、`region`、`confirmed_operation`、`recovered_operation`。记录 RFC 3339 时间 `writes_frozen_at`、`recovery_point_at`、`disrupted_at`、`source_fenced_at`、`target_writable_at`、`api_ready_at`、`cloud_reconciled_at` 和 `writes_resumed_at`。`failures` 使用发布用例的五项计数，覆盖整个演练，均须显式为零。故障前先冻结云端写入，旧主隔离时间须早于新主可写。云端对账完成后才能解除冻结，回执复核也须在解冻前完成。

启用 `require_event_continuity` 时，使用 `cloud-manager operations events TENANT PROJECT OPERATION` 从故障前的源库保存已确认操作的终态事件和在途操作的唯一 `applying` 事件。从恢复库保存只读结算后的终态事件。签名前将三条事件各自的 `sequence` 和 `cursor_fingerprint` 原样放入 `timeline.json` 的 `event_continuity`。序号保持十进制字符串。将原始事件分页输出随演练材料保存，供审阅人核对采集时点。

```json
{
  "event_continuity": {
    "confirmed_terminal": {"sequence":"4","cursor_fingerprint":"替换为故障前已确认终态的指纹"},
    "recovered_dispatch": {"sequence":"6","cursor_fingerprint":"替换为故障前在途操作的派发指纹"},
    "recovered_terminal": {"sequence":"35","cursor_fingerprint":"替换为恢复后只读结算的终态指纹"}
  }
}
```

`verify-release` 将三条记录与指定构建版本的在线事件账本逐条比对。命令用操作 ID、事件序号、状态、微秒精度时间和派发 Worker 版本重新计算指纹，核对在线响应与签名归档。序号或指纹不符、API 未提供指纹，或策略要求时证据缺失，都会阻止发布。报告给出 `event_continuity_verified` 和对应问题码。旧策略及归档都未使用本字段时，沿用原恢复核验。有提供证据的归档始终接受比对。

签名证据中的同名 `recovery` 项引用三份独立归档，并保存原始文件的 SHA-256。

```json
{
  "recovery": [
    {
      "name": "ecs-pitr",
      "timeline": {"path":"timeline.json","sha256":"替换为该文件的SHA-256"},
      "receipt_manifest": {"path":"receipts.json","sha256":"替换为该文件的SHA-256"},
      "receipt_report": {"path":"reconcile.json","sha256":"替换为该文件的SHA-256"},
      "admission_coverage": {
        "workload": {"path":"admission-workload.json","sha256":"替换为该文件的SHA-256"},
        "client_report": {"path":"admission-client.json","sha256":"替换为该文件的SHA-256"},
        "archive_export": {"path":"admission-archive.json","sha256":"替换为该文件的SHA-256"}
      }
    }
  ]
}
```

`verify-release` 将时间线与在线读取的首次派发和终态事件比对，拒绝派发重放和以人工成功代替只读结算。它分别计算恢复点至故障、故障至 API 就绪、API 就绪至云端对账完成的耗时，按毫秒向上取整后校验批准上限。恢复前已确认的操作必须保留原始投递。只读恢复的操作允许使用重新生成的投递。接收端清单必须覆盖批准的全部预期终态，且每条投递都与恢复库对账报告一致。即使归档报告标记通过，缺少独立清单中的受理也会阻止发布。输出的 `recovery` 段列出各项耗时及具体失败原因。实际隔离动作和云端读回由签名审阅人依据现场原始记录核对。

`verify-release` 逐条核对 `reconcile.json` 中账本受理时间 `source_accepted_at` 和终态时间 `source_occurred_at`。终态时间不得晚于报告观测时间，原始投递的 `occurred_at` 须等于账本终态。重建投递的原回执时间须介于受理和终态之间，含两个端点。

两条代表操作还须匹配在线账本的账号、地域、动作、资源类型、资产和云盘。报告提供的受理及终态时间须与在线记录一致。重建投递还会核对原首次派发时间。代表操作的旧报告缺少时间时使用在线账本，其余操作须在签名报告中携带这两个字段。即使签名有效且报告标记 `clean`，时间证明缺失或不一致仍返回 `recovery_receipts_unverified`。

待签和正式验签都会从批准的 `expected_effects` 中找出最晚的终态。一次操作有多份已核验投递时，取还原账本终态中最晚的时间。报告在 `latest_expected_terminal` 中记录该操作 ID 和时间。若某个批准终态晚于时间线所填的 `cloud_reconciled_at`，门禁返回 `recovery_completion_before_expected_terminal`。终态时间恰好等于对账完成时间时通过。该检查为云端对账完成时间提供账本下界，实际云端读回仍由现场记录证明。

生成和核验新报告时使用同一构建版本。旧版 `verify-release` 的严格解码会拒绝新增的 `source_accepted_at` 字段。

在要求独立受理归档覆盖的恢复用例中启用 `admission_coverage`，预先批准归档来源及受理负载摘要。策略摘要按负载文件去除首尾空白后的原始字节计算，签名证据引用的各文件摘要使用完整原始字节。归档三个原始文件。负载来自获批的 `measure-admission` 输入，客户端报告由独立客户端保存，归档导出由对应来源的 `admission-archive export` 产生，覆盖客户端负载窗口截至故障点的部分。

发布核验使用时间线的 `disrupted_at` 重新计算覆盖。故障前客户端确认的操作集合须与已批准终态集合一致。门禁逐笔核对独立受理归档与终态回执的账号、地域、动作和资源类型，并将归档的 `accepted_at` 与恢复库对账的受理时间比较。两条代表操作还以在线账本核对受理时间。同一业务效果有多次投递时，这些字段和终态必须一致。迟到、未确认、缺失、不确定或其他不一致均使发布失败。报告的 `recovery[].admission_coverage` 记录重新计算的计数，并为受理时间或作用域差异列出请求序号和操作 ID。旧策略省略该字段时继续执行已批准的恢复时间线和终态回执核验。

独立受理归档中的每条回执须属于批准的租户和项目。发布核验将 `expected_operations` 中已声明的 `asset_id` 与终态回执逐笔比较。声明 `resource_kind` 时，同时比较资源类型和 `volume_id`。启用 `admission_coverage.require_resource_binding: true` 可要求所有受理请求显式声明这些目标。挂盘和卸盘须填写 `volume_id`。任务创建后才能确定资产 ID 时，可沿用原策略。目标差异返回 `recovery_admission_target_mismatch`，并给出请求序号和操作 ID。同一操作的多份终态投递也必须具有相同的资产和云盘，否则返回 `recovery_receipts_unverified`。

对于已归档的版本 2 受理回执，发布门禁核对故障前回执与恢复后终态中的云盘 ID，以及受理时已知的资产 ID。批准清单给出资产 ID 时，归档回执须携带相同资产。创建操作在受理时尚未分配 ID、且批准清单也未指定 ID 时，回执可记录空资产 ID。启用 `admission_coverage.require_archive_resource_binding: true` 可要求纳入恢复覆盖的每笔回执均使用版本 2。旧版本回执在此模式下报 `recovery_admission_archive_target_unverified`，目标不一致报 `recovery_admission_archive_target_mismatch`。报告标记 `archive_resource_binding_required`，并给出失败请求序号和操作 ID。目标环境应在演练窗口开始前启用版本 2 受理回执。

启用 `admission_coverage.require_client_receipt_binding: true` 时，故障前的每笔确认须同时具备客户端 `receipt_sha256` 和版本 2 归档回执。门禁使用归档的受理时间及已核对的作用域和目标重算摘要。创建操作在归档时尚未分配资产 ID 的，客户端回执可保留空 ID，或使用与恢复终态吻合的 ID。缺证报 `recovery_admission_client_receipt_unverified`，摘要不符报 `recovery_admission_client_receipt_mismatch`，并给出请求序号和操作 ID。省略该选项时，兼容旧客户端报告和版本 1 归档。两侧证据齐全时始终重算摘要。

策略设置 `require_standby_verification` 时，归档必须提供每笔回执的 `standby_verified_at`，且该时间不得晚于 `disrupted_at`。发布报告分别标记 `archive_standby_unverified` 和 `archive_standby_after_cutoff`。时间等于截止点可计入覆盖。故障后补齐备库核验仍保留原截止点的失败结果。签名前使用目标环境的归档导出，并核对接收者、备库和客户端的 UTC 时钟及部署记录。

策略设置 `require_api_standby_receipt` 时，故障前的每个受理响应均须有独立客户端采集的 `api_standby_receipt`，其 `api_revision` 须与批准的构建版本一致。批次成员共用同一个响应的证明。报告分别记录 `api_standby_receipts_by_cutoff` 和 `api_standby_receipts_unverified`，并定位缺失证明或构建版本不符的操作。在目标环境通过受信任的 HTTPS 入口采集。若由网关终止 TLS，须在验收中确认网关保留云管 API 的原始响应头。

### 混合容量证据随操作发布核验

在批准策略顶层加入 `capacity`，指定整体发布窗口内更短的负载窗口。整体发布窗口应覆盖负载后结算、报告生成和终态记录。`asset_workload_sha256` 和 `admission_workload_sha256` 按各清单去除首尾空白后的原始字节计算。资产清单启用 `inventory` 和 `operations`，受理清单与其使用相同起点和持续时间。

```json
{
  "capacity": {
    "from": "2026-11-28T08:10:00Z",
    "until": "2026-11-28T08:10:30Z",
    "asset_workload_sha256": "替换为资产负载清单摘要",
    "admission_workload_sha256": "替换为受理负载清单摘要"
  }
}
```

签名证据也加入 `capacity`，包含四个互不相同的归档引用。字段为 `asset_workload`、`asset_report`、`admission_workload` 和 `admission_report`，每项使用现有的 `{path, sha256}` 格式，按归档文件的完整字节校验。`asset_report` 和 `admission_report` 分别采用 `asset-capacity` 与 `measure-admission` 的原始 JSON 输出。每个容量操作组以厂商、账号、地域、动作匹配批准策略，并至少包含一个签名的成功操作用例。

在 `prepare-release-evidence` 的输入中，这四项可只填相对于 `--artifacts` 的 `path`。批准策略包含 `inventory_dispatch` 时，同样填写 `inventory_dispatch_log` 的路径。命令从原始文件的完整字节补齐各项 `sha256`，手工填写的摘要须与原件一致。待签输出包含完整摘要，`verify-release` 要求签名覆盖这些摘要。策略中的两份工作负载清单摘要仍按去除首尾空白后的字节计算。

`verify-release` 检查两份报告的部署地址、租户、项目、负载清单摘要和时间窗口。它核对资产查询次数和 p95、盘点前中后各次采样的范围指纹和新鲜度，并从受理逐条记录重新计算往返 p95、确认回执唯一性。按操作组将报告中的 ID 按字节排序，以换行分隔后计算 SHA-256，与实时账本同窗口、同作用域的 `operation_ids_sha256` 比较。验收同时检查归档与实时账本的队列等待、收敛门槛。摘要不匹配时，即使账本条数相同，命令也以非零状态退出。单独排查可在 `operations latency` 加 `--operation-ids-sha256`。

三云联合容量验收可开启 `capacity.require_operation_provider_coverage: true`。资产负载 `inventory.scopes` 中的每家厂商都须有至少一组容量操作，其厂商、账号、地域要与该厂商的一个批准盘点范围一致。每组仍须有实际受理回执、同组签名成功用例，并通过在线账本核验。缺少符合条件的操作组时，待签和正式核验返回 `capacity_operation_provider_coverage_missing`，正式报告的 `capacity.missing_operation_providers` 列出缺失厂商。

需要证明客户端收到的每笔 202 回执已保存在独立归档中时，在 `capacity.admission_archive` 配置已批准的 `source`，并启用 `capacity.require_workload_api_revision` 和顶层 `require_api_revision`。在该来源运行 `admission-archive export`，导出区间须覆盖整个容量窗口。把原始导出文件以 `capacity.admission_archive` 的 `{path, sha256}` 引用加入证据，待签输入可省略该摘要。门禁逐笔核对客户端回执摘要、归档的账号和资源目标，并验证归档确认时间早于或等于发布窗口终点。批量请求的每个成员都须匹配。启用 `require_standby_verification` 时，每笔归档还须在同一截止时点前通过备库复核。正式报告的 `capacity.admission_archive` 给出匹配数，失败时附请求序号、操作 ID 和原因。 [受理归档导出](../operations/recovery-and-events.md#操作事件与-webhook-投递)

三云联合回归把一次真实批量受理的三个事件从事务发件箱经 HTTPS 投递到独立的 PostgreSQL 归档模式。三条客户端回执全部核对后通过签名验收。保留归档、操作 ID 和目标，只替换批次中一个客户端回执的摘要时，待签命令和重新签署后的正式验签均拒绝，报告定位到该批次成员。

受理核验根据每笔的发送时刻和往返耗时重算响应读完的时间。该时间须早于容量窗口终点，并且不得晚于受理报告的生成时刻。三家云的 PostgreSQL 与 TLS 验收覆盖重新签名的迟到响应，以及报告先于响应读完的时间线，两种情况均返回 `admission_report_mismatch`。

对于目标资产已知的负载，在策略顶层启用 `require_api_revision: true`，并设置 `capacity.require_operation_target_binding: true`。受理清单中每条 `expected_operations` 都须有 `asset_id`，批量请求也按原项目顺序逐项填写。缺少目标时返回 `admission_workload_mismatch`。适用于受理前即可明确目标 ID 的操作。目标 ID 要到创建完成后才由厂商分配的请求可继续使用原有容量策略。

启用后，在同一次项目账本查询中核对操作 ID 集合及逐笔目标。API 按操作 ID 的字节顺序排序，将每笔编码为操作 ID、一个冒号、目标 ID 的 UTF-8 字节经小写十六进制编码，再用换行连接并计算 SHA-256。结果在各组的 `operation_targets_sha256` 中给出摘要。缺少有效摘要返回 `capacity_operation_target_unverified`，摘要不符返回 `capacity_operation_target_mismatch`。三云 PostgreSQL 与 TLS 夹具覆盖正常放行、报告与清单重新签名后目标替换、缺少目标和实时证明缺失。单独排查时，在 `operations latency` 指定 `--account`、`--region`、`--action`、`--operation-ids-sha256` 和 `--operation-targets-sha256`。

当负载需要核对云盘等附加目标时，设置顶层 `require_api_revision: true` 和 `capacity.require_operation_resource_binding: true`。在每条 `expected_operations` 中填写 `resource_kind` 和 `asset_id`，挂盘及卸盘还须填写 `volume_id`。普通和批量提交的预期值须与请求正文逐项一致。`measure-admission` 在提供资源类型时同步核对受理回执中的资源类型和云盘 ID。未涉及云盘的回执应保留空值。资源 ID 在受理后才能确定的负载可使用原策略。

发布门禁按受理回执顺序将每个操作 ID 绑定到相应的批准目标，再按操作 ID 排序，按照下方时延 API 的编码规则重算 `operation_resources_sha256`。来自同一主库查询的摘要缺失或格式无效时报告 `capacity_operation_resource_unverified`，与批准摘要不同则报告 `capacity_operation_resource_mismatch`。缺少资源目标或与请求不符时报告 `admission_workload_mismatch`。启用此设置需要支持该摘要的候选 API。原 `require_operation_target_binding` 仍可单独使用，也可与资源绑定同时启用。

盘点时序以数据库快照的 `as_of` 复核。每个厂商的基线都须早于负载起点，结束样本须达到负载终点。至少一轮中间采样须让全部批准厂商的快照落入同一个负载窗口，窗口含起点、不含终点。签名、范围和计数正确的报告如果只包含窗口外数据库观测，仍返回 `asset_report_mismatch`。三家云的 PostgreSQL 与 TLS 验收分别覆盖正常报告和重新签名的窗口外报告。

发布核验报告包含容量窗口、各操作组数量与摘要及失败原因。原有 `cases` 继续核对终态、厂商回执和五类异常计数。签名审阅人仍需核对现场故障注入、厂商实际限额、计费和业务副作用。

#### Worker 减员与租约接管

把 [Worker 进程丢失演练](local-recovery.md#混合负载下-worker-进程丢失演练) 纳入发布时，启用 `require_worker_revision` 和 `capacity.admission_archive`，并为每组操作在 `capacity.worker_loss` 批准一个条目。

```json
{
  "name": "loss-ap-guangzhou",
  "lost_case": "original-start",
  "survivor_case": "independent-start",
  "require_ledger_lease_expiry": true,
  "maximum_survivor_dispatch_ms": 5000,
  "maximum_takeover_lag_ms": 5000,
  "maximum_reconciliation_ms": 5000
}
```

两个用例须属于同一厂商、账号和地域的不同实例，均预期成功。原操作须启用 `require_receipt_loss_readback`。受理客户端须在发出终止指令前收到原操作的回执，在确认 Worker 退出后受理另一操作。存活 Worker 的独立写入须发生在同一容量窗口及原租约过期前。接管只能在租约到期后开始，借助只读回查结算原操作。

证据在 `capacity.worker_loss` 使用一份 `{path, sha256}` 引用。归档对象含 `version: 1`、`tenant`、`project`、`environment`、`revision`、容量窗口 `from` 和 `until`、受理报告完整字节的 `admission_report_sha256`，以及以策略名称为键的 `cases` 对象。各条目记录 `lost_operation`、`survivor_operation`，还有 `original_effect_at`、`kill_requested_at`、`worker_absent_at`、`survivor_effect_at`、`original_lease_until`、`takeover_at`、`settled_at` 七个 UTC 时刻。`takeover_at` 取接管 Worker 的首次只读请求时间，`settled_at` 取核实终态后的观测时间。

启用 `require_ledger_lease_expiry` 时，`original_lease_until` 须与在线观察事件的 `power_evidence.expired_dispatch_lease_until` 精确相等。迁移 `0353_operation_expired_dispatch_lease` 在数据库更换已到期的派发租约时保留原到期时间，后续接管失败也继续保留同一时间。仅记录开关机结果未知后的观察证据，现有事件游标与指纹格式继续沿用。采证前须应用迁移并运行新一次故障演练。缺少在线值或两值不一致时，门禁返回 `capacity_worker_loss_lease_evidence_unverified`。匹配时报告 `ledger_lease_expiry_verified: true`。历史策略可省略该配置以复核历史证据。

对每个条目保留原操作的 `lost_dispatch`、`lost_observation`、`lost_terminal`，以及独立操作的 `survivor_dispatch`、`survivor_terminal`。每个事件引用包含 `sequence` 字符串及 `cursor_fingerprint`，门禁用在线账本重算。现场还须证明 `old_lease_ack_rejected: true`，两项原始写入数 `original_provider_writes`、`survivor_provider_writes` 各为 1，`recovery_provider_writes` 及 `failures` 的五项异常计数均为零。正式报告逐项给出退出到独立派发、租约到期到接管、接管到结算的耗时与问题码。进程退出、旧租约拒写和厂商外部调用原始记录由签名审阅人核实。

#### 负载采集时的 API 构建核验

在发布策略启用顶层 `require_api_revision` 和 `capacity.require_workload_api_revision`。两份负载清单的顶层 `api_revision` 都填写策略批准的完整 Git 提交。代理须原样转发构建版本头。清单中的提交缺失或不符时，发布核验报告 `capacity_workload_api_revision_mismatch`。

`asset-capacity` 对预检、负载查询、盘点采样和结算读回的每次 HTTP 200 都核对唯一版本头。报告中的 `api_revision_evidence` 包含提交、匹配数和未核验数。发布核验从批准的请求数、实际采样轮次和结算分组重算匹配数范围，并要求未核验数为零。计算范围允许结算补读及收尾时多触发的一轮采样。证据缺失或核对失败时报告 `asset_report_mismatch`。

`measure-admission` 对每笔有效的 HTTP 202 回执记录实际 `api_revision`。缺失、重复或不匹配的版本头计入 `unverified_api_responses`，报告以非零状态退出。该请求仍保留原受理状态和操作 ID，值守可用它对账。发布核验逐笔复算，失败时报告 `admission_report_mismatch`。三云 PostgreSQL 与 TLS 夹具覆盖正确证据、错误清单版本、缺失资产证明以及重新签名后仍含错误构建回执的报告。

资产负载清单设置 `inventory.repeat_since` 时，签名发布核验也复算两轮完整盘点门槛。批准策略中的资产清单摘要绑定起点及范围，签名证据绑定采样报告。核验检查每个厂商所有样本的起点、计数、范围与 `window_basis`，要求最终数据库快照达到负载窗口末尾，且每个批准范围在当前凭据版本下完成两轮窗口内开始并结束的扫描。报告缺少证明或重算失败时返回 `asset_report_mismatch`。

#### 盘点连续性核验

在发布策略设置 `require_api_revision: true` 和 `capacity.require_inventory_continuity: true`，并在资产负载清单填写 `inventory.repeat_since`。`inventory-freshness?scope_fingerprint=true` 在同一数据库快照生成范围指纹和绑定摘要。`scope_binding_fingerprint` 使用 `scope-binding-v1:`，按厂商、账号、地域和资源类型的字节顺序对范围排序。每行摘要输入依次包含这四项、计划 ID、当前凭据版本和最近一次启用的 UTC 时间。摘要中的内容不包含凭据原文或引用。

每家厂商在归档的基线、中间和结束样本中须有同一个有效绑定摘要。门禁使用批准构建的 API 回读更新的快照，检查可见范围、新鲜度和同一验收起点以来的两轮完整盘点。当前摘要还须与归档一致。新增或撤销可见范围、凭据轮换、计划替换或重新启用后，即使当前盘点已恢复，也须在新绑定下重跑容量验收。核验报告在 `capacity.inventory_continuity` 逐厂商给出两份摘要和问题标识。缺少绑定摘要的历史报告可按原有策略验收。

启用 `require_worker_revision` 时，容量操作组也逐笔核对版本。API 在生成操作 ID 摘要的同一个数据库快照中汇总 `worker_revision_evidence`。`matched` 表示唯一首次派发及适用的 AWS 创建重放版本均匹配。`not_dispatched` 仅计入已失败且没有派发事件、重放或厂商请求回执的操作。其余计为 `unverified`。任一组缺少证明、计数与受理数不符或含未核实操作，都会以 `capacity_worker_revision_unverified` 拒绝。原有时延和成功率门槛仍然适用。

单独排查时，在 `operations latency` 同时指定 `--account`、`--region`、`--action`、`--operation-ids-sha256` 和 `--worker-revision REVISION`。`REVISION` 使用批准策略中的小写 Git 提交。API 版本由原有头字段核验，现场结果仍按签名材料审查。

在批准策略的 `capacity` 下加入 `inventory_dispatch`，可将盘点公平性纳入同一发布门禁。应用于三云时，为资产负载清单涉及的每家厂商登记当前项目所属租户，另外按实际负载登记低流量租户。以下示例为单厂商验收。

```json
{
  "inventory_dispatch": {
    "require_scope_coverage": true,
    "require_controller_revision": true,
    "cohorts": [
      {"tenant":"lab","provider":"tencent-cvm","minimum_claims":40,"maximum_p95_ms":120000},
      {"tenant":"quiet","provider":"tencent-cvm","minimum_claims":4,"maximum_p95_ms":120000}
    ]
  }
}
```

将同一部署所有相关控制器副本的原始 NDJSON 保存到归档目录。在签名证据的 `capacity.inventory_dispatch_log` 使用 `{path, sha256}` 引用该文件，按完整文件字节计算摘要，沿用 16 MiB 归档上限。每个租户与厂商组合只登记一次，明确提供正整数最少领取数和非负的 p95 毫秒上限。启用后，未提供签名归档引用、文件摘要不符、日志损坏、厂商覆盖不符或任何已批准组合未达标，均会拒绝通过。

核验使用容量窗口 `[from, until)` 内数据库计时的 `claimed_at`，按 `(schedule_id, fence)` 去重。报告列出批准的组合、门槛、领取次数、等待 p50、p95 和最大值。启用 `require_scope_coverage` 后，发布项目所属租户的领取必须匹配资产负载清单中的厂商、账号、地域和资源类型才计入。每个批准范围至少有一次领取，缺失的范围列在 `scope_coverage.missing`，并返回 `inventory_dispatch_scopes_missing`。其他已批准租户继续按租户和厂商汇总。控制器必须输出 `region` 字段，全局计划输出空字符串，缺少该字段的旧记录仍可用于普通汇总。归档时须结合部署记录核对控制器日志采集的完整性和实际厂商限额。

需要验证低流量租户在下载压力下仍能领取盘点时，同时启用 `require_peer_claim_overlap: true`、`require_controller_revision` 和 `capacity.require_export_pressure`。在 `cohorts` 中为资产负载 `export_pressure.peer_tenant` 批准至少一组厂商门槛。核验取主租户与对照租户同格式的成功下载时间交集，只计对照租户 `allowed_accounts` 内且数据库领取时间落在交集内的唯一领取，含起点、不含终点。同一领取落在多个交集时只计一次。报告的 `cohorts[].export_overlap_claims` 单独列出次数和等待分位数，使用该组原有的 `minimum_claims` 和 `maximum_p95_ms`。未配置对照租户组时返回 `inventory_dispatch_peer_cohort_missing`，同窗领取不足或等待超限分别报告 `inventory_dispatch_peer_overlap_minimum_claims_not_met` 和 `inventory_dispatch_peer_overlap_maximum_p95_exceeded`。

`require_controller_revision` 使用顶层 `revision` 作为批准的控制器 Git 提交。使用干净工作区构建的普通盘点控制器会在领取日志中记录 `controller_revision`。参与核验的领取缺少版本或版本不符时，从领取数、等待 p95 和范围覆盖中排除，计入 `unverified_controller_claims` 并报告 `inventory_dispatch_controller_revision_unverified`。即使其余记录已达到门槛，同一范围混用构建仍会导致核验失败。有重复字段的领取日志在严格模式下报告 `inventory_dispatch_log_invalid`。腾讯云、阿里云、华为云的 PostgreSQL 与 TLS 夹具验证了这些情况。

启用 `require_scope_binding` 时，同时启用 `require_scope_coverage`、`capacity.require_inventory_continuity` 和顶层 `require_api_revision`。普通盘点控制器从领取事务读取 `schedule_id`、`credential_revision` 和 `schedule_activated_at` 并写入日志。CLI 按当前项目所属租户的批准范围重算每家厂商的 `scope-binding-v1:` 摘要，与归档采样摘要对照，实时回读也须通过盘点连续性核验。字段缺失、同范围出现多份绑定或摘要不符均报告 `inventory_dispatch_binding_unverified`。`scope_binding` 给出预期摘要、可重算的实际摘要、缺字段的领取数和冲突范围数。其他批准租户继续使用各自的领取与时延门槛。三云 PostgreSQL 与 TLS 夹具覆盖计划替换、凭据代次变化、重新启用和混合日志。

#### 核对盘点发布与导出的时间重叠

需要证明 CSV 和 CMDB 成功下载期间仍在发布盘点时，在 `capacity.inventory_dispatch` 设置 `require_export_overlap: true`。同时启用 `require_scope_binding`、`require_scope_coverage`、`require_controller_revision`、`capacity.require_inventory_continuity`、`capacity.require_export_pressure`、`capacity.require_workload_api_revision` 和顶层 `require_api_revision`。

把同一部署的 `inventory_dispatch_claimed` 和 `inventory_scan_observation` 原始行一起放入签名的 `capacity.inventory_dispatch_log`。门禁按调度计划 ID 和租约代次匹配记录，再核对租户、厂商、账号、地域、资源类型、凭据代次和候选构建。只计入批准范围且在容量窗口内得到主库确认的发布。

每项成功下载都须覆盖至少一次盘点发布。完成更新时间 `scan.publication.completed_at` 须达到该请求的开始时点，提交后的 `scan.observed_at` 须早于完成时点。重复采集同一次发布只计一次。报告在 `capacity.inventory_dispatch.export_overlap.exports` 列出每项成功下载的发布数。缺少重叠时返回 `inventory_dispatch_export_overlap_unverified`，关联字段矛盾或同一租约证据冲突时返回 `inventory_dispatch_publication_log_invalid`。采集主机与数据库须使用同步时钟。 [混合容量复现步骤](inventory-and-capacity.md#候选双副本下的查询盘点和导出联合验收)

三云联合验收同时开启 `require_export_provider_coverage: true`，并在负载清单的 `inventory.scopes` 中列全三家厂商的批准范围。每项成功 CSV 或 CMDB 下载期间，清单中每家厂商都须至少有一次发布。某家厂商发布缺失时返回 `inventory_dispatch_export_provider_coverage_missing`，相应下载的 `missing_providers` 列出缺失厂商。未启用该选项的策略仍以每项成功下载至少一次发布为门槛。

可在独立的 PostgreSQL 测试库复现这条签名链路。单厂商用例分别运行腾讯云、阿里云和华为云协议夹具。三云用例在同一窗口由项目 API 批量受理三家云各一笔开机操作，每家厂商仅执行一次，逐组检查受理、目标和 Worker 版本。两台 API 实例保持两租户的 CSV 和 CMDB 下载重叠，主租户的三家盘点与低流量租户的一项盘点同时到期，由同一控制器领取并实际写入主库。用发布日志生成待签归档并验证签名。仅保留一家厂商的操作时，逐厂商操作门禁会列出缺失厂商。只删去一家厂商的发布时，逐厂商导出门禁会拒绝。另对照将低流量租户的领取时间移到下载结束后，保持其等待时长及容量窗口内领取总数，以验证待签和重新签署的归档均因同窗领取不足而拒绝。构建标识由本地夹具设置，目标环境使用候选构建输出的原始日志。

```sh
CLOUD_MANAGER_TEST_DATABASE_URL="$TEST_DATABASE_URL" \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptancePriorityCloudSignedExportPublicationOverlap$' -v
```

## 目标环境操作时延验收

发布候选前执行 `cloud-manager migrate`。在线迁移 `0182_operation_latency_cohort_index` 为同时指定账号、地域和动作的时延查询建立组合索引，保留按租户、项目及受理窗口的过滤。迁移期间已有查询可继续运行。迁移中断后可重跑。大账本回归用例 `TestAcceptanceLatencyCohortIndexUnderHistoryGrowth` 在 20 万条同项目历史下强制 PostgreSQL 使用通用预编译计划，并核对索引范围、受理统计和操作摘要。入队统计使用与 Worker 领取相同的任务主题集合，在查询中绑定为一个数组参数。测试同时检查 CronJob 操作主题计入，其他主题被排除。

使用目标环境的只读项目凭据，对每个已批准的厂商、账号、地域和动作声明门槛。以下为单项示例，同一窗口内可列出最多 32 个不同的账号、地域和动作组合。阈值按实际放量档案填写。

```json
{
  "version": 1,
  "tenant": "lab",
  "project": "compute",
  "from": "2026-11-28T08:00:00Z",
  "until": "2026-11-28T08:15:00Z",
  "cases": [
    {
      "name": "tencent-start",
      "provider": "tencent-cvm",
      "account": "tencent-lab",
      "region": "ap-guangzhou",
      "action": "start",
      "minimum_accepted": 100,
      "minimum_success_bps": 9900,
      "maximum_pending": 0,
      "maximum_needs_review": 0,
      "queue": {"minimum_coverage_bps": 10000, "maximum_p95_ms": 30000},
      "convergence": {"minimum_coverage_bps": 10000, "maximum_p95_ms": 120000}
    }
  ]
}
```

```sh
cloud-manager operations verify-latency lab compute < acceptance.json > operation-acceptance.json
```

每项查询使用同一受理窗口和精确作用域，报告保存各次数据库观测时间。观测时间应达到窗口结束，API 回显须匹配清单和厂商。成功率以受理数为分母，首次领取样本覆盖以已入队数为分母，自动收敛样本覆盖以成功数为分母。比率门槛用基点表示，`10000` 代表 100%。无可核对样本时覆盖检查失败。需要单独限制未完成或待复核操作时，填写 `maximum_pending` 和 `maximum_needs_review`。

通过 `GET /v1/tenants/{tenant}/projects/{project}/operation-latency` 查询完整的资源绑定时，指定 `from`、`until`、`account`、`region`、`action`、`operation_ids_sha256=true` 和 `operation_resources_sha256=true`。API 与时延统计一起从同一个主库账本快照计算摘要。先按操作 ID 的字节顺序排列。每条记录依次将操作 ID、资源类型、资产 ID 和云盘 ID 的 UTF-8 字节编码为小写十六进制，再用冒号连接四段。缺少资产或云盘时对应段为空。将各条记录用 LF 连接，无尾随换行，再计算 SHA-256。空集合取空字节串的摘要。该字段仅在显式请求时返回，可以与原 `operation_targets_sha256` 同时取得。

报告归档清单去除首尾空白后的 SHA-256、每项门槛、有效快照及原因。任何门槛失败、作用域不一致、窗口未结束或查询出错均返回非零状态，同一项目中的其他用例仍会完成检查。退出成功且 `threshold_met` 为 `true` 时，归档报告、批准清单、候选版本及同一负载窗口的厂商副作用对账和回退记录。
