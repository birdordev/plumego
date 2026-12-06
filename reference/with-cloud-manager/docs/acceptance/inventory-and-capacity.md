# 盘点、资产查询和操作受理容量验收

[返回验收目录](../../acceptance.md)

## 目标环境盘点采样

### 三云只读盘点预检

由验收负责人先固定账号身份、地域、资源种类、最低唯一资源数及请求预算。使用只读厂商主体。腾讯云和阿里云填写对应 STS 主账号 ID，华为云填写 IAM Domain ID 与项目 ID，格式为 `domain_id:project_id`。以下单账号模式使用既有的 `CLOUD_MANAGER_TENCENT_PROFILE`、`CLOUD_MANAGER_ALIBABA_PROFILE` 和 `CLOUD_MANAGER_HUAWEI_PROFILE` 私有配置。

```json
{
  "version": 1,
  "cases": [
    {"name":"tencent-instances","provider":"tencent-cvm","expected_identity":"100000000001","region":"ap-guangzhou","kind":"instance","minimum_objects":1,"max_requests":24},
    {"name":"alibaba-instances","provider":"alibaba-ecs","expected_identity":"100000000002","region":"cn-hangzhou","kind":"instance","minimum_objects":1,"max_requests":24},
    {"name":"huawei-instances","provider":"huawei-ecs","expected_identity":"0123456789abcdef0123456789abcdef:abcdef0123456789abcdef0123456789","region":"cn-north-4","kind":"instance","minimum_objects":1,"max_requests":24}
  ]
}
```

```sh
cloud-manager preflight-cloud < approved-cloud-scopes.json > cloud-preflight.json
```

命令在访问厂商前校验整份清单及每项配置的账号和地域。每项先调用厂商身份 API，再按原作用域读到末页。请求预算包含适配器的身份核验和列表读取尝试。清单支持 1 至 64 项，每项预算为 2 至 256 次，共用 9 分钟期限。对象桶和 DNS 使用 `global`，区域配置清单 `region` 由本地生成，不能作为厂商读取证据。上述 `version: 1` 清单中，每家厂商使用一份账号凭据。

同厂商纳管多个账号时，使用 `version: 2` 并为每项填写 `credential_ref`。将 `CLOUD_MANAGER_CONTROLLER_PROFILES` 指向目标部署盘点控制器的私有映射文件。映射键使用账号登记时的凭据引用，值为对应的私有配置文件路径。两个文件均须为权限 `0600` 或更严格的普通文件。每个引用只能对应一个厂商和远端身份。允许不同引用在同一地域盘点相同资源类型，每个引用、地域、资源类型组合仅登记一次。

```json
{
  "version": 2,
  "cases": [
    {"name":"tencent-team-a","provider":"tencent-cvm","credential_ref":"tencent/team-a/reader/v1","expected_identity":"100000000001","region":"ap-guangzhou","kind":"instance","minimum_objects":1,"max_requests":24},
    {"name":"tencent-team-b","provider":"tencent-cvm","credential_ref":"tencent/team-b/reader/v1","expected_identity":"100000000002","region":"ap-guangzhou","kind":"instance","minimum_objects":1,"max_requests":24}
  ]
}
```

版本 2 只使用控制器映射。预检在首个厂商请求前读取所有批准的配置，同一引用只读取一次。映射或配置不可用时，该项报告 `profile_unavailable`，配置文件中的引用和映射键不一致时报告 `profile_reference_mismatch`。这些项均会以零厂商请求失败。凭据轮换后，用最新批准清单重新预检。

报告保留清单摘要、可识别的构建版本、时间窗、每项调用次数、页数和唯一对象数。使用用例名称和清单摘要对应批准范围，报告省略凭据引用、远端账号 ID 和私有配置路径。身份错配、权限拒绝、限流、游标停滞、超出预算或唯一对象数低于门槛都会以非零状态退出。清单和报告须按批准作用域归档。预检完成后再按既有 `verify-*`、`scan-*` 和下方采样流程完成账号纳管及落库验收。

#### 纳入签名发布验收

在 `operations verify-release` 的批准策略中启用 `require_api_revision`，并加入 `cloud_preflight`。每批使用唯一名称和批准清单的 SHA-256，最多 64 批。按清单的完整字节计算摘要，包含换行和首尾空白。

```json
{
  "require_api_revision": true,
  "cloud_preflight": [
    {"name":"priority-cloud-inventory","manifest_sha256":"批准清单完整字节的SHA-256"}
  ]
}
```

在发布窗口内，使用候选提交的干净 Git 构建运行 `preflight-cloud`，将原样清单和原样报告放入归档。清单最大 64 KiB，报告最大 256 KiB。签名前，审阅人应核对使用的是批准环境的实际厂商和只读配置。归档只收录清单和脱敏报告，私有配置文件留在凭据挂载处。

在签名证据的顶层加入 `cloud_preflight`，逐批使用与策略相同的名称，并按完整字节登记两个归档引用。

```json
{
  "cloud_preflight": [
    {
      "name":"priority-cloud-inventory",
      "manifest":{"path":"preflight/approved-scopes.json","sha256":"批准清单完整字节的SHA-256"},
      "report":{"path":"preflight/cloud-preflight.json","sha256":"报告完整字节的SHA-256"}
    }
  ]
}
```

门禁先核对签名、批次覆盖和清单摘要，再读取归档。报告的构建提交须与批准策略一致，开始及结束须落在发布窗口内，且须按清单顺序覆盖全部用例。每项必须通过身份核验、读到末页，并满足批准的调用预算与最低唯一对象数。失败批次会阻止发布，`cloud_preflight` 输出逐批核实的用例数及问题码。此项可随原有操作、容量和恢复证据一起核验。

#### 核对已纳管账号及凭据代次

对已纳管的账号使用 `version: 3`。在版本 2 清单的基础上，顶层填写 `tenant`、`project`，每项增加 `account`，值为项目内可见的云管账号 ID。同一账号在所有用例中的厂商、凭据引用和远端身份须一致。

```sh
cloud-manager preflight-cloud lab compute < approved-registered-scopes.json > cloud-preflight.json
```

命令使用 `CLOUD_MANAGER_DATABASE_URL` 或 `CLOUD_MANAGER_DATABASE_URL_FILE` 连接当前 PostgreSQL 主库，并用 `CLOUD_MANAGER_API_TOKEN` 验证项目查看权限。数据库账号可只授予读取权限。项目自有及获共享读取授权的账号均可用，账号需处于 `read_only` 或 `write_enabled`。在访问厂商前，命令在同一个只读数据库快照内核对所有账号的授权、云厂商、远端身份、凭据引用和恢复状态。连接到热备或任一匹配失败均报告 `account_binding_unverified`，发出零次厂商请求。读取完成后重新取主库快照，期间轮换、停用或失去授权会报告 `account_binding_changed`，跨越冻结或解冻会报告 `recovery_binding_changed`。成功报告使用两次数据库快照的时间，`binding` 保存租户、项目、云管账号 ID、凭据代次和恢复状态。冻结状态持续不变时，仍可执行只读预检以收集恢复证据。

将版本 3 清单和报告登记到签名归档后，`verify-release` 会在线核对批准项目及当前凭据代次。腾讯云、阿里云、华为云及自建 Kubernetes 使用项目放量快照核对可写范围。Redfish、VMware、AWS 和 OpenStack 使用项目只读绑定证据，项目自有账号和获共享读授权的账号均可使用。两类账号可以同批归档，核验要求两份主库快照来自相同恢复状态，且只读绑定快照的时间达到放量快照时间。报告中的 `account_bindings_verified` 给出在线核对结果。停用账号、撤权、凭据轮换或绑定变化后，重新确认当前权限、采集预检并签发新证据。

两种快照都使用 `binding_fingerprint` 绑定厂商、远端账号身份和凭据引用。`verify-release` 按批准清单重算摘要，摘要不符时返回 `cloud_preflight_account_bindings_unverified`。快照只公开摘要，省略远端账号 ID 和凭据引用原文。完全不含摘要的旧放量快照仍可用于仅含放量账号的独立历史归档核验。

`GET /v1/tenants/{tenant}/projects/{project}/cloud-account-preflight-bindings` 按重复的 `account` 查询参数接收 1 到 64 个不同账号。接口使用同一个 PostgreSQL 主库快照逐个核对项目读授权和账号状态，并返回凭据代次、绑定指纹及恢复状态。`owned` 表示账号是否归当前项目所有。任一账号未验证、停用或已撤权时，整批返回 403。热备或主库读失败返回 503。响应使用 `Cache-Control: no-store`。

#### 验证误配凭据被拒绝

版本 3 清单支持在正向用例填写 `mismatched_credential_case`。值是同一清单中另一条正向用例的名称。两项须属于同一家厂商、不同云管账号，具有不同的远端身份和凭据引用。两个账号都须在该项目中获准读取。对腾讯云、阿里云和华为云分别选择已批准的隔离沙箱账号和有效的只读厂商凭据。华为云可使用同一个 IAM Domain 下两个不同的项目。

```json
{
  "version": 3,
  "tenant": "lab",
  "project": "compute",
  "cases": [
    {"name":"tencent-primary","account":"tc-lab-a","provider":"tencent-cvm","credential_ref":"lab/tc/a","expected_identity":"100000000001","region":"ap-guangzhou","kind":"instance","minimum_objects":1,"max_requests":3,"mismatched_credential_case":"tencent-alternate"},
    {"name":"tencent-alternate","account":"tc-lab-b","provider":"tencent-cvm","credential_ref":"lab/tc/b","expected_identity":"100000000002","region":"ap-guangzhou","kind":"instance","minimum_objects":1,"max_requests":3}
  ]
}
```

所有正向盘点通过后，验收器使用对照凭据，把主用例身份作为本地预期值，额外调用一次 STS 或 IAM。只在适配器收到对照账号的有效身份并拒绝建立主账号客户端时计为通过。通用鉴权拒绝、过期令牌、无效响应和第三个账号的身份都无法作为通过证据。该轮仅调用身份端点，单独计入 `credential_rejection.identity_requests`，不会访问资源 API。报告只记录对照用例名、调用次数、通过状态和问题码。主账号与对照账号的绑定都在探测前后核对，期间换绑的报告无法用于发布。

归档时沿用同一 `cloud_preflight` 签名合同。对带误配验证的归档，发布门禁要求所有批准的探测各有一次对应的身份请求，并核对实时快照中的账号凭据代次和绑定摘要。参与签名放量的账号沿用版本 3 的可写范围要求。独立的只读预检也可采集此项证据。

#### 覆盖当前放量规则

要把预检设为放量条件，在批准策略中同时启用 `require_api_revision`、`require_rollout_coverage` 和 `require_rollout_preflight_coverage`，并登记至少一批 `cloud_preflight` 签名归档。门禁按快照中的每条生效规则，核对版本匹配的成功操作与通过核验的版本 3 预检。厂商、账号、地域、资源类型必须完全匹配。普通操作的资源类型来自账本，镜像复制的源端和目标端分别需要各自地域的 `image` 预检。已显式冻结且没有生效规则的账号没有预检覆盖要求。

旧版清单的归档仍可一并核验。放量覆盖只计入已通过账号绑定复核的版本 3 清单。缺项时，`rollout_coverage.issues` 返回 `rollout_preflight_scope_unverified`，并给出对应账号、地域、动作、资源类型及适用的复制方向。当前版本的成功操作缺少可识别的资源类型时，返回 `rollout_preflight_kind_unverified`。

严格放量覆盖只采用写入放量账号用例，并要求实时快照提供匹配的 `binding_fingerprint`。各批次中的只读账号同样要通过项目绑定核验。报告须绑定当前未冻结的恢复代次和解冻记录。放量快照和报告的恢复代次或解冻记录不同，门禁返回 `cloud_preflight_recovery_binding_unverified`。独立只读绑定变化会使账号核验失败。解冻后，报告的数据库开始时间须严格晚于解冻时间，时间未达要求会返回 `cloud_preflight_before_recovery_thaw`。

完成只读预检后，可在提交云端变更前用 `operations check-release-plan --preflight-index` 核对归档、当前凭据与恢复代次，并检查预检是否覆盖批准用例的资源类型。[演练前核验命令与归档格式](release.md#核对当前三云放量范围)

### AWS 与 OpenStack 只读盘点预检

复用 `preflight-cloud` 的清单和报告。版本 1 读取 `CLOUD_MANAGER_AWS_PROFILE` 和 `CLOUD_MANAGER_OPENSTACK_PROFILE`，版本 2 和 3 读取私有的 `CLOUD_MANAGER_CONTROLLER_PROFILES` 映射。每份配置沿用对应 `verify-*` 命令的格式。

| 厂商 | 清单中的身份和地域 | 厂商核验 |
| --- | --- | --- |
| `aws-ec2` | `expected_identity` 使用 `partition:account_id`，例如 `aws:123456789012`。地域与当前私有配置的 `region` 一致。 | 使用 SDK 的工作负载身份承担专用读取角色，经 STS 核对实际分区、账号和角色后，读取清单地域的 EC2 资源。预算计入凭据加载的 HTTP 请求、STS 请求、列表翻页及 SDK 重试。 |
| `openstack` | `expected_identity` 使用 `site:project_id`，地域与 Keystone 服务目录中的 `region_id` 一致。 | Keystone 应用凭据换取项目作用域令牌。适配器只使用私有配置许可的服务来源，校验后续翻页地址。预算计入 Keystone 和每页资源请求。 |

两个厂商均支持 `instance`、`volume`、`network`、`subnet`、`security-group`、`security-group-rule`、`image` 和 `zone`。版本 3 支持项目账号授权和凭据代次核对。显式误配凭据演练及版本 3 签名放量使用前述三家云的验收范围。

固定批准清单后连续运行两次，分别保留两次的退出状态及脱敏报告。确认每次所有用例均达到 `completed` 和 `passed`，并核对报告引用相同的清单摘要与候选构建。预检直接访问厂商，资产数据库的完整扫描次数和缺失恢复仍使用下方的纳管采样验收。

AWS 和 OpenStack 已纳管的实例可用 `governance inventory-sample --scope-manifest --repeat-since` 核对两轮已提交的全量盘点。第二页返回临时错误或限流时保留游标，调度器按厂商返回的 `Retry-After` 延后下一次领取。厂商明确拒绝资源读取时，当前游标失效。恢复授权后从首页开始，故障期间保留最近一次完整盘点及原有资产。

### VMware 与 Redfish 只读盘点预检

使用 `preflight-cloud` 在隔离站点核对证书、远端身份、读取范围和最少对象数。版本 1 读取 `CLOUD_MANAGER_VSPHERE_PROFILE` 与 `CLOUD_MANAGER_REDFISH_PROFILE`。版本 2 和 3 使用 `CLOUD_MANAGER_CONTROLLER_PROFILES`，已纳管项目可用版本 3 核对授权及凭据代次。现有三云的签名写入放量核验沿用原范围。

基于项目账号的版本 3 Redfish 预检要求私有配置的 `credential_revision` 等于平台账号当前代次。缺少代次或代次不符时，该用例报告 `profile_revision_mismatch`，不会向 BMC 发送请求。成功用例记录 `profile_credential_revision`，签名门禁核对其与当前项目账号代次一致。归档里的旧报告缺少该字段时，需要重新采集。授权或代次在读取期间发生变化时，预检结果无法作为项目绑定证据。

三个优先公有云的版本 3 项目预检也要求私有配置声明当前 `credential_revision`。代次缺失或不匹配时，该用例在厂商身份请求前报告 `profile_revision_mismatch`。成功用例记录 `profile_credential_revision`，发布门禁核对它与报告中的账号代次以及实时放量快照一致。已有版本 3 报告缺少该字段时需重新采集。版本 1 和 2 可继续用作独立的只读探测。

| 厂商 | 身份和作用域 | 可核验的资源 |
| --- | --- | --- |
| `vmware-vsphere` | `vsphere:VCenter UUID`，`region` 填配置许可的数据中心 ID。每个用例只核验并打开该数据中心的视图。 | `instance`、`image`、`network` |
| `redfish` | `redfish:服务 UUID:站点`，`region` 填站点。核验服务根身份后再带凭据读取 Systems。 | `bare-metal`，统计可见的物理设备 |

```json
{
  "version": 1,
  "cases": [
    {"name":"lab-vcenter-vms","provider":"vmware-vsphere","expected_identity":"vsphere:815aa8c1-ddaa-45e4-939c-d06780291947","region":"datacenter-7","kind":"instance","minimum_objects":1,"max_requests":32},
    {"name":"lab-bmc-systems","provider":"redfish","expected_identity":"redfish:c750f673-e41b-4dc6-8463-a3eb257322b4:lab-bmc","region":"lab-bmc","kind":"bare-metal","minimum_objects":1,"max_requests":32}
  ]
}
```

将示例中的身份、地域、对象数及预算换为批准值。VMware 将服务发现、登录、数据中心核验、视图创建、属性读取、视图销毁和注销都计入请求数。登录和创建视图前分别预留一条清理请求，额度不足时停止后续读取并尝试清理。注销失败报告 `session_cleanup_failed`。Redfish 的服务根、Systems 每页与每个成员读取各计一次。使用 `auth_mode: session` 时另计登录和注销，登录前先预留注销额度。报告中的 `pages` 按适配器返回的逻辑页计数。

使用可信系统证书或配置内的 `ca_pem`，按同一批准清单执行两轮，留存脱敏报告与候选构建。核对各用例的完整状态、请求预算和对象数。具备资产写入或电源操作权限的账号验收沿用独立用例。

#### Redfish 机箱覆盖验收

使用账号归属项目的版本 3 清单。先在部署实际使用的 Redfish 私有配置中设置 `"inventory_chassis_health": true`，并确认配置的 `credential_revision` 对应当前账号代次。在该账号的 `bare-metal` 用例中加入 `redfish_chassis`。例如，以下门槛要求至少一台设备完整上报机箱健康，并至少盘点到两个在位风扇和两个在位电源模块。

```json
{
  "redfish_chassis": {
    "minimum_complete_systems": 1,
    "minimum_fans_per_system": 2,
    "minimum_power_supplies_per_system": 2
  }
}
```

系统数量门槛支持 1 至 1,000，每台设备的风扇和电源模块数量门槛各支持 1 至 512。每台入选设备的所有关联机箱都须确认由该设备独占。每个机箱都须报告风扇和电源模块清单，且所有在位组件都须上报已识别的健康状态。Warning 和 Critical 都计入健康读数覆盖。清单门槛按设备分别检查。共享机箱、缺失清单及未知读数会使该设备失去完整覆盖资格。

报告的 `redfish_chassis` 只包含 `systems_with_complete_coverage` 和 `systems_meeting_minimums` 两个计数。额外机箱请求使用同一 `max_requests` 额度，Redfish 会话继续预留注销额度。采集选项关闭时报告 `redfish_chassis_inventory_disabled`，机箱门槛未达到时报告 `minimum_redfish_chassis_coverage_not_met`。采证期间账号归属、授权、凭据代次或恢复状态变化时丢弃用例证据。

将清单和报告按现有只读盘点门禁归档。签名验证重新核对采集数量、清单门槛和项目当前账号归属。用真实 BMC 运行两轮后，再按 [项目告警验收](../operations/project-operations.md#项目告警) 核对实际告警路由和通知。

#### Redfish 温度覆盖验收

在部署使用的只读 Redfish 私有配置中开启 `inventory_chassis_temperature`。在账号归属项目的版本 3 清单中，为该账号的 `bare-metal` 用例添加 `redfish_chassis_temperature`。同一用例可同时要求风扇及电源覆盖，两个结果分别统计。下面的门槛要求至少一台设备完整上报温度传感器健康，至少有两个在位传感器且其中至少一个有有效摄氏读数。

```json
{
  "redfish_chassis_temperature": {
    "minimum_complete_systems": 1,
    "minimum_sensors_per_system": 2,
    "minimum_measured_per_system": 1
  }
}
```

系统门槛支持 1 至 1,000，传感器门槛支持 1 至 512，读数门槛支持 0 至该用例的传感器门槛，省略时为 0。每台入选设备的所有关联机箱均须确认由它独占并上报温度清单，所有在位温度传感器均须报告已识别的健康状态，且传感器清单中没有仍待分类的成员。Warning 和 Critical 都计入健康状态覆盖。只有盘点接受的摄氏读数计入读数门槛。机箱实际数量、传感器与读数门槛按每台设备分别核对。

执行 `cloud-manager preflight-cloud TENANT PROJECT < approved-redfish.json > redfish-preflight.json`。温度检查复用账号确认、会话注销和 `max_requests` 预算。报告的 `redfish_chassis_temperature` 只保存完整覆盖系统数和达标系统数。未开启采集时报告 `redfish_temperature_inventory_disabled`，覆盖数量不足时报告 `minimum_redfish_temperature_coverage_not_met`。采证期间发生账号移交、凭据轮换或恢复状态变化时，用例结果失效。按现有签名盘点门禁归档，用真实 BMC 运行两轮并保留批准清单、候选构建和签名结果。

#### Redfish 内存模块覆盖验收

在站点只读 Redfish 配置中启用 `inventory_memory`。使用账号归属项目的版本 3 清单，在 `bare-metal` 用例中加入 `redfish_memory.systems`。为该 BMC 可见的每台物理设备登记批准的 UUID、最低在位模块数和最低模块容量。故障槽位定位可逐设备设为验收门槛。

```json
{
  "redfish_memory": {
    "systems": [
      {
        "uuid": "10101010-2121-4343-8282-545454545454",
        "minimum_installed_modules": 4,
        "minimum_installed_mib": 131072,
        "require_fault_locations": true
      }
    ]
  }
}
```

系统清单须与实际发现的物理设备一致。每台设备须有可核验的内存集合、完整模块容量和完整的在位模块健康计数。Warning 和 Critical 计入健康覆盖。启用 `require_fault_locations` 的设备须报告每个告警或严重模块的完整数字槽位，槽位坐标留在资产库存。报告只登记批准设备的 UUID SHA-256、容量及计数；未能观测的设备缺少对应记录或内存摘要。追加设备、替换设备、计数矛盾及缺少所需采证均使门禁失败。

与其他 Redfish 预检一样执行 `cloud-manager preflight-cloud TENANT PROJECT < approved-redfish.json > redfish-preflight.json`。内存采集使用同一请求额度，包含会话注销。在带内存门槛的用例中，`max_requests` 最高为 4096。配置未开启时返回 `redfish_memory_inventory_disabled`，未满足设备清单或覆盖要求时返回 `redfish_memory_coverage_unverified`。签名验证依据批准清单逐台复核覆盖，并核对实时账号归属及凭据代次。采证期间移交账号会使报告失效。

用真实 BMC 连续采集两轮并保留批准清单、候选构建和签名结果。将库存中的故障坐标与现场插槽标识核对后再用于维护。

#### Redfish 处理器覆盖验收

在 Redfish 只读私有配置中启用 `inventory_processors`。在账号归属项目的版本 3 清单中，为 `bare-metal` 用例添加 `redfish_processors.systems`。按实际装机清单登记该 BMC 可见的全部物理设备。用例也可同时包含内存、机箱和温度门槛。

```json
{
  "redfish_processors": {
    "systems": [
      {
        "uuid": "10101010-2121-4343-8282-545454545454",
        "expected_installed_cpus": 2,
        "maximum_warning_cpus": 1,
        "require_fault_sockets": true
      }
    ]
  }
}
```

`expected_installed_cpus` 支持 1 至 256。每台设备的实际在位 CPU 数必须等于批准值。BMC 若上报 `ProcessorSummary.Count`，该值也必须一致。全部在位 CPU 须有明确健康状态，且集合成员须全部完成分类。空插槽和 GPU 等其他处理器分别计数。`maximum_warning_cpus` 和 `maximum_critical_cpus` 各自默认 0，每项可设为 0 至批准的在位数量。启用 `require_fault_sockets` 后，每个批准门槛内的告警或严重故障须有可用插槽标签。

执行 `cloud-manager preflight-cloud TENANT PROJECT < approved-redfish.json > redfish-preflight.json`。带 CPU 门槛的用例可批准至多 4096 个请求，包含身份核验、集合分页和会话注销。未批准 CPU 门槛的常规预检会跳过 `Processors`。配置未启用时报告 `redfish_processor_inventory_disabled`，清单或者覆盖不符时报告 `redfish_processor_coverage_unverified`。

报告只保存系统 UUID 的 SHA-256 摘要和硬件计数。签名门禁按原批准清单重新检查设备集合、覆盖和故障门槛，以及主库中的当前账号归属和凭据代次。实际放量前，用现场 BMC 连续采集两轮并归档批准清单和验签结果。 [处理器资产与故障插槽](../virtualization/bare-metal.md#处理器插槽盘点)

#### Redfish 物理盘覆盖验收

为站点只读配置启用 `inventory_storage`，在账号归属项目的版本 3 清单中为 `bare-metal` 用例加入 `redfish_storage.systems`。登记该 BMC 可见的每台物理系统以及批准的在位物理盘总数。容量门槛使用以字节计的正整数字符串。

```json
{
  "redfish_storage": {
    "systems": [
      {
        "uuid": "10101010-2121-4343-8282-545454545454",
        "expected_installed_drives": 2,
        "minimum_raw_capacity_bytes": "1920000000000",
        "maximum_warning_drives": 1
      }
    ]
  }
}
```

预检核对每台系统的实际在位盘数和完整的健康计数。缺少存储集合或任一在位盘的容量时，无法满足预检。Redfish 上报为 `Absent` 的空槽不计入。容量按各系统公布的可见物理盘原始字节合计，适用于与装机清单核对。警告和严重故障上限各自默认 0，支持 0 至批准的盘数。 [DMTF Drive](https://redfish.dmtf.org/schemas/v1/Drive.json) · [DMTF Storage](https://redfish.dmtf.org/schemas/v1/Storage.json)

执行 `cloud-manager preflight-cloud TENANT PROJECT < approved-redfish.json > redfish-preflight.json`。带物理盘门槛的用例可批准至多 4096 个请求，包含身份核验、集合分页和会话注销。常规预检继续沿用站点的存储采集配置，只有批准清单含物理盘门槛时才生成逐台存储验收报告。已批准该门槛但站点未启用采集时返回 `redfish_storage_inventory_disabled`，设备清单、容量、盘数或健康覆盖不符时返回 `redfish_storage_coverage_unverified`。

报告保存系统 UUID 的 SHA-256、计数和原始容量。设备序列号和资源 URI 留在站点。签名发布门禁使用原批准清单和当前主库绑定重新校验，可与 CPU 和内存一起采集。现场验收使用真实 BMC 和装机清单连续采集两轮。 [物理盘盘点与告警](../virtualization/bare-metal.md#物理存储盘点)

#### Redfish 主机链路覆盖验收

在站点只读配置中启用 `inventory_network`，在账号归属项目的版本 3 清单中为 `bare-metal` 用例加入 `redfish_network.systems`。为 BMC 可见的每台物理系统登记批准的 UUID、在位接口数、最少活动链路数和活动链路速率合计下限。

```json
{
  "redfish_network": {
    "systems": [
      {
        "uuid": "10101010-2121-4343-8282-545454545454",
        "expected_interfaces": 3,
        "minimum_link_up": 2,
        "minimum_link_up_speed_mbps": "20000"
      }
    ]
  }
}
```

接口数按系统公布的主机以太网集合核对，包含上报的逻辑接口。全部在位接口须有明确分类，只有活动链路的 `SpeedMbps` 计入合计。全部活动链路都须报告正速率，门槛按 Mbit/s 以正整数字符串填写。现场仍需通过流量测试及链路切换验证业务吞吐和冗余路径。 [DMTF EthernetInterface](https://redfish.dmtf.org/schemas/v1/EthernetInterface.v1_12_6.json)

执行 `cloud-manager preflight-cloud TENANT PROJECT < approved-redfish.json > redfish-preflight.json`。带链路门槛的用例可批准至多 4096 个请求，包含身份核验、集合分页及会话注销。站点未启用采集时返回 `redfish_network_inventory_disabled`，设备或接口覆盖、链路数量或速率不符时返回 `redfish_network_coverage_unverified`。

报告保存系统 UUID 的 SHA-256、各状态接口计数和活动速率合计。签名门禁按批准清单和主库中的最新账号绑定复核结果。使用真实 BMC 连续采集两轮并与现场接线和链路配置核对。 [主机接口盘点](../virtualization/bare-metal.md#主机以太网接口盘点)

### Redfish 固件版本签名预检

在站点的 Redfish 私有配置中启用 `inventory_firmware`。在账号归属项目的版本 3 清单中，为 `bare-metal` 用例添加 `redfish_firmware.systems`。登记 BMC 可见的完整系统清单，并为每台设备填写批准的 Redfish 协议、BIOS 和 BMC 固件版本。

```json
{
  "redfish_firmware": {
    "systems": [
      {
        "uuid": "38947555-7742-3448-3784-823347823834",
        "firmware": {
          "redfish_version": "1.15.0",
          "bios_version": "P79 v1.45 (12/06/2017)",
          "bmc_firmware_versions": ["1.45.455b66-rev4"]
        }
      }
    ]
  }
}
```

版本按原值精确比较。多个 BMC 版本按字典序填写，每个关联 BMC 保留一个条目，即使两个版本相同。系统及 BMC 归属沿用只读盘点的双向引用校验。缺少任一版本、设备缺席、设备清单变化或版本漂移时，该专项无法通过。 [DMTF Redfish 属性指南](https://redfish.dmtf.org/schemas/DSP2053_2026.1.html)

执行 `cloud-manager preflight-cloud TENANT PROJECT < approved-redfish.json > redfish-preflight.json`。用例最多可批准 4096 个请求，覆盖身份、盘点及会话注销。未启用采集时返回 `redfish_firmware_inventory_disabled`，清单或版本不匹配时返回 `redfish_firmware_versions_unverified`。报告保存系统 UUID 和版本序列各自的 SHA-256，版本序列按 Redfish 协议、BIOS、排序后的 BMC 版本依次用 NUL 分隔。签名发布门禁使用原批准清单和主库的当前账号绑定复核。上线前使用实际 BMC 连续采集两轮，并按设备台账归档。

### 自建 Kubernetes 和 K3s 的项目预检

先登记和核验站点账号，再用 `CLOUD_MANAGER_CONTROLLER_PROFILES` 提供部署使用的私有配置映射。通过项目只读服务令牌执行版本 3 预检。清单固定站点、锚点 UID、完整 `gitVersion` 及允许采集的全部命名空间。`workload_probe` 支持 `list` 和 `watch`。`watch` 使用控制器的初次列举和订阅路径核对读权限。站点版本在工作负载读取前后各复核一次。 [Kubernetes 列举与订阅](https://kubernetes.io/docs/reference/using-api/api-concepts/#efficient-detection-of-changes)

```json
{
  "version": 3,
  "tenant": "lab",
  "project": "compute",
  "cases": [
    {
      "name": "dev-k3s-watch",
      "provider": "kubernetes-site",
      "account": "dev-k3s",
      "credential_ref": "sites/dev-k3s",
      "expected_identity": "kubernetes-site:anchor-uid:dev-local",
      "region": "dev-local",
      "kind": "kubernetes-cluster",
      "minimum_objects": 1,
      "max_requests": 64,
      "kubernetes": {
        "git_version": "v1.34.12+k3s1",
        "namespaces": ["dev", "test"],
        "workload_probe": "watch",
        "minimum_workloads": 0
      }
    }
  ]
}
```

```sh
cloud-manager preflight-cloud lab compute < approved-k3s.json > k3s-preflight.json
```

`minimum_objects` 约束集群数，每个站点返回一个集群。`minimum_workloads` 可设为零，允许验证空命名空间。命名空间须与部署者私有配置中的集合完全一致，顺序可以不同。每项站点用例预算为 2 至 1024 次，包含身份、版本、分页与订阅请求。已配置的管理网约束、令牌文件和 ServiceAccount 绑定继续参与现场核验。报告记录版本、探测模式和命名空间与工作负载的数量，可与批准清单一并归档。盘点、订阅检查点和写任务均由原有入口管理。

签名验证要求报告类型和版本与批准清单一致，并核对实时放量快照里的账号绑定指纹和凭据代次。用于写入发布时，在启用账号写入后按当前代次重跑只读预检。预检过程中发生授权、凭据或恢复状态变化时，整批证据失效。扩缩容和节点维护使用各自的写入验收用例。 [站点接入配置](../resources/kubernetes.md#自建-kubernetes-和-k3s) · [签名归档合同](#纳入签名发布验收)

#### 专项盘点预检

升级 CLI 和 API 后，可在版本 3 清单的 `kubernetes` 对象内声明 `inventory_probes`。用账号所属项目的服务令牌运行，同一用例中各类型只能出现一次。每项须提供 `minimum_objects`，可填零来验收空范围。

```json
{
  "inventory_probes": [
    {"kind":"kubernetes-nodes","minimum_objects":1},
    {"kind":"kubernetes-claims","minimum_objects":0},
    {"kind":"kubernetes-services","minimum_objects":1},
    {"kind":"kubernetes-ingresses","minimum_objects":0},
    {"kind":"kubernetes-namespace-policies","minimum_objects":0},
    {"kind":"kubernetes-workload-policies","minimum_objects":0},
    {"kind":"kubernetes-network-policies","minimum_objects":0},
    {"kind":"kubernetes-storage-classes","minimum_objects":0},
    {"kind":"kubernetes-volume-snapshots","minimum_objects":0}
  ]
}
```

预检按清单顺序使用各计划的独立私有读取配置和同一套采集器。选入某项后须先配置对应的读取身份。所有计入 `max_requests` 的请求共享同一预算，包括锚点核对、版本、分页及实际采集所需的资源关联读取。各项完整读完后报告才记录对象数，失败时输出稳定错误码及已完成项。预检以只读方式执行并输出独立报告。账号归属、凭据或恢复状态变化时，丢弃该批专项证据。

如需验收 PV 的读取权限，批准范围内需有已绑定的 PVC，采集器会读取其对应的 PV。空范围的验收覆盖该范围的列表读取。

签名核验按批准清单校验专项的顺序、数量、明确的对象计数和最低数量要求。门禁通过主库绑定接口复核账号仍归当前项目、凭据代次和绑定指纹一致。只读账号可直接验收。 [各专项的读取身份与权限](../resources/kubernetes.md#自建-kubernetes-和-k3s)

临时集群可运行现场验收夹具，在同一 Kubernetes API Server 上核对只读预检、定时执行和项目快照。 [基础专项盘点现场验收](kubernetes.md#在临时集群验证六类专项盘点) · [网络策略现场验收](kubernetes.md#在临时集群验证网络策略) · [存储类现场验收](kubernetes.md#在临时集群验证存储类) · [CSI 卷快照现场验收](kubernetes.md#在临时集群验证-csi-卷快照)

### 已纳管范围采样

按批准的账号、地域和资源类型清单核对启用计划，分别为腾讯云、阿里云和华为云运行 `governance inventory-sample --scope-manifest`。留存批准清单和 NDJSON，归档版本、环境、账号作用域和发布负载。检查命令成功退出且末行 `threshold_met` 为 `true`，确认每个样本的范围指纹与预期一致。调度状态和就绪逾期提供每次观测的积压证据，采样间隔内的变化需要结合运行指标核对。

复验完整盘点时，先应用 `0223_inventory_repeat_window` 并升级 API 与验收 CLI，记录现场验收起点，再为各厂商分别采样。冷启动环境先等首轮扫描建立新鲜度基线，采样时仍使用原来的验收起点。以下时间是示例，现场使用实际起点并按全量扫描周期调整采样长度。

```sh
cloud-manager governance inventory-sample lab compute --provider tencent-cvm \
  --scope-manifest --repeat-since 2026-11-28T08:00:00Z --samples 31 --interval 30s \
  < scopes.json > inventory.ndjson
```

检查末行的 `repeat_threshold_met` 和 `threshold_met` 均为 `true`，最后一个样本的 `repeat_summary.completed_twice` 等于清单大小。每个样本必须包含 `window_basis: scan_started_and_completed_since_activation`，旧格式归档须重采。每个范围的扫描从验收起点与当前计划启用时间中较晚的时刻起纳入统计，并须在对应快照前完成。租约交接保留原开始时间，游标过期后从首页重扫才登记新代次。历史记录可继续提供新鲜度基线。凭据轮换或计划重新启用后重新累计，跨启用时间才完成的旧扫描留作普通新鲜度证据。翻页检查点、失败重试和反复读取同一完成记录均不增加计数。

在同一测试窗口为全部普通盘点控制器启用 `CLOUD_MANAGER_CONTROLLER_DISPATCH_LOG=1`。将同一部署、同一数据库历史的副本标准输出提取为逐行原始 JSON 对象，允许乱序和重复采集。按部署批准的窗口、低流量租户及等待门槛运行，以下参数为示例。

```sh
cloud-manager governance inventory-dispatch-stats \
  --from 2026-11-28T08:00:00Z --until 2026-11-28T08:15:00Z \
  --expect lab/tencent-cvm --expect lab/alibaba-ecs --expect lab/huawei-ecs \
  --expect quiet/tencent-cvm --max-p95-ms 120000 \
  < controller.ndjson > dispatch-stats.json
```

命令离线读取日志，无须数据库连接、API 地址或令牌。窗口按数据库 `claimed_at` 取左闭右开区间，按 `(schedule_id, fence)` 去重。报告包含输入 SHA-256、重复数，以及按厂商、租户和租户／厂商组合汇总的领取数、最近秩 p50、p95 和最大等待毫秒。`--expect` 可重复，声明应有领取的组合。`--max-p95-ms` 可选，按每个有领取的组合检查。窗口没有领取、预期组合缺失或 p95 超限时会输出 `threshold_met: false` 并以非零状态退出。日志损坏、领取内容冲突或窗口超过 25 万条唯一领取时退出并省略报告。

归档原始日志、窗口参数和报告。按厂商退避发生的时段重跑同一命令。使用盘点采样和调度积压核对仍未领取的到期范围，并用各副本采集状态核对退出、重启和丢失区间。领取统计只覆盖成功采集的领取事件。

普通盘点和 Kubernetes 订阅领取的提交响应丢失时，控制器在主库核对原事务写入的计划行版本、未到期的计划租约和当前凭据代次。普通盘点还核对同一事务提交的账号租约。核验通过后沿用原领取时间和租约代次，继续执行并输出一次领取日志。`TestAcceptanceControllerResumesCommittedClaim` 在 PostgreSQL 上覆盖两类领取。提交后重写计划行或轮换凭据时，控制器跳过该次采集和领取日志，并继续轮询。

独立运行的 `idle-controller` 也会在领取提交响应丢失时核验计划行版本、租约和当前凭据，核验通过后以原租约采集。`TestAcceptanceIdleAnalysis` 在首次指标读取前丢弃领取提交响应，检查腾讯云、阿里云和华为云夹具的请求数及最终闲置分析证据。`TestAcceptanceControllerResumesCommittedClaim` 另验证领取提交后停用闲置计划时，控制器跳过采集并继续轮询。

同一用例对三家云分别阻塞远端账号的身份及控制读取预算。身份预算阻塞时没有任何出站请求。首个指标请求受限时仅执行身份核验。腾讯云和阿里云的多请求采集还会在首个指标请求之后阻塞预算，核对后续请求延期。计划保留失败次数、结果和上一份证据，额度恢复后继续采集。

三云夹具返回 `429` 和 `Retry-After` 后，验收检查共享退避已持久化。`TestAcceptanceIdleReadCooldown` 验证同账号其他地域的已领取计划和新计划遵守期限、同厂商其他账号及普通盘点继续运行、进程停机保留已取得的退避反馈，以及旧租约和过期凭据无法重新延长退避。

`TestAcceptanceIdleAnalysis` 核对 API 中的六种采集状态、CLI 的计划状态输出、退避时仍有效的指标证据，以及共享项目可读证据但看不到计划。控制台使用简体中文、繁体中文和英文的统一词典呈现采集状态。

### 故障恢复后的指定资产保全

在批准的三云沙箱内，为每家厂商选择贯穿演练的资产。建议从不同分页中选择，且在演练窗口内保留这些资产。使用下列结构保存清单，将账号、地域和资产 ID 替换为现场值。每份清单支持最多 128 个资产，用例名和资产目标均须唯一。

```json
{
  "version": 1,
  "tenant": "lab",
  "project": "compute",
  "assets": [
    {"name": "tencent-vm", "provider": "tencent-cvm", "account": "tencent-lab", "region": "ap-guangzhou", "kind": "instance", "asset_id": "approved-tencent-vm"},
    {"name": "alibaba-vm", "provider": "alibaba-ecs", "account": "alibaba-lab", "region": "cn-hangzhou", "kind": "instance", "asset_id": "approved-alibaba-vm"},
    {"name": "huawei-vm", "provider": "huawei-ecs", "account": "huawei-lab", "region": "cn-north-4", "kind": "instance", "asset_id": "approved-huawei-vm"}
  ]
}
```

将 `CLOUD_MANAGER_DATABASE_URL` 指向已应用迁移 `0223_inventory_repeat_window` 的主库，并通过批准的项目令牌设置 `CLOUD_MANAGER_API_TOKEN`。待清单中每项资产都完成全量盘点后，故障注入前先记录基线。

```sh
cloud-manager verify-inventory-preservation lab compute < sentinels.json > baseline.json
```

基线须成功退出且 `threshold_met` 为 `true`。使用同一候选构建和保持历史连续的同一数据库，分别演练翻页中断、授权撤销与恢复、厂商 429。与批准的故障记录一并归档基线。故障恢复后，等每个盘点范围在当前凭据代次下完成两轮全量扫描，再执行同一份清单。

```sh
cloud-manager verify-inventory-preservation lab compute --baseline baseline.json \
  < sentinels.json > preservation.json
```

每项必须返回 `preserved`，命令才会成功。核验要求两轮扫描在基线后开始并完成，资产在最新一轮被观测到，且首次发现事件、累计移除事件数量和指纹与基线一致。首次发现事件缺失或出现多次时，选用具备完整发现历史的资产重新建立基线。移除后恢复仍会因移除历史已变化而失败。报告单列累计疑似缺失次数，便于和故障时间线对照。命令只读项目可见的盘点账本，报告按用例名输出并绑定清单和基线 SHA-256。保留原始清单、两份报告和外部故障记录，结合已纳管范围采样一起审阅。此核验的结论涵盖清单指定的资产和平台账本。沙箱中的真实资源状态与厂商故障响应需要随现场证据留存。

#### 纳入签名发布验收

在批准的发布策略中启用 `require_api_revision`，并设置 `inventory_preservation.manifest_sha256` 为批准清单完整文件的 SHA-256，包含首尾空白。清单须覆盖腾讯云、阿里云和华为云。同厂商多个账号、地域或资源类型各自构成独立的盘点范围。基线与复验都在批准窗口内使用同一候选构建采集。

在签名证据顶层设置 `inventory_preservation`。其中 `manifest`、`baseline` 和 `verification` 分别使用原始清单、基线报告和复验报告的相对路径与完整文件 SHA-256。报告内部的 `manifest_sha256` 沿用采集命令去掉首尾空白的算法，复验报告的 `baseline_sha256` 使用基线文件完整字节。

在 `inventory_preservation.faults` 中为清单每个盘点范围登记三条互不重叠的故障记录。同范围多项资产共用三条记录。以下是一条记录的结构。

```json
{
  "provider": "tencent-cvm",
  "account": "tencent-lab",
  "region": "ap-guangzhou",
  "kind": "instance",
  "failure": "rate_limited",
  "observed_at": "2026-11-28T08:05:00Z",
  "recovered_at": "2026-11-28T08:06:00Z",
  "raw_result": {"path": "inventory/tencent-429.log", "sha256": "原始脱敏记录完整字节的SHA-256"}
}
```

三类 `failure` 分别为 `pagination_interrupted`、`authorization_revoked` 和 `rate_limited`。用脱敏的原始记录证明分页中断与续读、授权撤销与恢复、429 响应与退避恢复。审阅人签名前核对来自目标沙箱且与批准作用域、观测时间和恢复时间一致。每条故障证据独立归档。最后一次故障恢复后再启动两轮新的全量扫描，待扫描完成后采集复验报告。

`operations prepare-release-evidence` 与 `operations verify-release` 共用该验收。门禁读取归档原件，检查报告的候选构建、清单、基线、故障范围及时间窗，并逐项重算资产保全结果。每个范围的两轮完整扫描都须在最后一次故障恢复后开始。发布报告的 `inventory_preservation` 给出通过的资产数、核对的故障文件数和失败原因。现场厂商响应与故障记录由签名审阅人核实。 [签名与发布命令](release.md)

#### 用控制器原始记录核对故障和恢复

在演练前为全部普通盘点控制器启用 `CLOUD_MANAGER_CONTROLLER_DISPATCH_LOG=1`，使用候选提交的干净 Git 构建，并收集副本的原始 JSON 日志。三家优先云厂商的普通盘点会增加 `inventory_scan_observation` 记录。它包含已观测的故障分类、提交后主库时间、作用域、扫描代次、租约代次和凭据代次。厂商 HTTP 错误可带状态码。日志省略游标、资产内容、远端账号标识和凭据。

只有成功发布的盘点记录包含 `scan.publication`。调度运行同时记录 `schedule_id` 和 `schedule_fence`，与相同作用域及凭据代次的 `inventory_dispatch_claimed` 对应。数据库写入的 `completed_at` 是完成更新的时间下界，提交后主库读到同一代次时记录的 `observed_at` 是发布可见的时间上界。需要证明某次盘点发生在外部请求内时，保留这两个时点及原始领取日志。

在发布策略中设置 `inventory_preservation.require_scan_observations: true`，并使用新构建重新采集带 `scope_id` 的基线及复验报告。每条故障的 `raw_result` 文件存两行原始 JSON，先放故障观测，再放恢复后的 `completed` 观测。将两条记录中的 `scan.observed_at` 分别填入证据的 `observed_at` 和 `recovered_at`。同一故障的记录可由不同副本产生，归档时按故障和恢复顺序保留原行。

门禁要求翻页中断发生在继续读取时。临时错误和 429 须以更新的租约接续原扫描代次。游标过期、重复游标或明确的厂商授权拒绝须先清除检查点，再由更新的扫描代次完成。限流记录须包含实际 HTTP 429。恢复记录必须包含 `scan.publication.completed_at`，该时间须晚于故障观测且不晚于恢复观测。调度计划 ID 和租约代次须成对出现。旧归档缺少发布记录时，使用记录这些字段的候选控制器重新采集。

门禁按同一盘点范围内的故障观测时间排序，要求下一次故障的扫描代次和租约代次均晚于上一次已提交的恢复，凭据代次不得回退。每份证据绑定候选控制器提交、项目租户、盘点作用域和凭据代次，再核对故障恢复后另行完成的两轮扫描。报告通过 `verified_scan_observations` 给出核对的原始记录条数。故障触发方式和现场云资源状态由签名审阅人对照沙箱原件核实。

## 目标环境资产查询验收

在已批准的目标环境准备资产清单和只读项目令牌。将 `CLOUD_MANAGER_API_URL`、`CLOUD_MANAGER_API_TOKEN` 指向该环境。按实际资产和授权编写负载文件，至少覆盖首页、账号筛选、可辨识的稀有命中，以及预期空结果。测试共享场景时，在对应查询的 `allowed_projects` 显式列出允许返回的归属项目。以下示例采用每秒 200 次、30 秒和 250 毫秒的初始门槛，账号、地域、资产 ID、关键词及期望条数须换成目标环境的值。

```json
{
  "tenant": "lab",
  "project": "compute",
  "requests_per_second": 200,
  "duration_seconds": 30,
  "workers": 16,
  "maximum_p95_ms": 250,
  "cases": [
    {"name":"first","kind":"instance","limit":50,"expected_items":50},
    {"name":"account","kind":"instance","account":"sandbox-1","limit":50,"expected_items":50},
    {"name":"rare","kind":"instance","q":"capacity-sentinel","limit":50,"expected_items":1,
     "required_asset":{"project":"compute","account":"sandbox-1","region":"ap-guangzhou","id":"ins-sentinel"}},
    {"name":"empty","kind":"instance","q":"private-project-sentinel","limit":50,"expected_items":0}
  ]
}
```

```sh
cloud-manager governance asset-capacity lab compute < workload.json > asset-capacity.json
```

每条查询先验证一次返回合同，预检失败时输出失败报告，不进入正式测量。测量轮转各查询，从计划到达时刻开始计时，包含排队、传输和响应校验。执行槽位、排队数量和每次请求从计划时刻起的 10 秒期限均有上限。报告逐条记录计划数、成功数、失败数、丢弃数及成功响应的 p95。任何失败、丢弃或单条查询超出 p95 门槛都会使 `threshold_met` 为 `false`，命令以非零状态退出。报告记录用例名称和检查结果。清单去除首尾空白后计算 SHA-256，报告省略查询参数和资产内容。

归档负载清单、命令结果、候选版本、部署环境及同一窗口的盘点压力。分别记录空闲和实际盘点写入时的结果，并用现场资产范围与清单中的正负用例核对租户隔离。

### 同窗双租户全量导出

在负载清单顶层加入 `export_pressure`，并将 `api_revision` 填为候选构建的完整 Git 提交摘要。沿用 `governance asset-capacity` 命令。用环境变量 `CLOUD_MANAGER_PEER_API_TOKEN` 提供另一个租户的独立项目只读令牌。两租户共享已批准的 API 地址。导出范围按两个项目各自可见的资产填写，示例中的账号、项目、条数及资产标记需替换为部署环境的实际验收数据。

```json
{
  "export_pressure": {
    "peer_tenant": "load-lab",
    "peer_project": "exports",
    "primary": {
      "expected_csv_rows": 98000, "expected_cmdb_rows": 98000,
      "allowed_accounts": ["sandbox-1"], "allowed_projects": ["compute"],
      "required_asset": {"account":"sandbox-1","region":"ap-guangzhou","kind":"instance","id":"ins-sentinel","name":"capacity-sentinel"}
    },
    "peer": {
      "expected_csv_rows": 100000, "expected_cmdb_rows": 100000,
      "allowed_accounts": ["export-sandbox"], "allowed_projects": ["exports"],
      "required_asset": {"account":"export-sandbox","region":"cn-hangzhou","kind":"instance","id":"i-sentinel","name":"export-sentinel"}
    },
    "cases": [
      {"name":"primary-csv","actor":"primary","format":"csv","offset_ms":1000},
      {"name":"peer-csv-a","actor":"peer","format":"csv","offset_ms":1000},
      {"name":"peer-csv-b","actor":"peer","format":"csv","offset_ms":1000},
      {"name":"primary-cmdb","actor":"primary","format":"cmdb","offset_ms":6500},
      {"name":"peer-cmdb-a","actor":"peer","format":"cmdb","offset_ms":6500},
      {"name":"peer-cmdb-b","actor":"peer","format":"cmdb","offset_ms":6500}
    ]
  }
}
```

两租户的账号集合必须互斥，以便逐条校验 CSV 的归属范围。CMDB 额外校验快照租户、项目和资产归属项目。资产标记在两种格式中都须恰好出现一次，并使用 CSV 转义后保持原值的字段。预检用 HEAD 分别核对两种下载的本租户 200、互换令牌的 403 及候选构建。八项预检全部通过后，才在查询窗口内按毫秒偏移发出 5–32 次已批准的 GET。

主租户的每次导出都须成功，并与另一个租户同格式的成功下载重叠。另一个租户须完成两种导出，并在至少一次同格式成功请求期间收到导出专用 429、`X-Cloud-Manager-Export-Admission: busy` 和有效的 `Retry-After`。所有请求都须在窗口内完成。压测客户端流式核对完整 CSV 的长度、条数和 SHA-256，以及 CMDB 的结束帧、条数和 SHA-256；报告只记录结果、用例、时段及构建版本。根据现场单次耗时调整偏移，给两种格式分别保留完成窗口。

签名发布策略可设置 `capacity.require_export_pressure: true`，同时启用 `capacity.require_workload_api_revision`。门禁按已绑定摘要的资产负载清单复核两组范围、计划与报告的对应关系、探测状态、候选构建、条数、经过校验的摘要和时间重叠。要证明请求实际经过不同 API 副本，另行留存同窗的部署和代理分发记录。

在负载清单顶层加入 `inventory` 可联合验收查询容量与多云盘点。`scopes` 必须列出参与验收的每个厂商在该项目内全部启用的普通盘点范围。以下为三家云各含一个范围的示例。`sample_interval_seconds` 默认 5 秒，支持 1 至 60 秒，每份清单最多包含 8 个厂商。

```json
{
  "inventory": {
    "sample_interval_seconds": 5,
    "scopes": [
      {"provider":"tencent-cvm","account":"tencent-lab","region":"ap-guangzhou","kind":"instance"},
      {"provider":"alibaba-ecs","account":"alibaba-lab","region":"cn-hangzhou","kind":"instance"},
      {"provider":"huawei-ecs","account":"huawei-lab","region":"cn-north-4","kind":"instance"}
    ]
  }
}
```

同一次命令在相同项目 API 上按厂商分组采样。`before` 基线通过后启动负载，记录 `during` 样本，负载结束后再取 `after` 样本。每轮必须满足每个厂商的范围总数、范围指纹和 900 秒窗口内至少 95% 新鲜三项要求。相同数量和新鲜度的范围替换也会使验收失败。报告中的 `inventory.rounds` 留存采样时段、预期与观测指纹、调度积压和失败原因。任一采样或查询不达标，整体退出状态为非零。单独的 `inventory-sample` 继续用于更长窗口的盘点趋势和调度验收。

同时配置 `operations` 时，`asset-capacity` 会按同一时序规则检查实际数据库快照。采样请求跨过负载终点时，可保留该轮记录，但该轮无法替代完整的窗口内采样。

可选的 `inventory.repeat_since` 使用 RFC 3339，最多精确到微秒。它须早于基线采样及已配置的操作窗口起点。启用后，每个厂商的样本包括 `repeat_summary`，最终 `after` 样本中所有范围都须通过两轮盘点，报告以 `inventory.repeat_threshold_met` 记录结果。起点可早于正式负载，让两轮扫描按现场调度周期完成。

### 同窗操作验收

在同一负载文件的顶层加入 `operations`。使用已批准、尚未到达的 `start_at`，采用 RFC 3339 和不超过微秒的精度。确认负载客户端和数据库所在主机的时钟已同步，为预检预留时间。操作组沿用 `operations verify-latency` 的用例字段，可配置 1 到 32 个不同账号、地域、动作组合。例如以下低流量账号用例。

```json
{
  "operations": {
    "start_at": "2026-11-28T08:00:00Z",
    "settle_seconds": 120,
    "cases": [
      {"name":"quiet-start","provider":"tencent-cvm","account":"quiet","region":"ap-guangzhou","action":"start",
       "minimum_accepted":10,"minimum_success_bps":10000,"maximum_pending":0,"maximum_needs_review":0,
       "queue":{"minimum_coverage_bps":10000,"maximum_p95_ms":5000},
       "convergence":{"minimum_coverage_bps":10000,"maximum_p95_ms":60000}}
    ]
  }
}
```

查询按计划起点发出，调度和等待耗时计入查询时延。受理窗口为 `[start_at, start_at + duration_seconds)`，以持久操作账本的 `created_at` 选取用例。过了窗口末尾才获得执行槽位的查询计为失败。预检错过起点时报告 `start_missed`，不补发负载。`settle_seconds` 默认为零，范围为 0 到 86400 秒。命令在窗口结束并经过该等待期后读取延迟报表。若首个快照的 `as_of` 早于结算时刻且差额不超过 2 秒，稍等后补采一次。仍须以达到原结算时刻的快照核对受理数、成功数、样本数、队列等待、云端收敛 p95 和覆盖率门槛。资产查询、已配置的盘点采样及每个操作用例都通过才以零状态退出。

命令使用项目只读令牌。不同租户可使用各自令牌和相同起止时间运行，保留每份报告及其清单摘要。操作提交可使用下述受理负载命令。账单拉取、Worker 下线、数据库降级和其他故障注入由已批准的现场负载组织执行。留存厂商限额、后台压力、实例数量和故障注入时间，核对与报告窗口的对应关系。

### 操作受理 API 往返验收

`cloud-manager operations measure-admission TENANT PROJECT` 使用项目操作令牌，把已批准的有限请求清单发到现有受理 API。清单的 `api_base`、租户和项目须与命令参数及 `CLOUD_MANAGER_API_URL` 一致。调整示例的目标、版本和时间，使用本轮专用、从未使用过的幂等键。与 `asset-capacity` 并行时，两份清单使用相同起点和持续时间。

```json
{
  "api_base": "https://sandbox.example.test",
  "tenant": "lab",
  "project": "compute",
  "start_at": "2026-11-28T08:00:00Z",
  "duration_seconds": 1,
  "requests_per_second": 1,
  "workers": 1,
  "cases": [{"name": "quiet-start", "maximum_p95_ms": 250}],
  "requests": [{
    "case": "quiet-start",
    "command": "submit",
    "idempotency_key": "release-window-quiet-01",
    "if_match": 7,
    "body": {"account": "quiet", "region": "ap-guangzhou", "action": "start", "asset_id": "ins-approved"},
    "expected_operations": [{"account": "quiet", "region": "ap-guangzhou", "action": "start", "asset_id": "ins-approved"}]
  }]
}
```

```sh
cloud-manager operations measure-admission lab compute < admission-workload.json > admission.json
```

默认模式按 `requests` 的顺序分配等间隔时隙，条数须等于每秒速率乘以持续时间。每份清单最多 10,000 条。错过整个时隙或等待队列满的请求记为 `dropped`。每条沿用常规操作提交命令的正文和 `If-Match` 语义。`submit-batch` 按批次项顺序列出每项预期操作，用一次 HTTP 往返和多条操作回执计数。排队至窗口结束的请求，以及取消时仍未调度或仍在排队的请求，记为 `not_sent`。工作窗口内交给 HTTP 传输层的请求沿用现有客户端超时。

故障演练可用 `arrival_offsets_ms` 指定逐笔到达时刻。数组按 `requests` 的顺序填写相对于 `start_at` 的毫秒偏移，长度须与请求数一致。偏移须落在容量窗口内，相邻两笔须至少间隔 `1 / requests_per_second` 秒。例如在 15 秒窗口内以峰值每秒 1 笔安排两次受理，可填 `[0, 8000]`。计时器唤醒后重新核对计划时刻，时钟回拨时继续等待。每笔只能在获批到达时刻起至一个时隙结束前交给传输层，已错过的请求不会补发。受理回查、恢复核验和容量签名均按原清单核对发送时刻。

报告按请求索引记录客户端排队时延、HTTP 往返时延、状态及可验证的操作 ID。客户端排队从计划到达计到交给 HTTP 传输层，HTTP 往返从交接计到读取并检查响应。队列等待和云端收敛由独立报表计算。门槛要求每条请求在窗口结束前读完有效的 `202` 响应、作用域与预期一致且无重复回执，并满足每组成功往返 p95。对于已在窗口内受理、到窗口结束时仍未读完的有效回执，报告保留 `accepted` 状态和操作 ID，按组记录 `late_receipts` 并以非零状态退出，以便和归档库对账。窗口外才受理、拒绝和结果不明同样无法达标。取消时仍输出已经尝试的请求证据。命令不自动重投。对结果不明的请求，按报告索引和值守保存的原始清单核对账本，再按原幂等键处置。报告包含清单 SHA-256，省略令牌、幂等键、请求正文与响应原文。

有效受理响应会记录与 `operation_ids` 顺序相同的 `receipt_sha256` 数组，批次逐一记录每个成员。摘要以 `cloud-manager/operation-admission-receipt/v1` 的 ASCII 字节和一个零字节为前缀，随后依次编码 HTTP 回执中的操作 ID、账号、地域、动作、资源类型、资产 ID、云盘 ID 和转为 UTC 的 `created_at`（RFC 3339，省略小数秒末尾的零）。每个字段以无符号 LEB128 表示 UTF-8 字节长度，再跟字段字节。空字段的长度为零。结果为小写 SHA-256 十六进制字符串。

HTTP 往返时延使用单调时钟。发布验收和恢复审计按 `sent_at` 加上往返时延重建每条响应的观测时刻。报告的 `finished_at` 取客户端结束时的 UTC 时间与最晚观测时刻中的较晚者，确保校时回拨时仍保留完整的响应时间线。负载窗口和恢复审计截止点继续使用各自批准的 UTC 时间。

## 项目资产查询基准

将 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向允许创建临时 schema 的 PostgreSQL 测试数据库。构建控制台资源后，在云管模块运行基准。

```sh
go test ./app/integration/cloud -run '^$' -bench '^BenchmarkProjectAssets$' -benchtime=96x -cpu=4 -count=1
```

基准生成三家优先厂商共 50 个云账号，每账号 4 个地域，每地域 500 条实例资产。8 路请求混合查询普通首页、指定账号、稀有关键词和零匹配。基准检查 HTTP 状态和返回行数，分别记录四类请求的 p95 和总吞吐。

使用同一数据集运行 30 秒固定到达率验收。

```sh
CLOUD_MANAGER_TEST_ASSET_TARGET_RATE=1 go test ./app/integration/cloud \
  -run '^TestCapacityProjectAssetsAtTargetRate$' -cpu=4 -count=1 -v
```

每 5 毫秒安排一个请求，共 6,000 个。负载发生器使用 16 个执行槽位，排队上限为 250 毫秒的计划请求数减去执行槽位，共 34 个。队列满计为丢弃。延迟从计划时刻开始计算，包含排队时间。验收要求全部请求成功、四类查询的 p95 均不超过 250 毫秒，且三家厂商的 200 个盘点范围通过联合采样。目标环境放行还需覆盖实际授权分布、资源类型及盘点写入竞争。

使用同一固定到达率验证查询与盘点并行。

```sh
CLOUD_MANAGER_TEST_ASSET_TARGET_RATE=1 go test ./app/integration/cloud \
  -run '^TestCapacityProjectAssetsWithInventoryWrites$' -cpu=4 -count=1 -v
```

主租户包含共享与私有云账号，第二个租户包含同名账号和实例。查询增加共享及私有账号两组，稀有关键词在三个授权域中各有一条记录，用于检验只返回项目可见的实例。普通盘点控制器用四个执行槽驱动 204 个范围，每个范围通过两页本地发现并实际提交 PostgreSQL。验收要求六类读取 p95 均不超过 250 毫秒且 6,000 次读取全部成功，并在 30 秒窗口内完成至少 95% 的范围。每个完成范围校验凭据代次、两页共 500 个资产和 100 个状态更新。真实远端响应时间及限流另在厂商沙箱取样。

在限额 4 CPU 的 Linux arm64 容器中使用 PostgreSQL 17 运行上述两组验收，均完成 6,000 次查询，无失败或丢弃。只读负载各类 p95 为 4.2–8.5 毫秒。混合负载各类 p95 为 4–20 毫秒，204 个盘点范围全部完成。与索引已建成、仍在连接盘点范围时筛选候选的版本相比，混合负载丢弃从 567 次降至零，稀有词和零匹配查询的 p95 从 691 和 755 毫秒降至 10 和 20 毫秒。此结果覆盖本地夹具和本地盘点写入。

在 macOS arm64 与 PostgreSQL 18.4 上，Go 测试进程以 `-cpu=4` 复跑混合负载。30 秒内完成 6,000 次查询，失败与丢弃均为零。六类查询 p95 为 4–24 毫秒，204 个本地盘点范围全部完成。

启用普通盘点控制器的单进程租户槽位限制后，在同一档案复跑。6,000 次查询全部成功，六类查询 p95 为 10–40 毫秒，204 个盘点范围逐一确认完成。独立故障用例以 50 个账号和 1,000 个到期计划验证槽位隔离。三个热点账号持续阻塞时，后到租户仍能完成盘点。一个热点盘点失败结算后，另一个热点账号可以使用释放的槽位。

### 导出竞争下的查询与租户隔离

下面的验收在同一 PostgreSQL 测试 schema 启动两个 API 实例。查询租户与集中导出的租户分别拥有 50 个账号和十万条三云实例资产。查询租户包含共享及私有资产，另有一个租户提供同名资产作为隔离对照。

```sh
CLOUD_MANAGER_TEST_ASSET_TARGET_RATE=1 go test ./app/integration/cloud \
  -run '^TestCapacityProjectAssetsWithExportPressure$' -cpu=4 -count=1 -v
```

先运行 30 秒查询基线，再保持 200 次/秒查询负载运行 30 秒混合窗口。四个客户端跨两个 API 实例反复申请全量 CSV 和 CMDB 快照，以产生可观察的租户竞争。查询租户在同一个混合窗口内分别下载 CSV 和 CMDB 快照。验收要求每轮 6,000 次查询全部成功，六类查询各自的 p95 不超过 250 毫秒。同时核对 429 的重试头、两种完整导出、项目可见范围、条数和 SHA-256，以及查询租户的两次导出均与另一租户的成功请求重叠。时间窗结束时仍在运行的导出单独计数。

在 macOS arm64、PostgreSQL 18.4 和 `-cpu=4` 的一次运行中，两轮查询分别完成 6,000 次，失败和丢弃均为零。基线六类查询 p95 为 5–9 毫秒，混合窗口为 4–7 毫秒。集中导出的租户完成 2 个 CSV 和 4 个 CMDB 快照，收到 352 次 429。窗口结束时取消 2 个在途请求。查询租户的两份 98,000 条导出分别用时约 0.76 秒和 8.55 秒。结果为本地样本，目标环境仍需使用实际代理、授权分布和远端盘点负载验收。

可用相同 PostgreSQL 夹具跑目标命令入口，同时经过本机 TLS 及两个 API 实例。

```sh
CLOUD_MANAGER_TEST_ASSET_TARGET_RATE=1 go test -race ./app/integration/cloud \
  -run '^TestAssetCapacityClientWithExportPressure$' -cpu=4 -count=1 -v
```

### 候选双副本下的查询、盘点和导出联合验收

在独立 PostgreSQL 测试库使用有权创建临时 schema 的角色，从干净 Git 提交构建候选程序。以下命令启动两台候选 API 进程，用同一构建的 CLI 经本机回环代理发送负载。

```sh
go build -buildvcs=true -o /path/to/private-stage/cloud-manager ./cmd/cloud-manager
CLOUD_MANAGER_TEST_DATABASE_URL="$TEST_DATABASE_URL" \
CLOUD_MANAGER_TEST_ASSET_TARGET_RATE=1 \
CLOUD_MANAGER_TEST_MIXED_ASSET_CAPACITY_BINARY=/path/to/private-stage/cloud-manager \
GOMAXPROCS=4 \
  go test ./app/integration/cloud -run '^TestAcceptanceMixedAssetCapacityWithCandidateProcesses$' -cpu=4 -count=1 -v
```

查询租户和导出租户各有 50 个三云账号、10 万条实例。查询项目能访问其中 98,000 条和 196 个启用盘点范围。沿用第三租户的同名资产隔离对照。30 秒内按每秒 200 次发出 6,000 次请求，核对六类查询的成功数和 250 毫秒 p95 门槛。四个本地盘点循环在同一窗口实际提交两页数据，逐范围验证代次、条数和状态变更。

回环代理将对照租户对同一格式的两次导出发往不同 API 副本，检查两种格式的成功请求、429 和完整性核验。通过数据库完成时间确认成功导出与盘点写入有实际重叠。容量 CLI 逐请求核对候选构建，并在窗口前、中、后按厂商核对范围指纹及新鲜度。演练使用本地发现夹具，目标环境容量审批仍需以实际云端响应、限流和部署配置定标。

本机 macOS arm64 和 PostgreSQL 18.4 以 `GOMAXPROCS=4` 运行完成了全部 6,000 次查询，零失败、零丢弃，分组 p95 为 14.09–29.12 毫秒，204 个实际调度范围均完成。主项目的完整 CSV 和 CMDB 快照分别用时 0.76 秒和 13.42 秒。对照租户两种格式各有一次成功及一次跨副本 429，四份成功导出均与实际盘点提交重叠。测试进程启用竞态检测后复跑，仍完成 6,000 次查询和 204 个范围，分组 p95 为 4.73–12.98 毫秒。

可单独运行 `go test ./internal/inventory -run '^TestAcceptanceInstanceSearchIndex$' -count=1 -v` 验证独立 schema 中的索引构建和并发重建，以及字符边界、短关键词、大小写、地址、分页和权限过滤。
