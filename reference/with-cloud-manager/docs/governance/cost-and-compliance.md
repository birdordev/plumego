# 账单、预算与资源合规

[返回云管文档目录](../../README.md)

## 云账单归档与对账

财务运维在受信任的导入进程运行 `billing-import`。该命令使用 `CLOUD_MANAGER_DATABASE_URL`，一次发布一个归属项目、已验证账号、账期和来源的完整报表。随账单更新提交新版本时传入当前版本号，首次导入传 `0`。同一清单和分卷内容重复导入会返回原收据，分卷顺序可变，历史重放保留当前发布版本。一次写入最多 32 个 UTF-8 CSV 分卷、每卷 16 MiB、合计 64 MiB 和 250,000 条记录。分卷应来自同一账期的完整导出，且覆盖互不重叠的记录。

`native` 使用 JSON 清单把文件实际表头映射到账号、账期、币种和账单金额。下列示例使用假定表头。每行账号必须匹配已验证的远端账号 ID，账期列使用 `YYYY-MM`，费用列使用有符号十进制。没有币种列时，通过清单的 `currency` 明确指定已核实的原币种。可选列有 `effective`、`list`、`resource`、`service`、`region`、`category` 和 `tags`。华为云还必须通过 `columns.project` 提供可核验的 IAM 项目 ID，与已验证的 `账号 ID:项目 ID` 绑定一致。

```json
{
  "provider": "tencent-cvm",
  "columns": {
    "account": "计费账号ID",
    "period": "账期",
    "currency": "币种",
    "billed": "应付金额",
    "resource": "资源ID"
  },
  "expected_billed": { "CNY": "1234.56789012" }
}
```

`focus-1.0` 读取 `BillingAccountId`、`BillingCurrency`、`BillingPeriodStart`、`BillingPeriodEnd`、`ProviderName`、`BilledCost` 和 `EffectiveCost`。华为云项目范围还要求可核验的 `SubAccountId`。清单使用 `provider`、可选的 `offset_minutes` 与 `expected_billed`，其中 UTC+08:00 使用 `480`。开始和结束时间必须对应选定时区的完整自然月。阿里云 FOCUS 导出可用于成本分析，结算控制总额仍取对应账单。 [FOCUS 账期规范](https://focus.finops.org/docs/specification/v1-0/columns/cost-and-usage/billing-period-start/) · [阿里云 FOCUS 导出](https://help.aliyun.com/en/user-center/exporting-alibaba-cloud-focus1-0-preview) · [腾讯云账单字段](https://cloud.tencent.com/document/product/555/44144) · [华为云对账示例](https://support.huaweicloud.com/usermanual-billing/bills-topic_800000123.html)

```bash
cloud-manager billing-import tenant finance cloud-account 2026-11 native 0 manifest.json part-01.csv part-02.csv
cloud-manager billing-replay tenant finance cloud-account 2026-11 native 1
cloud-manager billing-source tenant finance cloud-account 2026-11 native 1 1 > verified-part.csv
cloud-manager billing get tenant finance cloud-account 2026-11 native
```

收据包括报表版本、原件编号、SHA-256 和记录数。重放读取原件，以归档清单重新解析并核对明细与汇总。查询通过 `GET /v1/tenants/:tenant/projects/:project/billing/reports`、`billing get` 或控制台「云账单」读取。归属项目管理员可按账号、账期、来源和可选的历史版本查询，账号共享仅授予已有资源访问权限。响应的 `revision_text` 和 ETag 提供完整版本号。费用和差额以十进制字符串返回，按原币种汇总。摊销成本或目录价在某币种的任一记录缺失该口径时显示为未提供。提供 `expected_billed` 时，差额为账单金额减该币种控制总额。两种账单来源各自独立发布和查询。

### 结账核验

财务可针对一个账号、账期和来源，独立批准账单版本、归档摘要及每个原币种的控制总额。将以下示例中的作用域、版本、摘要和金额替换为批准值。使用 `billing-import` 或 `billing get` 的 `sha256` 字段作为 `report_sha256`。

```json
{
  "version": 1,
  "tenant": "tenant",
  "project": "finance",
  "account": "cloud-account",
  "period": "2026-11",
  "source": "focus-1.0",
  "provider": "alibaba-ecs",
  "revision": "3",
  "report_sha256": "替换为批准的账单归档摘要",
  "pull_evidence": {
    "observation_sha256": "替换为批准的拉取批次摘要",
    "completion_sha256": "替换为批准的完成清单原件摘要"
  },
  "totals": [{"currency": "CNY", "billed_cost": "1234.56", "effective_cost": "1100.80"}]
}
```

```sh
cloud-manager billing-verify-close approved-close.json > close-evidence.json
```

命令使用 `CLOUD_MANAGER_DATABASE_URL`，只读重放该版本的原始分卷并核对明细和汇总。该版本须仍为当前版本，厂商和归档摘要须与批准值一致。账单金额必填，摊销金额可按币种选填。指定摊销金额时，缺失摊销与金额不同都会失败。多出或缺少币种也会失败。按原币种比较十进制金额，保留退款负号和最多 12 位小数。报告保留控制值、观测值、批准文件 SHA-256 和差异，只有全部通过时才以零退出。账单追加新版本后需重新批准并核验。

从对象存储拉取的账单可附带 `pull_evidence`。`observation_sha256` 取已批准批次的拉取观察摘要。再提供至少一种批准摘要，`completion_sha256` 对应 `SHA256SUMS` 原件，`archive_sha256` 对应整批归档对象，可用于没有完成清单的账单。两种摘要同时提供时须全部通过。每个摘要为 64 个小写十六进制字符。核验确认批次属于同一账号、账期、来源和批准的账单版本，重放全部对象，并按 SHA-256 和字节数将展开结果与账本分卷一一匹配。替换、遗漏或重复分卷会使核验失败。核验通过时，报告返回 `verified_pull_evidence`。手工导入可省略该字段。

项目月结使用 `billing-verify-project-close`。批准文件的顶层保留 `version`、`tenant`、`project`、`period` 和 `source`，将单账号清单的 `account`、`provider`、`revision`、`report_sha256`、可选的 `pull_evidence` 和 `totals` 放入 `accounts` 数组，每账号一项。命令按费用汇总的口径核对同一项目内已校验、当前可读的腾讯云、阿里云和华为云归属账号。在一个 PostgreSQL 只读快照内核对账号覆盖、所选来源的当前版本并逐一重放。报告记录快照时间、各账号当前版本和差异。漏报、多报、缺少该来源的账单、版本变化或任一对账失败都会返回非零状态。支持最多 64 个归属账号。

```sh
cloud-manager billing-verify-project-close approved-project-close.json > project-close-evidence.json
```

项目管理员也可在「费用 → 项目月结核验」上传同一份已批准的 JSON 文件。页面可查看各账号当前版本、按原币种比较批准金额与重放金额，并下载含原始清单 SHA-256 的核验证据。也可向 `POST /v1/tenants/{tenant}/projects/{project}/billing/close-verification` 提交清单。项目管理员的服务令牌或带 CSRF 证明的浏览器会话均可访问。有效清单即使有差异也返回 200，`passed` 和逐项结果给出结论。

CLI 和在线核验都在 PostgreSQL 主库的一个只读快照中运行。通过热备调用在线核验时返回 503。单个 API 副本同时执行一项，执行预算为 15 秒，输入清单上限 1 MiB。账本分卷与获批批次的对象原件及完成清单共用 16 MiB 字节预算。超过字节预算或 50,000 条归档明细时返回 422，可用 CLI 核验。副本正在核验其他请求时返回 429 和 `Retry-After`。月结证据反映报告记录的快照时间，账单版本变化后应重新核验。

#### 核对成本中心分摊

要在项目月结中核对分摊，使用 `version: 2`。保留版本 1 的账单批准字段，为每个账号填写 `allocation`。其中 `revision` 为当前账单上最新分摊的十进制版本字符串，`policy_sha256` 可从 `billing allocation-get` 或项目分摊汇总读取。以下片段展示需要加到每个 `accounts` 项的字段。

```json
{
  "allocation": {
    "revision": "2",
    "policy_sha256": "替换为批准的分摊规则摘要"
  }
}
```

在清单顶层填写 `allocation_totals`，每个成本中心和原币种组合只出现一次。每项必填 `center`、`currency` 和字符串 `billed_cost`，可选字符串 `effective_cost`。

```json
{
  "allocation_totals": [
    {"center": "platform", "currency": "CNY", "billed_cost": "1234.56", "effective_cost": "1100.80"},
    {"center": "platform", "currency": "USD", "billed_cost": "-12.25"}
  ]
}
```

继续使用原有的 CLI、API 或控制台上传入口。核验在同一个只读快照中重放账单，校验最新分摊的版本及规则摘要，并用归档规则重算分摊明细。只有所有账号的当前分摊都能核实时才比较项目合计。成本中心或币种缺项、多出未批准项、指定口径不可用，或金额不一致，都会使 `passed` 为 `false`。一笔汇总涉及的任一分摊缺少摊销金额时，汇总摊销金额省略。证据包含账号批准版本与当前版本、成本中心控制值与观测值，以及清单摘要。账单或分摊换版后重新批准清单。

含三家云的第 2 版项目月结可纳入签名发布验收。发布门禁会用候选 API 在当前主库重新重放，并比对已签归档。[月结发布门禁](../acceptance/release.md#三云项目月结发布证据)

## 项目费用汇总

项目管理员可在「费用 → 费用汇总」、CLI 或 `GET /v1/tenants/{tenant}/projects/{project}/billing/summary` 查询三家优先云。填写 `from`、`through`、`source` 和三位大写 `currency`。账期包含起止月，最多连续 12 个月。可用 `provider` 限定厂商。

```sh
cloud-manager billing summary TENANT PROJECT 2026-01 2026-11 native CNY
cloud-manager billing summary TENANT PROJECT 2026-01 2026-11 focus-1.0 USD \
  --provider alibaba-ecs --missing-only --limit 25
```

每月的覆盖分母是当前归属项目、已完成身份验证且可读的受支持账号。每个账号按账期和所选来源纳入最新发布版本。月度结果分别显示该月已发布账号数和在所选币种有汇总行的账号数。已发布的零记录账单也计入发布覆盖。费用使用发布版本中的原币种金额与十进制精度。只有参与金额汇总的全部账单都提供某一口径时，才显示该口径的合计。没有所选币种汇总行时，金额显示为空。

账号明细附版本、摘要和记录数，可从控制台打开对应历史版本。使用 `missing_only=true` 或 `--missing-only` 查找待导入项。该筛选和分页只影响明细，单次响应的明细和月度汇总使用同一数据库快照。明细按账期和账号排序，默认 50 条，最大 100 条。继续翻页时保留查询条件，并用上一页的 `next` 作为 `after`。每次请求读取当时的当前发布版本。

### 订阅账单自动拉取

先在费用中心将目标账单订阅到对应对象存储，再应用迁移 `0096_billing_pull`。腾讯云读 COS，阿里云读 OSS，华为云读 OBS。通过 `CLOUD_MANAGER_BILLING_PULL_PROFILES` 指定权限为 `0600` 的私有 JSON 配置文件，内容是一个任务数组。每项明确租户、归属项目、已校验账号、账期、账单来源、对象键和解析清单。拉取进程使用独立的对象读取凭据。厂商凭据授权限定到目标对象或前缀。 [腾讯云账单存储](https://cloud.tencent.com/document/product/555/61275) · [阿里云 FOCUS 订阅](https://help.aliyun.com/en/user-center/exporting-alibaba-cloud-focus1-0-preview) · [华为云消费数据存储](https://support.huaweicloud.com/intl/zh-cn/usermanual-billing/bills_topic_1000015.html)

```json
[
  {
    "tenant": "tenant",
    "project": "finance",
    "account": "cloud-account",
    "period": "2026-11",
    "source": "native",
    "generation": 1,
    "interval_seconds": 900,
    "region": "ap-guangzhou",
    "bucket": "finance-1250000000",
    "credentials": {
      "access_key_id": "<只读密钥 ID>",
      "access_key_secret": "<只读密钥>"
    },
    "objects": [
      {"key":"billing/2026-11/export.zip","format":"zip","entries":["detail-1.csv","detail-2.csv"]}
    ],
    "manifest": {
      "provider": "tencent-cvm",
      "currency": "CNY",
      "columns": {"account":"计费账号ID","period":"账期","billed":"应付金额"}
    }
  }
]
```

`objects` 支持 `csv`、单成员 `gzip` 和显式 CSV 成员列表的 `zip`。多对象配置应引用同一个已完成批次的不可变键，或启用下述完成清单。固定账期任务直接读取配置中的对象键和 ZIP 内部路径，可用 `sha256` 固定整个对象的摘要。改变同一账期任务的对象、完成清单、解析规则或调度间隔时递增 `generation`，凭据轮换可以沿用任务代次。每次最多读取 64 MiB 原件和清单，展开后的 CSV 沿用账本分卷、大小和行数上限。

订阅按账期使用可预测的对象键时，可将 `period` 替换为 `"month_window":{"utc_offset_minutes":480,"previous_months":1}`，对象键写成 `billing/{period}/export.zip` 或 `billing/{compact_period}/export.zip`。占位符分别展开为 `YYYY-MM` 和 `YYYYMM`，也可用于 ZIP 成员名。每个对象键都必须包含账期占位符。同一个租户、归属项目、账号和账单来源只能配置一个滚动任务，使用固定账期或滚动账期中的一种模式。需要用固定摘要或独立账期控制总额时，使用固定账期配置。

控制器按指定的固定 UTC 偏移计算当前账月，默认偏移为 0 分钟，允许 −720 至 +840 分钟。FOCUS 的 `manifest.offset_minutes` 必须与该偏移一致。`previous_months` 为 0 至 3，默认 0。换月后控制器自动加入新账期，继续轮询窗口内的历史账期，并停止领取退出窗口的账期。期间可用 `billing-pull` 手动拉取窗口内的账期。窗口调整保留历史账本和原件，仍可通过状态、原件和重放命令查询。供应商生成的对象键无法由账期推导时，配置具体的账期和路径。

```bash
CLOUD_MANAGER_BILLING_PULL_PROFILES=/run/secrets/cloud-manager/billing.json cloud-manager billing-pull-controller
cloud-manager billing-pull tenant finance cloud-account 2026-11 native
cloud-manager billing-pull-status tenant finance cloud-account 2026-11 native
cloud-manager billing-pull-source tenant finance cloud-account 2026-11 native OBSERVATION_SHA256 1 > original.zip
cloud-manager billing-pull-replay tenant finance cloud-account 2026-11 native OBSERVATION_SHA256
cloud-manager billing-pull-evidence tenant finance cloud-account 2026-11 native OBSERVATION_SHA256 > pull-evidence.json
```

独立控制器在不同账号之间轮转领取，每个进程最多并行拉取两项。应用 `0230_billing_pull_account_lease` 并排空旧版控制器和手动拉取进程后，同租户同账号的不同账期和来源在所有副本之间共享一个有效租约名额。账号已有任务运行时，定时任务短暂等待后重试，手动命令返回账号繁忙。收到停机信号后取消并等待在途拉取。租约、失败状态和下次执行时间保存在 PostgreSQL。多个副本可同时发现新账期，同一作用域只登记一个任务。

领取事务及其提交确认共用 5 秒超时。遇到可恢复的数据库错误时，控制器释放该次执行槽位，对同租户、同账号的所有账期和来源在当前进程内退避。等待时间从 2 秒开始，连续失败倍增至 16 秒，再由轮询领取。其他账号仍可使用可用槽位。数据库恢复后重新按持久租约和调度状态领取，数据库异常日志只记录控制器状态。

停机取消尚未提交的拉取时，控制器最多等待 5 秒释放仍属当前账号绑定的租约，并恢复领取前的结果和尝试时间。已到期的任务可由其他副本立即领取，手动拉取被取消也保留原调度。释放失败时控制器返回错误，其他副本可在原租约到期后接管。进程意外退出时同样依靠租约到期恢复。

一次拉取先读对象元数据，下载使用对应 ETag 条件，发布前复核所有对象。重复观察到同一批次时只读元数据。获取失败、对象改版或分卷不完整会留下失败状态，已发布账本保持原版本。新账单、原件及拉取状态在同一事务发布。状态命令返回观察摘要及关联账单版本，原件按对象键排序编号。重放重新解压归档原件、校验摘要，并检查选中分卷生成的账本明细与汇总。

#### 按完成清单发布账单

导出系统分批更新对象时，先执行迁移 `0218_billing_pull_completion`，再给拉取任务设置 `"completion_manifest":"billing/2026-11/SHA256SUMS"`。滚动账期可用 `billing/{period}/SHA256SUMS` 或 `billing/{compact_period}/SHA256SUMS`。清单和分卷位于同一个配置桶，给读取身份授予清单的 `HEAD` 和 `GET` 权限。

导出方在全部分卷就绪后上传清单。清单使用 `sha256sum` 格式，每行包含原件 SHA-256 和完整对象键。压缩分卷使用压缩原件的摘要。清单最多 64 KiB，须与 `objects` 一一对应，固定配置摘要也须一致。拉取时先取得清单，逐卷核对下载字节，发布前再次验证分卷和清单的 ETag。清单与分卷不匹配、对象缺失或拉取期间换版时保留上一次发布。

清单原件与账本、分卷和拉取状态在同一事务归档。用 `billing-pull-source TENANT PROJECT ACCOUNT PERIOD SOURCE OBSERVATION_SHA256 0` 导出原清单。用 `billing-pull-replay` 核对原清单、全部原件和账本明细，再用结账命令与独立批准的控制总额对账。

`billing-pull-evidence` 使用 `CLOUD_MANAGER_DATABASE_URL`，在同一个只读数据库快照中重放批次并输出验收清单。清单包括租户、项目、观察摘要、归档时间、核验时间及该快照中的账单版本和原币种汇总。用 `revision_text` 保留精确版本号。按 `objects` 中的 `number` 逐项用 `billing-pull-source` 导出原始字节，并核对 `bytes` 和 `sha256`。独立审核原件后，可将顶层 `archive_sha256` 和 `observation_sha256` 写入月结批准文件。启用完成清单时，也可使用编号 0 的 SHA-256 作为 `completion_sha256`。历史批次仍可重放，`report.current` 标明它在该快照中是否为当前版本。原件、完成清单或账本核验失败时不生成验收清单。

独立复算 `archive_sha256` 时，对 UTF-8 文本做 SHA-256。首行是固定标识 `plumego-billing-pull-archive-v1`。之后按 `number` 升序，每个对象一行，依次用制表符分隔十进制 `number`、`format`、十进制原件字节数 `bytes` 和原件小写 `sha256`。每行以 LF 结尾，包括首行和最后一行。存在完成清单时包含编号 0，压缩对象使用压缩原件的字节数和摘要。

应用 `0232_billing_pull_archive_profile` 并升级拉取进程后，新批次会留存生成观察摘要时使用的非凭据配置。重放和月结会用该批次的配置、对象 ETag 和大小、完成清单元数据重新计算摘要，后续配置换代不会影响旧批次核验。`observation_verified: true` 表示已完成复算。升级前未留存配置的批次仍按原件和账本重放规则验证，标记为 `false`。配置快照只保存在数据库内。

### 三云账单读取预算

应用 `0180_billing_read_budgets` 并排空旧账单拉取进程后，可在 `cmp_billing_read_budgets` 配置 COS、OSS 和 OBS 请求额度。每次 `HEAD` 或 `GET` 发出前，拉取进程都会核对租约、任务配置代次和当前账号绑定。同一请求须取得所有匹配规则的额度。手动拉取与定时控制器共享额度，规则跨账期生效。

```sql
INSERT INTO cmp_billing_read_budgets
    (provider,tenant_id,account_id,region,source,method,min_interval_ms)
VALUES ('alibaba-ecs','tenant-id','account-id','cn-hangzhou','focus-1.0','get',100)
ON CONFLICT (provider,tenant_id,account_id,region,source,method)
DO UPDATE SET min_interval_ms=EXCLUDED.min_interval_ms;
```

租户、账号和来源的空字符串表示全部，指定账号时须同时指定租户。地域 `*` 匹配所有对象存储地域，方法 `*` 同时匹配 `head` 与 `get`。请求间隔范围为 1 到 60000 毫秒，初始规则表为空。分离数据库角色时，账单拉取进程需要读取该表和更新 `next_at` 的权限，规则由部署角色维护。

首个请求额度不足时立即延期。后续请求可在本次 60 秒拉取期限内等待额度，等待超出期限就会延期。配置间隔时，需为同一批对象的初检、下载和发布前复核预留足够额度。

拉取状态返回 `deferred` 和下次执行时间，保留已发布版本、原件和失败计数。手动命令同时返回非零退出状态。恢复的任务重新读取对象元数据并校验 ETag，整批一致后提交。厂商限流沿用原有 `Retry-After` 退避，本地额度延期也会保留已有的更晚重试时间。

应用 `0231_billing_pull_cooldown` 并排空旧版拉取进程后，COS、OSS 或 OBS 返回 HTTP 429 等可识别的限流响应时，会同时更新当前账单的重试计划和该租户下的账号级退避。账号的所有账期、来源和控制器副本共享此期限，手动拉取会返回最早可重试时间。账号退避最短 15 秒，最长 24 小时。已登记的退避在凭据轮换后继续生效，其他账号仍可运行。

对象读取也识别 HTTP 503 XML 中 COS 和 OBS 的 `SlowDown`，以及 OSS 的 `TotalQpsLimitExceeded` 和 `ActiveRequestLimitExceeded`。503 缺少明确限流码时（例如 HEAD 返回空正文），只按当前账单的失败规则重试，仍遵守有效的 `Retry-After`。 [COS 错误码](https://cloud.tencent.com/document/api/436/7730) · [OSS 503 错误码](https://www.alibabacloud.com/help/en/oss/user-guide/http-status-code-503) · [OBS 错误码](https://support.huaweicloud.com/intl/th-th/ae-ad-1-utiltg-obs/obs_27_1601.html)

记录账单未变化、失败退避或额度延期时，拉取进程会在同一数据库事务中复核租约及当前账号绑定。拉取期间轮换凭据、暂停账号或转移所属项目后，旧租约持有者无法改写拉取结果或下一次执行时间。旧租约到期且账号恢复可读后，控制器会按现有调度继续拉取。

## 账单费用分摊

项目管理员可在控制台「费用分摊」打开「预览并发布分摊」，填写归属账号、账期、来源、精确账单版本和规则 JSON。预览使用原币种展示账单金额、摊销、目录价和价格差。编辑规则或筛选条件会清除预览，重新预览后才可发布。

先执行 `cloud-manager migrate` 应用 `0166_billing_allocation_publish`，然后更新 API 和控制台。API 接收相同的分摊规则 JSON。

- `POST /v1/tenants/{tenant}/projects/{project}/billing/allocations/preview` 使用查询参数 `account`、`period`、`source`、`revision`。返回不可变账单版本、账单 SHA-256、规则 SHA-256、当前分摊版本和按原币种汇总的预览结果。
- `POST /v1/tenants/{tenant}/projects/{project}/billing/allocations` 使用相同查询参数，另传预览的 `report_sha256` 和 `policy_sha256`。发送当前分摊版本的强 `If-Match`，首次发布为 `"0"`。版本或摘要变化返回 412。两个接口仅允许账号归属项目的管理员。
- 同一账单上已发布过的相同规则返回原收据及 ETag，保留当前版本指向。新版本与 `billing_allocation` 项目审计同事务提交。分摊与账单的版本同时提供十进制字符串，供浏览器传递精确版本。

```sh
cloud-manager billing allocation-preview TENANT PROJECT ACCOUNT PERIOD SOURCE REPORT_REVISION < policy.json
cloud-manager billing allocation-publish TENANT PROJECT ACCOUNT PERIOD SOURCE REPORT_REVISION EXPECTED_ALLOCATION_REVISION REPORT_SHA256 POLICY_SHA256 < policy.json
```

财务运维使用 `billing-allocate` 发布某个账单版本的分摊，首次发布的预期分摊版本为 `0`。后续规则变更使用当前分摊版本提交。相同规则重复发布时返回原收据，历史收据保留原版本。归属项目管理员可通过 `GET /v1/tenants/:tenant/projects/:project/billing/allocations`、`billing allocation-get` 和控制台「费用分摊」读取结果。默认查询当前账单的分摊。若当前账单已有修订，查询历史结果时显式传入对应账单版本。

```json
{
  "rules": [
    {
      "service": "compute",
      "tags": { "environment": "production" },
      "shares": [
        { "center": "product", "weight": 7500 },
        { "center": "platform", "weight": 2500 }
      ]
    }
  ]
}
```

规则按声明顺序匹配，首条匹配生效。可组合 `resource`、`service`、`region`、`category` 和 `tags` 做精确匹配。同一规则的各条件须同时满足。标签列应为 JSON 对象，匹配区分字符串、布尔值、有值为 `null` 的键和缺失键。标签格式不可识别时继续尝试其他规则，并记录已尝试解析且失败的行数。未匹配记录按 `default` 分配，省略时归入未归属成本中心。每组权重合计 10,000 基点。单次最多 64 条规则、32 个成本中心，每组最多 8 个分摊对象。 [FOCUS 1.0 标签定义](https://focus.finops.org/docs/specification/v1-0/columns/cost-and-usage/tags/)

```bash
cloud-manager billing-allocate tenant finance cloud-account 2026-11 native 1 0 allocation.json
cloud-manager billing allocation-get tenant finance cloud-account 2026-11 native 1 1
cloud-manager billing-allocation-replay tenant finance cloud-account 2026-11 native 1 1
```

按匹配规则和原币种先汇总，再按权重分摊。金额保留 12 位小数。余数按比例余量从大到小分配，余量相同时按成本中心名排序。退款保留负号，各币种合计与原账单一致。某成本中心涉及的记录缺少摊销成本或目录价时，对应总额显示为未提供。目录价可用时同时显示目录价减账单金额。参与行数可在多个成本中心重复出现，账单总行数单独显示。

收据保存账单 SHA-256、规则 SHA-256 和算法版本。分摊重放在同一个只读快照内校验指定账单版本的厂商原件、账本明细和汇总，再按归档规则重算各成本中心的原币种金额。任一校验失败时停止并返回错误。历史账单更正后，仍可指定原账单和原分摊版本进行复核。成功时随结果返回归档规则。只需核对账单时可用 `billing-replay`。

### 项目分摊汇总

项目管理员可在「费用 → 项目分摊汇总」按账期、账单来源和原币种查询跨云成本中心金额。API 为 `GET /v1/tenants/{tenant}/projects/{project}/billing/allocation-summary`。使用 `period`、`source` 和 `currency` 选择口径，可加 `provider` 限定腾讯云、阿里云或华为云。

```sh
cloud-manager billing allocation-summary TENANT PROJECT 2026-11 native CNY
cloud-manager billing allocation-summary TENANT PROJECT 2026-11 native CNY --provider tencent-cvm --limit 25
```

单次请求在同一个只读快照内读取项目归属且当前可读的账号、每个账号的当前账单及该账单的最新分摊。账号明细列出状态、账单版本和摘要、分摊版本和规则摘要。旧账单的分摊仍可按版本查看。当前账单修订后，历史分摊随即退出汇总，直到新版本发布分摊。

账单缺失、当前账单待分摊、所选币种缺失和分摊与账单不一致分别显示。费用汇总只计入和当前账单相符的分摊，区分已出账金额及已核对分摊金额。退款保留负号，全程按原币种使用十进制金额。若某个成本中心有贡献账号缺少摊销成本或目录价，该中心对应口径省略。只有覆盖范围内全部账号都已出账，且含所选币种的账号都有相符的分摊时，`coverage.complete` 才为 `true`。控制台标明部分汇总。

成本中心和账号各自分页，共用默认 50、最大 100 的 `limit`。按需将 `next_center`、`next_account` 传回为 `after_center`、`after_account`，CLI 分别使用 `--after-center` 和 `--after-account`。分页只影响明细，每次请求按当时的账单及分摊版本计算覆盖。

## 月度云预算

账号归属项目的管理员通过「云预算」、CLI 或 `/v1/tenants/:tenant/projects/:project/billing/budget` 管理预算。用账号 `account`、月份 `period`、来源 `source`、原币种 `currency` 和成本口径 `basis` 定位预算。分别用 `billed` 和 `effective` 对账单金额与摊销成本设额度。GET 读配置，POST 创建，PUT 用当前预算 `If-Match` 更新。额度使用正十进制字符串，预警百分比为 1 至 99，`enabled` 明确控制启用或停用。

```json
{"limit":"10000.00","warning_percent":80,"enabled":true}
```

```bash
cloud-manager billing budget-create tenant finance cloud-account 2026-11 native CNY billed < budget.json
cloud-manager billing budget-get tenant finance cloud-account 2026-11 native CNY billed
cloud-manager billing budget-update tenant finance cloud-account 2026-11 native CNY billed 1 < budget.json
```

系统使用该作用域的最新已发布账单，以十进制计算累计费用。达到预警比例或额度时生成当前最高级别告警。重复发布同一报表保留已有告警。账单修正使费用回落时恢复旧告警，费用口径暂不可用时保留已有告警。停用预算、停用账号或转移账号归属会恢复原作用域的预算告警。账单发布与对应告警、审计及待投递事件在同一事务提交。

预算告警在「项目告警」中仅向该项目管理员显示，详情列出账期、原币种、来源和成本口径，确认操作沿用告警版本。订阅项目告警的 Webhook 会收到开启和恢复事件，载荷包含告警级别、账号与预算标识。预算金额和累计费用通过预算查询读取。配置变更可在「项目审计」使用「云预算」类型检索。

## 项目预算

执行 `cloud-manager migrate` 应用 `0146_project_billing_budgets`，并升级 API 和 `alert-controller`。项目管理员可在「费用 → 项目预算」为腾讯云、阿里云和华为云账号配置合计额度。按账期、来源、原币种和成本口径访问 `/v1/tenants/{tenant}/projects/{project}/billing/project-budget`。使用 GET 查询、POST 创建、PUT 替换。PUT 使用当前强 ETag，提交额度、阈值、启用状态和完整账号范围。

```json
{"limit":"10000","warning_percent":80,"enabled":true,"accounts":["cvm-production","ecs-production","obs-production"]}
```

```sh
cloud-manager billing project-budget-create TENANT PROJECT 2026-11 native CNY billed < budget.json
cloud-manager billing project-budget-get TENANT PROJECT 2026-11 native CNY billed
cloud-manager billing project-budget-update TENANT PROJECT 2026-11 native CNY billed 1 < budget.json
```

每项预算可选择 1 至 100 个不同账号。新增账号须为本项目自有的已验证可读账号。已选账号在暂停或转移后仍留在原预算范围内，直到管理员显式替换。费用采用每个账号当前发布的指定来源账单。响应区分待导入、缺少所选费用口径、账号不可读及已计入，提供可用的账单版本。只有所有选定账号均提供所选币种和口径时，才返回累计费用并判断额度。

现有告警控制器按项目轮询预算。完整账单达到阈值时开启告警，完整退款修订后可恢复。观测不完整时保留原告警。显式停用可关闭告警。项目预算沿用项目告警的管理权限、确认和 Webhook 交付。变更按预算 ID 和版本写入项目审计。独立账号预算继续按账号生效。

从旧版本滚动升级时，先完成数据库迁移和所有 API 副本的更新，再创建预算。预算告警的角色过滤由新版 API 提供，预算恢复判定也在数据库中执行，旧告警控制器仍可处理原有规则。

### 成本中心预算

执行 `cloud-manager migrate` 应用 `0306_billing_cost_center_budgets`，然后升级所有 API 副本与告警控制器。项目管理员可在「费用 → 项目预算」填入成本中心。API 使用同一路径，GET、POST 和带强 ETag 的 PUT 均添加 `center=platform`。预算按项目、成本中心、账期、来源、原币种和口径分别定版。账号筛选及金额配置沿用项目预算。

```sh
cloud-manager billing project-budget-create TENANT PROJECT 2026-11 native CNY billed --center platform < budget.json
cloud-manager billing project-budget-get TENANT PROJECT 2026-11 native CNY billed --center platform
cloud-manager billing project-budget-update TENANT PROJECT 2026-11 native CNY billed 1 --center platform < budget.json
```

每个选定账号取当前账单和该账单最新发布的分摊，并核对所有成本中心的汇总与原账单一致。目标中心在分摊规则中有定义、但该币种无匹配明细时，计为零。若账号不可读、账单或分摊未发布、金额不完整、分摊与原账单不一致，或规则缺少目标中心，该账号会显示对应状态，预算暂停累计和阈值判断。控制台列出各账号的账单和分摊版本。

所有账号均计入后，控制器可开启预警、超额告警或恢复既有告警。账单换版等待分摊期间保留原告警，重新分摊的退款可触发恢复。管理员停用预算也可关闭告警。告警详情标明成本中心并链接回对应预算。开启和恢复继续沿用项目告警的事务发件箱。

## 资源标签合规

应用 `0097_tag_observations` 和 `0098_tag_policies` 后，重新盘点对应资产。项目成员可以在标签合规页查看规则和结果，管理员可以发布规则。规则按项目保存不可变历史。每类资源配置一组必填标签键，键区分大小写，对应值须含非空白字符。每类最多 24 个键，规则请求体最多 128 KiB。证据有效期为 60 至 604800 秒。发布空规则数组可停用当前项目的评估。

应用 `0148_tag_policy_alerts` 并升级 API 与 `alert-controller`。项目管理员可勾选「缺少必填标签时生成项目告警」，或在发布规则时传入 `"alert_on_noncompliance":true`。已有规则默认关闭告警。更新时省略此项会保留原设置，传入 `false` 关闭。每个项目、规则版本及资源类型最多有一条 `tag_noncompliant` 活动告警，只有归属当前项目且证据有效的违规资产能够触发。仅共享进项目的资产仍可在合规报告查看。

有效证据全部显示合规时关闭告警，证据不足时保留已有告警。规则换版、停用或已无归属该项目的相关资产时关闭原告警，新版按自身规则重新评估。告警详情显示触发时的规则版本，并链接到当前的合规报告。触发与关闭写入审计并可通过项目告警 Webhook 投递，通知不含标签键或值。CLI 可用 `cloud-manager alerts list TENANT PROJECT --rule tag_noncompliant` 查询。

盘点事务只保存标签键、观测时间及凭据版本。报告区分合规、缺少标签和证据不足。厂商未返回标签、资产待确认缺失、账号停用、凭据轮换或观测过期都可能产生证据不足。明确返回的空标签集可以判定缺少标签。报告复用资产归属与账号共享规则，只显示当前项目可见资源。标签值不进入报告及治理存储。

使用现有的 `CLOUD_MANAGER_API_URL` 和 `CLOUD_MANAGER_API_TOKEN` 配置。示例规则要求实例具备 `team` 和 `environment` 标签。

```sh
cloud-manager governance policy-create TENANT PROJECT <<'JSON'
{"max_age_seconds":3600,"rules":[{"kind":"instance","required_keys":["team","environment"]}]}
JSON
cloud-manager governance policy-get TENANT PROJECT
cloud-manager governance policy-get TENANT PROJECT 1
cloud-manager governance policy-update TENANT PROJECT 1 < policy.json
cloud-manager governance compliance TENANT PROJECT instance --state noncompliant --limit 50
```

在项目 API 下通过 `GET /governance/tag-policy` 读取，使用 `POST` 发布首版，使用带强 `If-Match` 的 `PUT` 更新。版本和审计事件同事务提交。通过 `GET /governance/tag-compliance?kind=instance` 查询，支持 `account`、`region`、`state`、`limit` 和 `cursor`。分页游标绑定筛选项及当前规则版本，换版后从第一页重新查询。

## 实例闲置分析

运行 `cloud-manager migrate`，应用 `0099_idle_schedules`、`0100_instance_idle`、`0178_inventory_read_budgets` 和 `0181_cloud_read_budgets`，并升级盘点、工作负载和告警控制器。完成腾讯云 CVM、阿里云 ECS 或华为云 ECS 的初次盘点后，可给指定实例登记监控采集计划。独立的 `idle-controller` 进程读取 `CLOUD_MANAGER_IDLE_PROFILES` 指定的私有 JSON 文件。文件格式为凭据引用到私有账号配置文件路径的映射，文件权限与盘点控制器相同。凭据需要能校验账号身份并读取目标地域的实例监控数据。

```sh
cloud-manager idle-schedule TENANT ACCOUNT REGION INSTANCE 24h
CLOUD_MANAGER_IDLE_PROFILES=/run/secrets/cloud-manager/idle-profiles.json cloud-manager idle-controller
cloud-manager governance idle TENANT PROJECT --state candidate --limit 50
cloud-manager idle-schedule TENANT ACCOUNT REGION INSTANCE off
```

同时拥有云账号和实例的项目管理员可在「云账号管理 → 盘点计划」选择「实例闲置分析」，填写地域、实例 ID 和间隔。项目 CLI 与控制台使用同一组 `/inventory-schedules` 接口，登记、启停和立即排队均写入项目审计。

```sh
cloud-manager cloud-accounts schedule-add TENANT PROJECT ACCOUNT <<'JSON'
{"kind":"instance-idle","region":"ap-guangzhou","target_id":"ins-123","interval_seconds":86400,"enabled":true}
JSON
cloud-manager cloud-accounts schedules TENANT PROJECT ACCOUNT
cloud-manager cloud-accounts schedule-change TENANT PROJECT ACCOUNT SCHEDULE_ID REVISION <<'JSON'
{"interval_seconds":86400,"enabled":false}
JSON
```

采集间隔为 1 至 24 小时。实例转出项目后，账号所属项目仍可停用原计划，重新启用或立即排队须再次核对归属。部署侧 `idle-schedule` 命令修改计划后，项目管理员需要重新读取版本再保存。

每个采集进程同一时间处理一项计划，采集超时为 90 秒，租约为 2 分钟。限流按厂商提供的重试时间退避。进程停机释放尚未完成的租约。停用计划阻止旧领取发布，已有证据仍按新鲜度规则展示。

每次身份校验和指标请求发送前，控制器核对租约及当前凭据，并申请共享读取预算。可在 `cmp_inventory_read_budgets` 使用 `schedule_kind='instance-idle'` 为闲置采集单独设限。首个身份或指标请求受限，或者同一轮采集无法在等待期限内恢复额度时，控制器释放租约，按可用时刻重新安排，保留失败次数和上一份已核验的证据。

`0241_idle_read_cooldowns` 将厂商限流退避按厂商和远端账号保存。退避期间同账号的闲置计划跨地域暂停领取，已持租约的副本也须在下一次出站前检查。其他账号和普通盘点继续独立运行。轮换凭据或失去租约的旧请求无法延长退避。升级前先执行 `cloud-manager migrate`。分离数据库角色时，API、普通盘点和闲置采集角色须能读取 `cmp_idle_read_cooldowns`，闲置采集角色还须能插入和更新。

分析窗口为结束于上一完整 UTC 小时边界的七天时段，预留至少一小时给厂商上报。腾讯云采用主机基础 CPU 与内外网双向小时最大值。阿里云通过 ECS 实例监控读取十分钟样本，将双向内外网流量换算为字节每秒。华为云使用 CES 的 ECS 小时最大值。窗口中任何已知 CPU 样本超过 5%，或任何已知网络样本超过 64 KiB/s，结果为「观察到活动」。只有 CPU 和网络样本全部存在且均未超过阈值，才列为「低活动候选」。未采样、过期盘点、归属或凭据变化以及数据有缺口时显示「证据不足」。本地确认未运行的实例单独显示。

结果用于人工核查。腾讯云公网指标覆盖厂商提供的 IPv4 统计，阿里云的网络速率是十分钟区间平均值。查询同时返回厂商、窗口、采样间隔、样本覆盖、峰值和规范采样摘要。只保存每个实例最新采集窗口的摘要及其校验指纹。采集失败保留上一份证据，窗口结束超过 30 小时后停止用于判断。

项目成员可使用「实例闲置分析」控制台、CLI，或调用 `GET /v1/tenants/{tenant}/projects/{project}/governance/idle-instances`。列表复用当前资产可见性，支持账号、地域、结果状态和游标筛选。结果不会触发云端停机或回收。

同时拥有云账号和实例的项目还会看到 `collection`。它区分未配置、已停用、厂商退避、采集中、已安排和已到期待采集。已知的未来可领取时刻以 `next_at` 返回，实际领取还受预算和租约约束。采集状态和指标结论分别展示，退避期间仍可查看有效的历史指标。仅通过共享获得访问权的项目继续按原授权读取指标证据。

腾讯云与阿里云均限制监控接口调用量，腾讯云超出免费额度时需要开通计费。各厂商的真实凭据、地域覆盖、指标口径和调用预算仍需针对目标环境验收。[腾讯云监控 API](https://cloud.tencent.com/document/api/248/31014) · [腾讯云 CVM 指标](https://cloud.tencent.com/document/product/248/6843//) · [阿里云实例监控](https://help.aliyun.com/en/ecs/developer-reference/api-ecs-2014-05-26-describeinstancemonitordata) · [华为云 CES API](https://support.huaweicloud.com/intl/zh-cn/api-ces/ces_03_0034.html) · [华为云 ECS 基础指标](https://support.huaweicloud.com/intl/zh-cn/usermanual-ecs/ecs_03_1002.html)

## 云盘与弹性公网 IP 闲置资源

应用 `0251_idle_resource_evidence` 后升级 API 和盘点控制器，重新完成一次云盘及弹性公网 IP 的普通盘点。可在控制台「费用 → 闲置资源」按账号、地域和资源类型筛选，查看观测时间、完整盘点时间和云盘容量，并从资源名称进入资产清单。

候选来自腾讯云、阿里云和华为云的当前凭据及最近 30 小时内完成的最新盘点。云盘需要厂商报告未挂载，并有数据盘或明确非启动盘的证据。IPv4 弹性公网 IP 需要厂商报告未绑定，且没有关联信息。盘点未完成、记录已过期或缺失、凭据换版以及有未结操作的资源会退出结果。候选用于人工核查。

`GET /v1/tenants/{tenant}/projects/{project}/governance/idle-resources` 支持 `account`、`region`、`kind=volume|elastic-ip`、`cursor` 和 `limit`。项目成员按实时资产授权读取。续页时沿用原筛选条件并传入响应 `next`。

```sh
cloud-manager governance idle-resources TENANT PROJECT --kind volume --limit 50
cloud-manager governance idle-resources TENANT PROJECT --kind elastic-ip --account ACCOUNT
```
