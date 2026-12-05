# 组织、项目和云账号

[返回云管文档目录](../../README.md)

## 项目成员

### 初始化租户、项目和人员身份

安装运维人员运行 `cloud-manager migrate` 应用 `0186_identity_install`，再用安装数据库角色执行 `cloud-manager identity bootstrap < project.json`。命令读取 `CLOUD_MANAGER_DATABASE_URL`。配置示例见下方，`issuer` 和 `subject` 分别使用已配置 OIDC 网关的发行者和经核对的稳定 `sub`。

```json
{
  "tenant": "engineering",
  "project": "production",
  "principal": "initial-admin",
  "issuer": "https://identity.example.com/realms/engineering",
  "subject": "stable-provider-subject"
}
```

命令可以同时创建租户和首个项目，也可以在已有租户内创建新项目。项目、必要的人类身份、初始管理员授权和审计同事务提交。相同配置重试返回 `"created":false`，权限以当前成员记录为准。旧项目或身份绑定冲突时返回失败。该命令由安装侧执行，浏览器继续通过受信任的 OIDC 网关登录。

应用 `0354_operation_worker_pool_rotation` 后，为新租户初始化时，安装数据库角色还需要向短操作池和长操作池的租户轮转表插入记录。 [执行池数据库权限](../operations/recovery-and-events.md#执行池与连接预算)

为已有租户登记其他人员时，使用相同的 JSON 字段并省略 `project`，调用 `cloud-manager identity register-human < identity.json`。随后由项目管理员在「治理 → 项目成员」授予项目访问。安装历史可用 `cloud-manager identity history TENANT --limit 50` 查询，下一页把 `next_after` 传给 `--after`。历史显示数据库执行角色和本地标识，项目初始化还会出现在项目审计中。

### 停用与恢复人员身份

运行完整的 `cloud-manager migrate` 应用身份状态迁移和在线索引。升级所有 API 副本后，安装运维人员可使用现有数据库连接执行租户级停用与恢复。

```sh
cloud-manager identity human-get TENANT PRINCIPAL
cloud-manager identity human-set TENANT PRINCIPAL CURRENT_REVISION disable
cloud-manager identity human-set TENANT PRINCIPAL CURRENT_REVISION enable
```

`human-set` 只接受当前人员身份版本。重复设置当前状态保留该版本。停用立即使该租户中的浏览器会话失效，相关项目的有效成员代次随事务推进。恢复后人员需重新登录，先前捕获旧代次且尚未发往云端的操作无法继续派发。项目中只有该人员能管理时，停用返回冲突。安装和项目审计随状态变更一同提交，其他租户的同名身份独立处理。

### 租户项目管理

运行 `cloud-manager migrate` 应用 `0189_tenant_project_administration`。安装运维人员可给已登记的人员账号或部署级服务身份授予租户管理权。项目托管服务账号无法获得该授权。

```sh
cloud-manager identity tenant-admin-set TENANT PRINCIPAL 0 enable
cloud-manager identity tenant-admin-get TENANT PRINCIPAL
cloud-manager identity tenant-admin-set TENANT PRINCIPAL CURRENT_REVISION disable
```

首次授权使用版本 `0`，之后传入读取到的授权版本。相同状态保留当前版本，旧版本返回冲突。撤销在后续租户管理请求中立即生效，已有项目权限仍按项目成员记录执行。

租户管理员可打开控制台的「租户项目管理」。即使尚未加入任何项目，也能查看本租户项目标识和审计。进入项目工作区仍需该项目的成员授权。创建项目时须指定本租户内已启用的人员账号作为首位项目管理员，项目、成员和两级审计同事务提交。

- `GET /v1/tenants/{tenant}/projects` 列出项目和当前身份可选的项目角色。使用 `limit`、`after` 分页，下一页游标为 `next`。
- `POST /v1/tenants/{tenant}/projects` 接受 `{"id":"engineering","initial_admin":"oncall"}`。成功返回 201 和 `created:true`。相同创建参数重新提交返回 201 和 `created:false`，其他同名请求返回 409。
- `GET /v1/tenants/{tenant}/administration/audit` 返回授权、项目创建、组织变更和项目归属事件，使用 `limit`、`after` 分页，下一页游标为 `next_after`。

对部署级租户管理服务身份，可使用配置的 API 地址和 Bearer 凭据执行 `cloud-manager tenant projects TENANT`、`cloud-manager tenant project-create TENANT < project.json` 及 `cloud-manager tenant audit TENANT`。

### 组织层级与项目归属

运行 `cloud-manager migrate` 应用 `0190_tenant_organizations`。已有项目初始为未归属，项目目录同时返回当前 `organization` 和 `organization_revision`。租户管理员可在「租户项目管理 → 组织管理」创建、改名、移动、归档和恢复组织，也可在项目目录调整项目归属。项目资源权限由各项目的成员记录决定。

- `GET /v1/tenants/{tenant}/organizations` 按标识列出该租户的组织，包含已归档组织和上级标识。分页参数为 `limit` 和 `after`，下一页游标是 `next`。
- `GET` 和 `PUT /v1/tenants/{tenant}/organizations/{organization}` 读取或设置组织。写入示例 `{"name":"工程团队","parent":"engineering","active":true}`。省略 `parent` 或传空字符串可放在顶级。`active:false` 归档组织，先移出所属项目并归档或移出启用的子组织。恢复时上级组织须已启用。
- `GET` 和 `PUT /v1/tenants/{tenant}/projects/{project}/organization` 读取或设置项目归属。`{"organization":"engineering"}` 指定同租户已启用的组织，空字符串解除归属。
- 两个写入接口都使用 `If-Match`。新组织和从未设置归属的项目使用 `"0"`，之后用读取到的 `ETag`。版本不一致返回 412，归档冲突、环形层级和向已归档组织分配项目返回 409。重复设置相同状态时保留当前版本。
- 创建项目可传 `organization`。首次成功时，项目、首位管理员、组织归属和审计同事务提交。重放按原项目、初始管理员及组织参数匹配，即使之后移动了项目。组织变更及归属调整可在租户管理审计中查询。

```sh
cloud-manager tenant organizations TENANT --limit 50
cloud-manager tenant organization-get TENANT ORGANIZATION
cloud-manager tenant organization-set TENANT ORGANIZATION REVISION < organization.json
cloud-manager tenant project-organization-get TENANT PROJECT
cloud-manager tenant project-organization-set TENANT PROJECT REVISION < assignment.json
```

### 查询及变更成员

运行 `migrate` 应用 `0184_project_member_admin`。项目管理员可在控制台「治理 → 项目成员」查看名单，为同租户已登记的人员或服务身份授予角色，或编辑已有角色及撤销项目访问。服务身份可使用自己已有的服务凭据，浏览器仍使用现有同源会话和 CSRF 校验。

- `GET /v1/tenants/{tenant}/projects/{project}/members` 按身份 ID 分页，默认 50 条，最多 100 条。下一页把 `next` 传给 `after`。
- `GET /v1/tenants/{tenant}/projects/{project}/members/{principal}` 返回角色、访问状态、身份类型、身份启停状态及版本 `ETag`。
- `PUT /v1/tenants/{tenant}/projects/{project}/members/{principal}` 接受 `role` 和 `active`。新成员使用 `If-Match: "0"`，已有成员用当前 `ETag`。角色可选 `viewer`、`operator`、`approver`、`admin`。版本变化返回 412，移除最后一名有效管理员或为已停用身份启用访问返回 409。

撤销保留成员记录，后续可按新版本恢复。对项目的后续授权检查使用当前成员代次，已有服务凭据或浏览器会话在没有项目访问权时会被拒绝。写入和 `project_access` 审计在同一事务提交，重复提交相同状态且版本有效时保留版本和审计记录。成员列表只包含本项目的成员。

```sh
cloud-manager governance members TENANT PROJECT --limit 50
cloud-manager governance member-get TENANT PROJECT PRINCIPAL
printf '%s\n' '{"role":"viewer","active":true}' | cloud-manager governance member-set TENANT PROJECT PRINCIPAL 0
cloud-manager audit list TENANT PROJECT --category project_access
```

人员身份由安装侧登记并绑定 OIDC 身份。已由部署侧登记的服务身份仍可按原方式管理。项目专用服务身份也可由项目管理员登记。

### 项目专用服务账号

运行 `cloud-manager migrate` 应用 `0185_project_service_accounts`。管理员可在「治理 → 服务账号」登记、编辑项目访问并管理凭据。新账号使用租户内唯一的 `principal` 和初始 `role`，固定归属创建项目。已有的部署侧服务身份继续使用既有配置流程。

在服务凭据的使用方生成至少 32 个随机字节。下例将 32 个随机字节编码为一个不带换行的 Bearer 字符串，原文应交付给工作负载的凭据存储。

```sh
umask 077
credential_file=$(mktemp)
openssl rand -hex 32 | tr -d '\n' > "$credential_file"
openssl dgst -sha256 -r "$credential_file" | awk '{print $1}'
```

把输出的摘要填入控制台或 `credential-digest.json` 的 `sha256`，同时设置 `ttl_seconds`（60 秒至 90 天）。响应只提供凭据 ID、状态和时间。需要平滑轮换时先签发新凭据，切换工作负载后按旧 ID 撤销。若请求同时包含旧凭据 ID `replaces`，签发新凭据和撤销旧凭据在同一事务完成。项目成员停用会阻断项目访问，恢复后未撤销且仍有效的凭据可再次访问。已撤销的凭据无法恢复。

```sh
printf '%s\n' '{"principal":"inventory-reader","role":"viewer"}' |
  cloud-manager governance service-account-create TENANT PROJECT
cloud-manager governance service-accounts TENANT PROJECT
cloud-manager governance service-credential-issue TENANT PROJECT inventory-reader < credential-digest.json
cloud-manager governance service-credentials TENANT PROJECT inventory-reader
cloud-manager governance service-credential-revoke TENANT PROJECT inventory-reader CREDENTIAL_ID
```

交接管理权时，项目专用服务账号至少要有一条仍有效的凭据。单独撤销项目最后一个可用的管理员凭据返回 409，可通过原子轮换替换。有效期照常生效，需在到期前轮换。

签发或轮换的响应丢失时，可按同一账号、摘要、有效期参数及旧凭据 ID 重试。返回原凭据 ID 和当前状态，原有效期不变。

API 在 `/v1/tenants/{tenant}/projects/{project}/service-accounts` 提供列表和登记，在 `/{principal}/credentials` 提供列表和签发，在 `/{principal}/credentials/{credential}` 提供幂等 `DELETE`。列表按 `next`、`after` 分页。审计归入 `project_access`，记录执行者及账号或凭据 ID。浏览器写入沿用同源和 CSRF 校验。

## 云账号管理 API

项目管理员通过 `POST /v1/tenants/{tenant}/projects/{project}/cloud-accounts` 登记账号。正文提供 `id`、`provider` 和 `credential_ref`。程序返回账号元数据、`Location` 和 `ETag`。账号详情通过 `GET {Location}` 读取，凭据引用和厂商凭据不会出现在响应里。

控制台「云账号管理」分页列出当前项目的自有账号，可登记账号、核对校验状态、轮换凭据引用、停用或恢复，并管理共享与转移。共享给当前项目的账号仍通过资产列表访问，由来源项目管理。添加共享和转移时，控制台仅提供当前身份可管理的其他项目。撤销已有共享由来源项目发起。

`GET /cloud-accounts` 按账号 ID 排序，`GET /cloud-accounts/{account}/grants` 按共享项目 ID 排序。使用项目 API 前缀，默认 50 条，最多 100 条，续页使用上一页返回的 `next` 作为 `after`。共享列表返回项目 ID 和 `allow_write`。两种列表均需要来源项目管理员权限。

```sh
cloud-manager cloud-accounts list TENANT PROJECT
cloud-manager cloud-accounts get TENANT PROJECT ACCOUNT
cloud-manager cloud-accounts grants TENANT PROJECT ACCOUNT
cloud-manager cloud-accounts register TENANT PROJECT < account.json
cloud-manager cloud-accounts change TENANT PROJECT ACCOUNT REVISION < change.json
```

`PATCH {Location}` 要求当前的强 `If-Match`。正文的 `action` 支持以下取值。

| 操作 | 行为 |
| --- | --- |
| `rotate` | 提供新 `credential_ref`。账号进入待校验，已停用账号保持停用。 |
| `suspend` | 停止下一次盘点领取，并拒绝旧代次提交。 |
| `resume` | 已停用账号重新进入待校验。 |
| `enable-write` | 项目管理员为已验证且当前只读的腾讯云、阿里云、华为云、AWS 或 OpenStack 账号开启写入受理。 |
| `disable-write` | 将已开启写入的通用云账号恢复为只读并递增账号版本。 |
| `share` | 提供 `target_project` 并需要源、目标项目管理权，添加只读共享。 |
| `unshare` | 提供 `target_project`，由来源项目撤销共享。 |
| `transfer` | 提供同租户的 `target_project` 并需要双方管理权。转移归属时清除既有共享授权。 |

首次登记、轮换或恢复后，在管理端使用厂商对应的 `verify-tencent`、`verify-alibaba`、`verify-huawei`、`verify-openstack`、`verify-aws`、`verify-vsphere` 或 `verify-redfish` 命令验证绑定。验证成功后进入只读，已固定的远端标识须与厂商返回一致。控制台的待校验详情会显示对应命令。账号 API 变更与脱敏审计记录同事务提交。缺少当前 ETag 或提交旧版本返回 412，重新读取账号后再确认变更。

使用通用云账号写入开关前执行 `cloud-manager migrate`，应用 `0135_account_write_mode`。管理员可在账号详情确认开启或关闭，也可用 `cloud-accounts change` 提交相应动作。写入受理仍须满足每项操作的资源归属、审批、配额和 Worker 厂商开关。共享的只读授权仍保持只读，Redfish 使用独立的电源操作开关，VMware vSphere 只读纳管。

关闭后可继续盘点。Worker 在记录派发前复查账号版本和尚可使用的写入权限，旧版本任务即使在重新开启后也无法通过。已越过派发记录点的请求仍可能在厂商侧完成。对结果不明的操作，按该动作的证据要求由独立审批人续查或登记人工处置。开关变更在项目审计的 `account` 类别可查询。

### 操作放量策略

迁移 `0142_operation_rollout` 后，腾讯云、阿里云和华为云的自有账号支持按地域与动作配置白名单。项目管理员在 `{Location}/operation-rollout` 使用 GET 查询和 PUT 替换。PUT 携带策略的当前 `If-Match`，首次配置使用 `"0"`，正文示例为 `{"rules":[{"region":"ap-guangzhou","action":"start"}]}`。当前版本为 `"0"` 时沿用已有账号写入规则。提交空数组冻结新的受理和派发，已有策略的版本与变更记录保留在数据库和项目审计。

浏览器入口为「云账号管理 → 账号详情 → 操作放量策略」。管理员可查看生效版本、添加或移除规则、保存白名单，或确认冻结。地域与动作按操作记录的原始值精确匹配。实例开机、关机和重启分别使用 `start`、`stop` 和 `reboot`，全局 DNS 的地域使用 `global`。遇到版本冲突时，先读取最新策略，再按需编辑。冻结后可添加白名单并保存，逐项恢复受理和派发资格。

审批人批准时与 Worker 派发前均核对受理时保存的策略版本，镜像复制同时核对源和目标。旧版待审批申请可由审批人拒绝，再按当前策略提交新申请。此前已经完成的审批仍可读取原回执。旧版已入队的任务不会派发，已登记派发的操作继续按现有授权只读观测。

应用迁移 `0197_rollout_image_copy_pairs` 后，`copy-image` 可选填 `copy_direction`、`peer_account` 和 `peer_region`。三项一起填写。源账号将本地域标记为 `source` 并填写目标账号和地域，目标账号将本地域标记为 `destination` 并填写源账号和地域。同账号复制在同一策略中保存两条规则。同一地域只能选用兼容规则或一组定向规则。受理、审批及派发分别核对精确配对。旧规则保留原行为，严格发布核验要求启用的复制规则均明确配对。

启用策略前先升级所有 API 和 Worker 副本。回退到早于该迁移的程序前，先将放量策略设为空并关闭受影响账号的写入，再排空 Worker。恢复候选程序时，保留空策略直至所有 API 和 Worker 副本就绪，随后按批准范围重新放行。

```sh
cloud-manager cloud-accounts rollout TENANT PROJECT ACCOUNT
cloud-manager cloud-accounts rollout-replace TENANT PROJECT ACCOUNT REVISION < rollout.json
```

`cloud-manager operations rollout TENANT PROJECT` 从 PostgreSQL 主库读取三云启写账号的放量快照，包含自有账号和可写共享账号，以及当前策略版本和凭据版本。API 连接到热备时返回 503。发布策略启用 `require_rollout_coverage` 后，每条开放规则须有匹配当前两个版本的成功派发用例。操作详情的 `rollout_binding` 返回受理时保存的版本，跨地域镜像复制同时校验源端和目标端。[放量范围验收](../acceptance/release.md#核对当前三云放量范围)

放量快照还返回恢复状态。全局派发冻结期间严格放量门禁失败。解冻后重新采集实时派发证据，以及启用严格预检覆盖时所需的预检报告。[恢复后的放量验收](../acceptance/release.md#核对当前三云放量范围)
