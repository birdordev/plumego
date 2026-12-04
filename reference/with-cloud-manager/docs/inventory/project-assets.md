# 项目资产与盘点控制器

[返回云管文档目录](../../README.md)

## 项目资产 API

`GET /v1/tenants/{tenant}/projects/{project}/assets` 读取本地观测结果。以项目所属的服务主体凭据发送 `Authorization: Bearer …`。部署的凭据登记流程将至少 32 字节的随机凭据交付服务主体，并只在 `cmp_service_tokens` 保存其 SHA-256 二进制摘要、主体标识和有效期。更新撤销时间可立即停用后续请求。授权需同时满足同租户、有效项目成员，以及账号归属或共享授权。

可选查询参数包括 `account`、`region`、`kind`、`q`、`ownership`、`limit` 和 `cursor`。默认每页 50 条，上限 200 条。翻页沿用前页筛选参数。返回厂商状态、本地盘点状态、观测时间及最近完整扫描时间。资源列表为实时分页，期间发生的资产变更可能出现在后续页。合同由 `GET /openapi.json` 提供。

跨账号实例搜索的关键词达到三个 Unicode 字符时，`cloud-manager migrate` 并发构建的 GIN 索引可用于筛选候选资产。查询仍按完整关键词、租户和项目权限过滤，再按原顺序分页。`0202_inventory_instance_search_binding` 会先绑定索引函数的数据库依赖，随后执行或恢复 `0201_inventory_instance_search_index`。索引构建中断后可以重跑迁移，短关键词继续使用普通搜索路径。

控制台「资源清单」提供资产变化记录、拓扑和 CSV 下载。入口使用已提交的搜索词、账号、地域、资源类型及归属来源筛选。变化和拓扑在详情抽屉里独立分页，各自使用当前接口返回的游标。快速 CSV 下载最多 2000 条，较大的清单可使用同一工具栏的「大批量导出 CSV」。

配置 `CLOUD_MANAGER_API_URL` 和 `CLOUD_MANAGER_API_TOKEN` 后，可以使用 CLI 执行同一查询。前三条命令输出单页 JSON，继续读取时保持筛选条件并把上一页的 `next` 传给 `--cursor`。拓扑每页最多 50 个源资产。导出命令直接输出 CSV，支持筛选参数。

```sh
cloud-manager assets list TENANT PROJECT --kind instance --account ACCOUNT --limit 50
cloud-manager assets changes TENANT PROJECT --kind instance --region REGION
cloud-manager assets topology TENANT PROJECT --kind instance --q ASSET_ID
cloud-manager assets export TENANT PROJECT --kind instance --account ACCOUNT > assets.csv
```

## 定时盘点控制器

应用 `0136_inventory_schedule_config` 并更新 API 与盘点控制器。腾讯云、阿里云和华为云的项目管理员可在「云账号管理 → 盘点计划」按账号、地域和资源类型登记、调整间隔、停用、恢复或立即排队。启用计划要求账号已完成身份校验。原有计划以版本 1 纳入管理。运维也可通过 `cmp_inventory_schedules` 管理其他厂商和专项计划。间隔为 60 秒至 7 天。`region` 盘点使用空地域，`dns-zone`、`object-bucket` 和两类对象桶配置计划使用 `global`。普通盘点的 `target_id` 为空，节点池快照计划使用父集群 ID。

账号路径下的 `GET /inventory-schedules` 返回分页计划，使用 `limit` 和 `after`。用 `POST /inventory-schedules` 登记，提交 `region`、`kind`、`interval_seconds`、`enabled`。用 `PATCH /inventory-schedules/{id}` 更新，提交 `interval_seconds`、`enabled` 和可选的 `run_now`，同时使用当前版本的强 `If-Match`。立即排队由已部署的控制器领取。计划变更记录进项目审计。

应用 `0227_inventory_schedule_failure` 后升级 API 和控制器。计划最近一次已结算的失败或限流可通过 `last_failure_reason` 区分。控制台在「最近结果」显示本地化说明，CLI 输出原因代码。代码包括 `cursor_loop`、`expired_cursor`、`unauthorized`、`throttled`、`transient`、`invalid_response`、`unsupported`、`stale_scope`、`deadline_exceeded` 和 `execution_failed`。代码取自平台维护的分类。成功后清除失败原因，额度延期保留最近一次已结算结果。旧控制器结算的记录省略此字段，回退期间仍可继续领取和结算。

控制器在结算和额度延期时重新核对领取所用的账号凭据代次。轮换或停用使旧代次失效时，旧领取仅释放自己的计划和账号租约。既有结算结果保留，到期计划可由当前凭据重新领取。停机时收到的限流反馈也要通过凭据核对，才能设置账号冷却。

应用 `0170_database_observation_schedules` 并升级 API 与控制器后，三家优先云的自有账号管理员可登记「数据库备份」和「数据库可恢复时间」。`kind` 分别为 `database-backups` 和 `database-restore-windows`。两者都需指定数据库所在地域和 `target_id`，实例须已盘点、在当前项目可见并支持对应厂商接口。控制器按同一账号的租约及限流预算运行，完整读取后将快照和计划结果一同提交。计划停用、凭据轮换或父实例观测变化会拒绝旧结果，限流和读失败保留上一份有效快照。专项计划不计入全量盘点新鲜度。

三家优先云的自有账号管理员也可管理节点池、工作负载快照和工作负载持续订阅。三类计划均填写父集群所在地域及集群 ID。登记和启用会核对当前凭据代次下可见的父集群。集群移出项目后仍可停用原计划，继续启用须重新通过可见性检查。停用推进计划栅栏，已领取的旧任务无法发布结果。持续订阅的间隔字段用于新鲜度判断，成功后按订阅循环继续领取。私有采集配置和对应控制器由部署侧统一配置。

```sh
cloud-manager cloud-accounts schedules TENANT PROJECT ACCOUNT
cloud-manager cloud-accounts schedule-add TENANT PROJECT ACCOUNT < schedule.json
cloud-manager cloud-accounts schedule-change TENANT PROJECT ACCOUNT ID REVISION < change.json
```

```sql
INSERT INTO cmp_inventory_schedules (tenant_id, account_id, region, kind, interval_seconds)
VALUES ('tenant-id', 'account-id', 'RegionOne', 'instance', 600);
```

`CLOUD_MANAGER_CONTROLLER_PROFILES` 指向私有 JSON 文件，格式为凭据引用到对应厂商私有配置文件路径的映射。以 `go run ./cmd/cloud-manager controller` 运行。每个控制器进程串行执行盘点，可由多个进程共享数据库领取不同计划。

运行中的盘点、Kubernetes 实时订阅、闲置分析和实例规格采集在数据库短暂断连、切换为只读或遇到可重试事务冲突时保留进程。领取单次最多等待 5 秒，恢复退避最长 5 秒。结算最多用 5 秒在原代次内重试已取得的结果。若期间无法提交，按现有租约到期机制接管。领取与结算遇到表结构缺失、权限错误或认证失败时，仍向进程入口返回错误。

腾讯云、阿里云、华为云、AWS、OpenStack、vSphere 和 Redfish 的普通定时盘点均在读取及提交每一页时核对计划租约和凭据版本。停用、租约过期或接管后返回的页面会被拒绝。恢复计划后，同一凭据版本可从已经提交的游标续读。滚动升级时排空旧版控制器，确保所有副本执行相同的校验。

应用 `0137_inventory_account_dispatch` 后，先排空旧版普通盘点控制器，再启动新版副本。同一租户的同一云账号在所有新版副本中同时领取至多一项普通盘点计划。空闲账号按最久未领取优先，账号内仍按计划到期时间领取。收到厂商限流后，该账号的其他普通计划也等待退避窗口，其他账号保持可领取。同一账号的节点池及工作负载周期快照也使用此限制。独立 CLI 扫描、闲置采集和 Kubernetes 实时订阅仍沿原执行路径。列表的 `next_at` 是单条计划的计划时间，实际领取还受共享冷却及当前租约约束。

应用 `0138_inventory_tenant_dispatch` 并升级普通盘点控制器后，下一次领取先按租户最久未领取排序，再按该租户的账号和计划排序。轮次与账号及计划租约一同提交。暂时被锁定的候选会跳过，可用执行能力可继续分配给其他候选。只有一个租户可领取时仍可同时处理多个独立账号。轮转在执行能力释放时生效，已领取的计划继续执行。

### 事件触发盘点

运行 `cloud-manager migrate` 应用 `0191_inventory_event_refresh`。先排空旧版普通盘点控制器并由新版本接手，再启用新 API 的事件接入。腾讯云、阿里云和华为云的账号可以配置项目服务身份作为事件来源。项目管理员在「云账号管理 → 盘点事件来源」授予、撤销或恢复权限。服务身份需要所属项目的有效成员权限，账号转移会撤销原项目的事件来源授权。

使用受信任的转发程序验证云端事件来源，将其归一化为 `id`、`region` 和 `kind`。`id` 填可重试的稳定事件标识，最长 192 个 ASCII 字符，支持字母、数字及 `_.:/-`，首字符是字母或数字。地域和类型必须对应已有且启用的普通盘点计划。区域清单使用空地域，DNS 区和对象桶使用 `global`。提交只接受被授予当前账号权限的服务 Bearer 凭据。

- `GET /v1/tenants/{tenant}/projects/{project}/cloud-accounts/{account}/inventory-event-sources` 按服务身份标识分页，使用 `limit` 和 `after`，下一页游标是 `next`。
- 在同一路径加 `/{principal}` 可读取或 `PUT` 设置授权。写入 `{"active":true}` 或 `{"active":false}`，新授权使用 `If-Match: "0"`，后续使用当前 `ETag`。保存和撤销写入项目审计。
- `POST /v1/tenants/{tenant}/projects/{project}/cloud-accounts/{account}/inventory-events` 接受 `{"id":"notice-123","region":"ap-guangzhou","kind":"instance"}`，持久受理后返回 202、`schedule_id`、`accepted_at` 和 `duplicate`。同一来源和账号的相同事件重试返回原回执，复用事件标识指定不同范围返回 409。

收到事件时，当前盘点仍使用原租约和检查点。若盘点在运行或有待恢复的检查点，控制器完成本轮后合并安排一次后续盘点。失败或限流后保留待刷新标记和已有退避。事件只安排控制器盘点，资产变化由厂商读取和原有盘点规则确认。

数据库短暂失败时，受理在请求期限内重试并重新核对来源授权。如果已提交但数据库响应丢失，重新核对后返回原回执，`duplicate` 为 `true`。授权在重试前已撤销时，返回 403，先前已受理的刷新仍按原计划执行。

```sh
cloud-manager cloud-accounts inventory-event-sources TENANT PROJECT ACCOUNT
cloud-manager cloud-accounts inventory-event-source-get TENANT PROJECT ACCOUNT PRINCIPAL
cloud-manager cloud-accounts inventory-event-source-set TENANT PROJECT ACCOUNT PRINCIPAL REVISION < grant.json
cloud-manager cloud-accounts inventory-event-submit TENANT PROJECT ACCOUNT < event.json
cloud-manager inventory-events-purge
```

前四个命令复用 `CLOUD_MANAGER_API_URL` 和 `CLOUD_MANAGER_API_TOKEN`。为来源分配独立服务凭据，转发时使用该身份。清理命令每次删除最多 1,000 条超过七天的回执和最多 1,000 条到期的 Kubernetes Job 失败证据，返回本次删除的总数。超过保留期且回执已清理的同标识投递会作为新事件受理。 [Job 告警证据](../operations/project-operations.md#项目告警)

三家云也可直接使用仓库提供的私有事件函数转发原始实例通知。`POST /v1/tenants/{tenant}/projects/{project}/cloud-accounts/{account}/inventory-events/native` 使用同一来源授权与持久回执。服务端按云账号当前已核验的厂商和身份选择解析器，并检查通知中的地域、账号及项目字段。CLI 可用 `cloud-manager cloud-accounts inventory-event-submit-native TENANT PROJECT ACCOUNT < notice.json` 提交相同格式。函数部署、支持的通知和错误重试见 [原始实例事件接入](../../deploy/inventory-event-function/README.md)。

Redfish 账号使用同一套项目事件来源授权。BMC 可向 `inventory-events/redfish` 投递标准事件，触发已核验站点的裸金属盘点。 [Redfish 事件触发盘点](../virtualization/bare-metal.md#redfish-事件触发盘点)

#### 三云定时盘点读取预算

应用 `0178_inventory_read_budgets` 并升级普通盘点控制器后，可在 `cmp_inventory_read_budgets` 为腾讯云、阿里云和华为云配置共享请求间隔。每个 JSON 或 XML 请求在发送前检查计划租约、凭据版本和全部匹配规则。身份校验用 `identity` 类，盘点数据用 `inventory` 类，两类各用自己的额度。

规则可按租户、云账号、计划地域和计划类型叠加。租户、账号、计划类型的空字符串表示全部，地域 `*` 表示全部，空字符串匹配地域清单，`global` 匹配对象桶等全局计划。规则中的地域取自计划。规则表初始为空。

```sql
INSERT INTO cmp_inventory_read_budgets
    (provider,tenant_id,account_id,region,api_class,schedule_kind,min_interval_ms)
VALUES ('alibaba-ecs','tenant-id','account-id','cn-hangzhou','inventory','instance',100)
ON CONFLICT (provider,tenant_id,account_id,region,api_class,schedule_kind)
DO UPDATE SET min_interval_ms=EXCLUDED.min_interval_ms;
```

页首等不到额度时，控制器保存下次可领取时间，释放计划、账号和盘点范围租约，保留已提交页及失败计数。恢复从原游标继续。同一逻辑页或专项快照内的连续请求可在任务期限内等待额度，单次等待最多一分钟。数据库备份、节点池、对象桶版本与加密等专项盘点仍按各自的事务规则发布。厂商 429 沿用账号冷却。

间隔范围为 1 到 60000 毫秒，按数据库认可下一次请求的时间计算。部署时为一整个逻辑页或专项批次预留足够的读取速率，使其能在控制器任务期限内完成。分离角色时，普通盘点控制器需要读取该表和更新 `next_at` 的权限，规则由部署角色管理。先排空旧控制器再启用规则。直连 Kubernetes、手动 CLI、账单和资源操作 Worker 使用各自的请求路径。

#### 三云跨流程读取上限

应用 `0181_cloud_read_budgets` 并排空旧版盘点控制器、操作 Worker 和账单拉取进程后，可配置 `cmp_cloud_read_budgets`。同一次请求在 PostgreSQL 内检查并同时消耗已有的流程内额度和共享额度。任何一条规则不可用时均延期，两类额度都保留。数据库锁等待结束后还会检查租约是否到期。

`identity` 覆盖普通盘点、闲置采集和操作 Worker 的云账号身份校验。`control-read` 覆盖普通盘点的云端读取、闲置指标采集和操作的前置查询、结果观测。`object-read` 覆盖 COS、OSS、OBS 账单 `HEAD` 和 `GET`。`*` 同时匹配这些类别。人工账号核验、资产扫描和定向刷新使用相同的身份及控制面共享额度。三云托管 Kubernetes 工作负载的定时和手工刷新也计入共享额度。

人工命令在每个请求前复核账号绑定，整轮资产扫描还检查本轮租约。待验证账号按私有配置声明的远端身份预留额度，并由适配器核验实际身份。人工命令可在当前期限内等待。遇到额度超期或凭据变化时停止，释放仍持有的扫描租约并保留已提交游标。凭据换代后重新扫描会开启新代次。运行人工命令的数据库连接需要读取和更新共享额度的权限。

租户、本地账号及 `remote_identity` 留空时匹配全部，地域 `*` 匹配全部。填写本地账号时须填写租户。按远端账号汇总时，可单独填写账号登记时核验的 `remote_identity`。同一远端身份登记为不同本地别名时，这些别名可以共享同一条规则。地域取各流程的计划或目标地域。全局身份校验可通过地域 `*` 跨地域计入同一个上限。规则表初始为空，间隔范围为 1 到 60000 毫秒。

```sql
INSERT INTO cmp_cloud_read_budgets
    (provider,remote_identity,api_class,min_interval_ms)
VALUES ('tencent-cvm','100000000001','identity',250)
ON CONFLICT (provider,tenant_id,account_id,remote_identity,region,api_class)
DO UPDATE SET min_interval_ms=EXCLUDED.min_interval_ms;
```

分离数据库角色时，三个后台角色须能执行 `cmp_reserve_cloud_read`、读取规则并更新 `next_at`。由部署角色管理规则。共享上限按各请求消耗，长任务和账单仍使用各自的执行池。混合负载验收时记录共享规则、各流程实际发出的请求、延期时间和恢复后的积压，再用目标云账号的实际限额定标。

#### AWS 与 OpenStack 定时盘点读取预算

执行 `cloud-manager migrate` 应用 `0303_hybrid_inventory_read_budgets`。排空旧版普通盘点控制器并启动新版后，可在上述两张表登记 `aws-ec2` 与 `openstack`，沿用账号、地域、计划类型和共享远端身份的匹配规则。AWS 远端身份使用 `分区:账号 ID`，OpenStack 使用 `站点:项目 ID`。两家厂商的手工账号核验和扫描也使用共享额度。

AWS SDK 为加载工作负载凭据而发出的 HTTP 请求和 STS 请求计入 `identity`，EC2 列表请求计入 `inventory` 和共享的 `control-read`。同轮后续身份请求可在任务期限内等待，单次最多 61 秒。厂商失败交给控制器结算，控制器保留 `Retry-After` 和已提交游标。OpenStack 的 Keystone 认证使用身份额度，按服务目录执行的资源读取使用盘点额度。预算规则不足时保存下一次可领取时间，并保留最近成功记录、已提交页和失败计数。

#### VMware 与 Redfish 定时盘点读取预算

执行 `cloud-manager migrate` 应用 `0304_site_inventory_read_budgets`，再排空并升级普通盘点控制器。两张预算表均可使用 `vmware-vsphere` 和 `redfish`。远端身份分别使用 `vsphere:vCenter UUID` 与 `redfish:服务 UUID:站点`。VMware 服务发现、登录和数据中心范围核验使用身份额度，视图创建和属性读取使用盘点额度。Redfish 服务根使用身份额度，系统集合与成员读取使用盘点额度。

控制器在每次读取前核对租约和凭据代次。首个请求缺少额度时立即延期，同轮后续请求可在任务期限内等待，单次最多 61 秒。尚未构建完整快照时延期会保留上次完整结果。恢复后，VMware 重建属性快照并核对已提交页的指纹，Redfish 从系统集合首项重新读取。配置规则时按站点最大盘点规模核对九分钟任务期限和实际厂商限额。

VMware 在原会话内销毁本轮视图和注销会话，每项清理各有三秒期限。额度耗尽或任务撤销后仍会尝试这两项清理，清理请求不消耗读取额度。

#### 自建 Kubernetes 与 K3s 定时采集读取预算

执行 `cloud-manager migrate` 应用 `0325_kubernetes_site_read_budgets`，再升级 `controller` 和 `workload-controller`。两张读取预算表接受 `kubernetes-site`。共享规则的远端身份使用 `kubernetes-site:锚点 UID:站点`。按计划配置时，`schedule_kind` 可填写 `kubernetes-cluster`、`kubernetes-nodes`、`kubernetes-workloads` 或 `kubernetes-workload-watch`。

每次读取前核对计划租约及凭据代次。锚点命名空间的查询占用 `identity`，`/version`、节点列表、工作负载列表或 Watch 请求占用计划的 `inventory` 和共享 `control-read` 额度。首次缺少对应额度时延期。后续读取可在任务期限内等待，单次最长 61 秒。额度不足时保留上次完整快照及订阅检查点，恢复后重新采集本轮。普通盘点的执行期限为九分钟，订阅轮次为三分钟。设置额度时按命名空间、资源类型和分页规模核对能否在期限内完成。手动核验和手动扫描使用各自的现有超时及租约。 [自建 Kubernetes 站点](../resources/kubernetes.md#自建-kubernetes-和-k3s)

启用自建站点的 Worker 操作后，操作预检和对账读取也消耗同一站点的共享额度。 [自建 Kubernetes 操作读取预算](../operations/recovery-and-events.md#自建-kubernetes-操作读取预算)

在每个普通盘点控制器上设置 `CLOUD_MANAGER_CONTROLLER_DISPATCH_LOG=1`，可在标准输出采集 `inventory_dispatch_claimed` JSON 事件。事件在领取事务提交后输出，包含租户、账号、厂商、地域、计划类型、计划 ID、租约代次及数据库给出的 `due_at` 和 `claimed_at`。`due_wait_ms` 是计划到期到领取之间的毫秒数，包含等待空闲执行能力、账号租约和厂商退避的时间。该设置默认关闭。日志只面向部署运维人员，采集端需持续读取标准输出并按账号标识管理访问权限。

合并同一部署的副本日志后，可离线运行 `cloud-manager governance inventory-dispatch-stats`。命令按厂商、租户及两者的组合统计领取次数与等待时间，支持检查低流量租户是否获得领取。窗口、阈值与现场归档步骤见[目标环境盘点采样](../acceptance/inventory-and-capacity.md#目标环境盘点采样)。

成功后从完成时间计算下一次运行。失败按指数退避，厂商提供的限流等待会在 24 小时上限内纳入计算。计划记录最近结果和连续失败数。正常停机主动让出领取，进程异常退出则在租约到期后由其他实例接管。三家优先云的控制器在提交每页时同时核验计划代次与扫描租约。停用计划后晚到页无法发布，再启用沿用停用前已提交的游标。厂商拒绝过期游标时，下次扫描从头开始。通过管理命令发起的独立扫描仍由账号与扫描租约约束。

## 资产差异历史

`GET /v1/tenants/{tenant}/projects/{project}/assets/changes` 使用与资产列表相同的授权和筛选参数，按时间倒序分页。事件包括新发现、名称或状态变化、待确认缺失、重新发现和确认移除。响应包含变化前后的名称与状态。

资产写入和差异记录在同一 PostgreSQL 事务提交。未变化的重复扫描更新观测时间。升级前的存量资产从升级后的第一次实际变化开始记录历史。历史按读取时的资源归属及项目授权计算。

## 项目资产 CSV 导出

`GET /v1/tenants/{tenant}/projects/{project}/assets/export` 支持 `account`、`region`、`kind` 和 `q`。导出按当前项目授权返回一个已提交的本地资产快照。单次最多 2000 条，超过上限返回 422，可使用筛选条件缩小范围。文本字段会处理电子表格可能识别为公式的前缀。

### 大批量资产导出

`GET /v1/tenants/{tenant}/projects/{project}/assets/export-large` 沿用相同筛选、列和公式防护。上限为 20 万条或 128 MiB，超过任一上限返回 422。API 在同一个 PostgreSQL 快照中生成整份 CSV，逐页写入权限受限的临时文件。生成结束后重新验证请求凭据、项目成员权限及可见性变化，之后才发送下载内容。普通盘点更新不会混入已打开的快照。

每个 API 副本可同时处理两个不同租户的大批量 CSV 请求。同一租户在该副本最多占一份下载名额，直到响应结束或断开。连接同一 PostgreSQL 主库并使用同一数据库模式的 API 副本还共享按租户的生成名额。CSV 和 CMDB 快照的读取事务共用该名额，事务结束时释放。名额不足时返回 429 和 `Retry-After`。`HEAD` 只执行授权和查询检查。 [PostgreSQL 事务级锁](https://www.postgresql.org/docs/18/explicit-locking.html#ADVISORY-LOCKS)

控制台的大批量导出使用同源会话。浏览器有文件保存对话框时，可选择文件位置、查看进度或取消，控制台核对响应字节数后完成文件写入。切换项目或提交新筛选时会取消进行中的控制台写入。其他浏览器通过原生下载管理器保存文件，并可在那里取消下载。反向代理应保留 `Content-Length`，并遵守该路由的 `Cache-Control: no-store, no-transform`。

```sh
cloud-manager assets export-large TENANT PROJECT --kind instance --output assets.csv
```

CLI 使用 `CLOUD_MANAGER_API_URL` 和 `CLOUD_MANAGER_API_TOKEN`，先写入目标文件所在目录的私有暂存文件，核对 `Content-Length` 和 `X-Cloud-Manager-Export-Sha256` 后发布完整文件。目标目录须支持硬链接，已存在的文件不会被覆盖。HTTP 客户端可另外读取 `X-Cloud-Manager-Export-Rows`，计数不含 CSV 表头。`HEAD` 验证访问权限及筛选参数，可用于探测接口。下载应核对完整字节数和摘要，尤其是经反向代理转发时。

## 项目资产拓扑

`GET /v1/tenants/{tenant}/projects/{project}/assets/topology` 沿用资产筛选和游标，每页最多 50 个源资产。每个节点返回资产及其已解析的出向关系。关系来自厂商响应中可用的稳定引用，例如实例所在网络和子网、关联磁盘、镜像和安全组。不同厂商公开的关系字段各有差异。

只有同一租户、账号和地域中已经盘点且未确认移除的目标会出现在结果中。分页筛选应用于源资产，结果仍可包含它们关联的其他种类目标。已有资产在升级后重新盘点会补录关联。

## 资源归属

资产列表返回 `project`、`ownership_revision` 和 `ownership_source`。默认归属继承云账号所属项目，其版本随账号版本变化。项目管理员可通过 `PATCH /v1/tenants/{tenant}/projects/{project}/assets/ownership` 将资源转给同租户的目标项目。使用属性 `account`、`region`、`kind`、`asset_id`、`target_project` 和当前的强 `If-Match`。来源是资源当前归属项目，调用方需同时具有双方管理权。

显式归属由资源独立管理。转移后，目标项目成员可通过资产列表、历史、导出和拓扑查看该资源。云账号共享继续适用于继承账号归属的资源，显式归属只向其所属项目开放。拓扑会独立校验来源与目标的可见性。转移和审计同事务提交，后续盘点保留归属。

在「资源清单」的「资产归属」中选择「待归属」，可以查看需要人工处理的资产。项目管理员可打开「处理待归属」，选择当前项目确认归属，也可选另一有管理权的项目转移。已明确归属的资产使用「转移归属」。保存时服务端重新核对当前归属及双方权限。版本过期返回 412，控制台刷新清单，再从最新记录打开确认面板。裸金属沿用回收与交接流程，安全组规则和快照继承父资源归属。

`ownership` 支持 `pending`、`manual`、`remote_project`、`tag_rule`、`account`、`security_group`（继承安全组）和 `source_volume`（继承源云盘）。资产列表、详情抽屉中的变化记录、拓扑源节点和两种 CSV 导出均按请求时的归属来源筛选。历史记录使用当前归属和可见性，拓扑的关联目标仍按其自身可见性判断。筛选写入页面链接，翻页游标只适用于原筛选。

```sh
cloud-manager assets list TENANT PROJECT --kind instance --ownership pending
cloud-manager assets assign-ownership TENANT PROJECT ASSET --kind instance --account ACCOUNT --region REGION --target-project TARGET --revision VERSION
```

确认当前项目时，CLI 的 `--target-project` 与 URL 中的项目相同。取最新列表项的 `ownership_revision` 作为 `--revision`。成功后，项目审计记录确认或转移及新版本。

### 资产归属规则

执行 `cloud-manager migrate` 应用 `0308_asset_tag_rule_sets` 和 `0309_asset_remote_project_bindings` 后，归属项目管理员可在「云账号 → 资产归属规则」查看和编辑规则，也可使用 CLI。启用远端绑定前升级所有 API 和盘点进程，并排空旧版本的在途盘点。

```sh
cloud-manager cloud-accounts tag-assignment TENANT PROJECT ACCOUNT
cloud-manager cloud-accounts tag-assignment-replace TENANT PROJECT ACCOUNT RULE_REVISION < tag-assignment.json
```

API 使用 `GET` 和 `PUT` 访问 `/v1/tenants/{tenant}/projects/{project}/cloud-accounts/{account}/tag-assignment`。更新时提交查询返回的强 `ETag` 和字符串 `account_revision`。示例为账号版本 `1`，并已向 `ops` 共享账号。

```json
{"account_revision":"1","rules":[{"key":"team","value":"ops","target_project":"ops"}]}
```

首次配置的规则版本为 `0`。迁移为已有规则分配版本，兼容原来的逐条 SQL 增删改并推进版本。一次保存可替换最多 128 条标签规则，`rules: []` 清空标签规则。提交相同的配置沿用原版本。规则或账号换版时返回 412。写入须有账号归属项目、旧规则和新规则涉及的项目，以及当前仍使用自动归属的受影响项目的管理权限。目标须拥有账号或已有共享授权。变更与项目审计同事务提交，审计记录账号与规则版本。

腾讯云 CVM、阿里云 ECS 和华为云 ECS 实例还支持 `remote_project_bindings`。每个账号内最多绑定 128 个唯一的远端标识。与标签规则共用版本、权限和审计。省略字段或传 `null` 时保留现有绑定，传 `[]` 时清空。腾讯云示例使用默认项目 ID `0`。

```json
{"account_revision":"1","rules":[],"remote_project_bindings":[{"remote_project":"0","target_project":"ops"}]}
```

| 厂商 | 盘点所用的远端标识 | 接口返回的 `remote_project_kind` |
| --- | --- | --- |
| 腾讯云 | CVM `Placement.ProjectId`，显式返回 `0` 表示默认项目。 [腾讯云 CVM 数据类型](https://www-sg.tencentcloud.com/document/product/213/15753) | `tencent_project` |
| 阿里云 | ECS `ResourceGroupId`。 [阿里云 ECS 实例查询](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-describeinstances) | `alibaba_resource_group` |
| 华为云 | ECS 响应中已核对的 `tenant_id`，对应绑定到账号凭据的 IAM 项目。 [华为云 ECS 实例列表](https://support.huaweicloud.com/intl/en-us/api-ecs/ecs_02_0107.html) | `huawei_iam_project` |

后续盘点页按显式归属、远端项目绑定、标签规则、账号默认归属的顺序处理。远端绑定生效时资产返回 `ownership_source: remote_project`。目标共享被撤销时，资产立即对原目标隐藏，并在账号所属项目标记为 `pending`。配置了远端绑定但厂商未提供标识时，只有仍与原绑定一致的已确认归属会保留，其他实例进入 `pending`。远端项目确认无匹配时再评估标签，标签冲突或缺少必要的回退证据会进入 `pending`。手工转移后的资源保留显式归属。

应用 `0312_asset_assignment_audit` 后，盘点实际改变自动归属时，会在同一事务记录资产 ID、盘点范围、归属规则版本和结果。在控制台「项目审计」选「资产归属」，或用以下命令查询和导出。未改变归属的刷新沿用原有记录。规则发布事件可用同一版本核对执行人。审计从迁移后产生的新变化开始记录。

```sh
cloud-manager audit list TENANT PROJECT --category ownership --account ACCOUNT --subject-id ASSET
cloud-manager audit export TENANT PROJECT --category ownership --account ACCOUNT --subject-id ASSET
```

账号所属项目可以核对应用结果。仍获共享授权的目标项目收到其获得的归属，仍获共享授权的原项目收到移出事件。事件省略其他项目标识、原始标签和远端绑定标识。共享撤销记录在账号审计中。手工确认和转移仍按原流程审计。

回退旧版本前，通过接口清空远端绑定，在当前版本完成涉及账号的实例盘点，并核对其归属来源已经收敛。保留迁移和版本记录。

AWS 使用受支持资源的标签。OpenStack 使用返回的 `key=value` 字符串标签。Nova 支持 2.26 微版本的站点可在账号配置中设置 `"nova_tags": true`。厂商标签仅用于和配置的规则匹配。资产 API 返回归属来源及版本。

### 实例管理模式

运行 `cloud-manager migrate` 应用 `0242_instance_power_management` 和 `0243_instance_management_coverage`。排空旧版 API 实例和操作 Worker，再启用生命周期覆盖。腾讯云、阿里云和华为云的实例归属项目可在「资源清单 → 实例管理模式」查看配置。项目管理员可选择 `observe`（仅观察）、`platform`（由平台管理）或 `external`（由外部系统管理）。

仅观察和外部管理会阻止所选范围内的平台写入。`power` 覆盖开机、关机、重启、电源漂移纠正和需要自动启动实例的变配。`lifecycle` 还覆盖其他变配、删除、退役、挂卸盘、弹性公网 IP 绑定或解绑以及原生控制台访问。盘点、状态查询和已派发变更的结果观测仍可运行。平台管理受账号写权限、审批和放量策略约束。尚未显式配置的实例显示 `account`，沿用账号策略，已有配置默认保留 `power`。模式随实例保留。切换时，当前或目标覆盖范围内存在尚未结束的操作会返回 409。

控制台、CLI 与 HTTP 使用同一接口。通过 `GET /v1/tenants/{tenant}/projects/{project}/assets/instances/{asset}/power-management?account=ACCOUNT&region=REGION` 读取，通过同路径的 PUT 设置。将读取到的模式版本放在强 `If-Match` 中，首次为 `"0"`，同时随请求提交 `ownership_revision`。省略 `coverage` 会沿用当前覆盖范围。切换和审计在同一事务内提交。

```sh
cloud-manager assets power-management TENANT PROJECT ACCOUNT REGION INSTANCE
cloud-manager assets power-management-set TENANT PROJECT ACCOUNT REGION INSTANCE 0 <<'JSON'
{"mode":"external","coverage":"lifecycle","ownership_revision":"1"}
JSON
```

### 实例期望电源状态

运行 `cloud-manager migrate` 应用 `0192_instance_desired_power`，再更新 API、盘点控制器及操作 Worker。腾讯云、阿里云和华为云的实例归属项目可在「资源清单 → 期望电源状态」查看最近观测和对照结果。项目管理员可设置期望运行、期望停止或清除期望。期望记录、版本与项目审计同事务提交。云端开关机沿用原有的操作受理和审批入口。

`GET /v1/tenants/{tenant}/projects/{project}/assets/instances/{asset}/desired-power` 及同路径的 PUT 都要求 `account` 和 `region` 查询参数。首次写入使用 `If-Match: "0"`，后续携带期望记录的当前 ETag。请求体同时携带读取到的 `ownership_revision`。版本不一致返回 412，相同范围和期望配置重复保存沿用原版本。

```json
{"state":"stopped","max_age_seconds":900,"ownership_revision":"1"}
```

`state` 可取 `running`、`stopped` 或 `unset`。观测有效期为 60 到 604800 秒。保存后的比较等待新观测。报告分别标记符合期望、偏离期望、状态待确认、观测过期、账号暂不可读、缺失待确认和已确认移除。观测附带时间及来源，资产快照和操作回读使用不同标记。

归属项目变化后，新项目独立登记期望。已有期望绑定保存时的归属来源和版本。账号或资源归属版本发生变化后，报告标记 `scope_changed`，管理员可基于当前归属重新确认。单独查询仍可按原账号、地域和实例 ID 查看已经确认移除的资产。

```sh
cloud-manager assets desired-power TENANT PROJECT ACCOUNT REGION INSTANCE
cloud-manager assets desired-power-set TENANT PROJECT ACCOUNT REGION INSTANCE REVISION < power.json
```

在「治理 → 实例电源偏差」可查找当前项目内已有明确偏差的实例。清单显示账号、地域、期望状态、实测状态、观测时间和来源，并可跳转到资源清单。观测必须晚于或等于期望写入时间，仍在有效期内，并与当前凭据和盘点代次匹配。过渡状态、归属变化、失去账号访问权和缺失的资产均从偏差清单排除。

接口为 `GET /v1/tenants/{tenant}/projects/{project}/assets/instances/power-drift`。支持 `account` 和 `region` 精确筛选，`limit` 默认为 50，范围为 1 至 200。使用返回的 `next` 作为下一页的 `cursor`，保留相同项目和筛选条件。每页读取当前状态。

```sh
cloud-manager assets power-drift TENANT PROJECT --account ACCOUNT --region REGION --limit 50
```

#### 申请纠正实例电源偏差

项目操作者可从「资源清单 → 期望电源状态」提交纠正申请。平台依据期望值生成 `start` 或 `stop` 操作，由不同主体独立审批。配额、变更工单、资源互斥和账号写入策略沿用原有操作流程。

`POST /v1/tenants/{tenant}/projects/{project}/instances/power-correction` 要求 `Idempotency-Key`，并使用单机报告中的 `ownership_revision` 作为带引号的 `If-Match`。正文提供 `account`、`region`、`asset_id`、`desired_revision`、`desired_state` 和 `observed_at`，取自同一次确认偏差的报告。证据变化时返回 412。审批人可在操作详情核对申请时的期望与观测记录。

审批及首次派发均复核当前期望和可用观测。Worker 向厂商点查后再次校验本地授权与期望版本。厂商已达到期望时记录回读并直接完成，仍存在明确偏差时复用既有开关机和断连恢复流程。部署先运行 `cloud-manager migrate` 应用 `0194_instance_power_corrections`，再升级 API 和 Worker。纠正任务使用专用主题，运行旧版 Worker 的副本继续处理原有主题。

```sh
cloud-manager operations correct-instance-power TENANT PROJECT --idempotency-key KEY --if-match OWNERSHIP_REVISION < correction.json
```
