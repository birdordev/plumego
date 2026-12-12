# Redfish 裸金属管理

[返回云管文档目录](../../README.md)

## Redfish 裸金属只读盘点

执行 `cloud-manager migrate` 应用 `0117_redfish_schedules`。通过项目云账号 API 登记 `redfish`，用 `CLOUD_MANAGER_REDFISH_PROFILE` 指向私有 JSON 文件。站点运维在受控管理网配置 BMC 的 HTTPS 地址、专用只读账号、已知服务 UUID 和站点标识。凭据文件使用 `0600` 或更严格的权限，私有证书链通过 `ca_pem` 配置。

```json
{
  "credential_ref": "redfish/site-a/reader",
  "credential_revision": 2,
  "endpoint": "https://bmc-site-a.example.net",
  "allowed_endpoint_cidrs": ["10.24.15.0/24"],
  "service_uuid": "6dfa9bd0-98bf-49a1-ad93-a98567937e16",
  "site": "site-a",
  "username": "inventory-reader",
  "password": "<BMC 只读账号密码>"
}
```

`credential_revision` 使用平台账号代次。待校验账号填当前代次加一，新账号从 `1` 开始，因此首次配置填 `2`。已就绪账号填当前代次。轮换凭据、调整账号授权或启停电源写入会推进代次，使用新绑定更新盘点、Worker 和采证各自的私有配置。代次缺失或不符时，平台在连接 BMC 前拒绝该配置。升级部署时，先准备带代次的私有配置和映射，再排空旧控制器和 Worker 并切换至新构建及新配置。

在盘点、Worker、订阅管理和只读采证使用的 Redfish 私有配置中，可将 `allowed_endpoint_cidrs` 设为实际管理网的 IPv4 或 IPv6 CIDR。填写网络地址，单一设备可使用 `/32` 或 `/128`。域名的新建连接会检查本次解析的完整地址集合，然后只用已检查的数值地址拨号。混有范围外地址时整次连接被拒绝，TLS 仍校验原始 BMC 地址和证书。空清单、全网前缀和带主机位的前缀属于无效配置。策略以每个新建客户端的私有配置为准。 [Go HTTP Transport](https://pkg.go.dev/net/http#Transport)

```bash
cloud-manager verify-redfish tenant-id bmc-account
cloud-manager scan-redfish tenant-id bmc-account - region
cloud-manager scan-redfish tenant-id bmc-account site-a bare-metal
```

核验账号后，也可在「云账号 → 盘点计划」登记裸金属站点。计划的 `region` 必须等于已核验的站点 ID。API、CLI 和控制台共用既有计划入口，可调整频率、停用或立即排队。正常盘点继续使用 BMC 私有凭据及管理网。

```sh
cloud-manager cloud-accounts schedule-add TENANT PROJECT bmc-account <<'JSON'
{"kind":"bare-metal","region":"site-a","interval_seconds":300,"enabled":true}
JSON
```

机房的 Redfish 账号和开发环境的 Kubernetes 账号可以归入同一项目，资源清单分别按资源类型、账号和站点筛选。 [自建 Kubernetes 和 K3s 接入](../resources/kubernetes.md#自建-kubernetes-和-k3s)

先用 TLS 读取服务根并核对 UUID，再向同源资源认证。校验账号时还核对是否能完整读取 Systems 集合。已校验的账号同时绑定服务 UUID 与站点，变更其中任一字段会被拒绝。Systems 清单和成员、系统与管理器的关联、Reset 目标和 ActionInfo 可使用绝对路径、同源的 `//主机/路径` 或同源 HTTPS 完整地址。请求始终使用配置的 BMC 主机和端口，拒绝重定向。Reset 目标仍须属于已核验的物理系统。资产只纳入 `SystemType=Physical`，以系统 UUID 标识，显示电源状态，使用资产的地域字段记录站点。 [DMTF Redfish URI 规范](https://redfish.dmtf.org/schemas/DSP0266_1.20.1.html#redfish-defined-uris-and-relative-reference-rules)

私有配置可指定 `"auth_mode":"session"` 接入关闭 HTTP Basic 的 BMC。会话模式先从已核验的服务根读取 `Links.Sessions`，通过同源 HTTPS 登录，再使用会话令牌执行盘点、采证和获批操作。省略 `auth_mode` 或设为 `"basic"` 时沿用 HTTP Basic。会话登录失败时操作结束，下一步由现有重试或复核流程决定。令牌只保留在当前客户端内存中。服务根和登录各计一次身份额度。每个已验证的会话在本轮结束或取消后尝试注销一次，注销只访问本会话的同源资源，最长 3 秒。Worker 将注销失败记入日志，操作终态继续以账本和设备核验为准。 [DMTF Redfish 会话认证](https://redfish.dmtf.org/schemas/DSP0266_1.20.1.html#redfish-session-login-authentication)

单个 BMC 每轮至多接受 64 页、1,000 个 Systems 集合成员。所有页和成员都通过检查后，才向资产盘点提交一批结果。响应失败、重复成员或集合计数不一致时保留原资产。可在持久控制器配置同一凭据引用，并为账号及站点安排 `bare-metal` 类型的扫描。项目资产 API 和控制台可按裸金属类型筛选。真实设备兼容性与管理网验收仍待完成。

应用迁移 `0329_bare_metal_inventory_details` 后重新盘点。控制台和项目资产 API 的 `bare_metal` 摘要展示厂商、型号、物理处理器数、CPU 核心数、逻辑处理器数、以 GiB 计的配置内存及健康状态。优先展示 BMC 报告的汇总健康，缺失时读取设备自身健康。硬件信息取自同一次 Systems 成员读取，缺失字段保留为空。非法摘要会使本轮盘点失败并保留上次成功结果。厂商和型号支持资产及历史检索。资产历史显示前后值，`kind=bare-metal` 的 CSV 同时导出这些字段。 [DMTF ComputerSystem 模型](https://redfish.dmtf.org/schemas/v1/ComputerSystem.v1_22_0.json)

首次读取沿用 BMC 公布的 Systems 路径，包括结尾斜杠。后续分页接受绝对路径、同源的 `//主机/路径` 和同源 HTTPS 完整地址。所有分页请求沿用当前配置的主机和端口，查询参数保留设备返回的原始编码。不同主机、端口或集合的链接，以及重定向或重复的分页请求，都会使本轮盘点失败。 [DMTF Redfish 分页规范](https://redfish.dmtf.org/schemas/DSP0266_1.20.1.html)

当 Systems 成员为 `Absent`、类型为 `Physical` 或未报告，且 UUID 缺失或全零时，盘点将它视为空槽位。空槽位参与分页计数、地址校验和去重，资产清单仅接收有身份的物理设备。已知 UUID 的缺席设备仍显示为 `absent`，在该状态下无法派发电源或 PXE 写入。 [DMTF Redfish 规范第 9.11.2 节](https://redfish.dmtf.org/schemas/DSP0266_1.20.1.html)

启用定时盘点并部署告警控制器后，可在「项目告警」筛选「裸金属硬件健康」，从告警直接打开对应设备的资产列表。 [触发条件与 Webhook](../operations/project-operations.md#项目告警)

### 处理器插槽盘点

升级 API 和盘点控制器后，在 Redfish 站点私有配置中设置 `"inventory_processors": true`。手动刷新和定时盘点都会读取物理系统公布的 `Processors` 集合，每系统最多 256 个成员。集合页和成员请求沿用站点的只读身份与读取额度。未公布集合时省略摘要，已确认的空集合则报告零。越界或错配的资源、重复成员、重复 CPU 插槽和分页计数不一致会使盘点失败并保留原快照。 [DMTF Processor 模型](https://redfish.dmtf.org/schemas/v1/Processor.json)

资产和历史的 `bare_metal.processors` 按 BMC 报告分别统计在位 CPU、空 CPU 插槽、其他处理器和未分类成员。只有明确分类为 CPU 且在位的成员计入 CPU 健康统计。缺少可靠健康值时显示未知。已上报告警或严重故障的 CPU 可附带经校验的 `Socket` 标签，控制台在资产摘要中展开，历史中保留前后值。处理器序列号、识别寄存器和设备地址不写入快照。

普通及大批量 CSV 使用 `kind=bare-metal&include_processors=true` 追加处理器列。控制台按裸金属类型导出时自动包含这些列。滚动部署时先使所有 API 实例识别该参数，再切换控制台。旧快照缺少该摘要时，新列留空。

```sh
cloud-manager assets export TENANT PROJECT --kind bare-metal --account BMC_ACCOUNT --include-processors
```

启用裸金属盘点计划并部署告警控制器后，可从「项目告警」筛选「裸金属 CPU 健康」并查看受影响设备。 [CPU 告警与恢复条件](../operations/project-operations.md#项目告警)

现场上线可用批准的装机清单逐台核对在位 CPU、健康门槛和故障插槽覆盖，并将只读报告交给签名发布门禁。 [处理器覆盖验收](../acceptance/inventory-and-capacity.md#redfish-处理器覆盖验收)

### 物理存储盘点

升级盘点组件后，在站点的 Redfish 只读盘点配置中设置 `"inventory_storage": true`，然后重新盘点。手动盘点和定时控制器共用该选项。采集只读取当前物理系统关联的 Storage 集合和物理盘。支持存储子系统下的磁盘，以及该系统关联机箱下的磁盘。每系统最多读取 64 个存储子系统、4096 个不同的磁盘引用。空槽位不计入物理盘，多个子系统引用同一磁盘时只读取和计算一次。所有请求沿用站点的管理网、TLS、凭据及读取额度。跨来源链接、未绑定的机箱、分页不一致及读失败会使本轮盘点失败并保留原资产。 [DMTF 存储模型](https://redfish.dmtf.org/schemas/v1/Storage.json)

资产及历史的 `bare_metal.storage` 显示存储子系统数、物理盘数和已报告的正常、告警、严重异常盘数。其余磁盘的健康未知。所有在位盘都报告容量时，`raw_capacity_bytes` 以十进制字符串保存原始字节合计。字符串可保留超出 JavaScript 安全整数范围的精度。原始容量口径不扣除 RAID 冗余。缺少 Storage 链接时省略摘要，所有在位盘的容量未齐时省略合计。项目资产接口、历史、CLI 和控制台共用该口径。

普通及大批量 CSV 可在 `kind=bare-metal` 时使用 `include_storage=true` 追加存储列。控制台按裸金属类型导出时自动包含这些列。CLI 示例

```sh
cloud-manager assets export TENANT PROJECT --kind bare-metal --account BMC_ACCOUNT --include-storage
```

存储摘要只保留计数、健康和容量。数据库沿用已有硬件摘要字段。所有 API 实例识别 `include_storage` 后再切换控制台，确保滚动部署期间能正常导出。

运行告警控制器后，项目成员可以在「项目告警」筛选「裸金属磁盘健康」，从告警详情打开对应设备，查看已报告的物理盘健康计数。磁盘告警沿用现有的项目签名 Webhook。 [触发与结案条件](../operations/project-operations.md#项目告警)

机房接入预检可按批准的设备清单核对各系统上报的在位盘数、原始容量和健康门槛。使用 `preflight-cloud` 采证，由签名发布门禁复核当前账号归属、凭据代次和硬件证据。 [物理盘覆盖验收](../acceptance/inventory-and-capacity.md#redfish-物理盘覆盖验收)

### 主机以太网接口盘点

在站点的 Redfish 只读盘点配置中设置 `"inventory_network": true` 后，手动和定时盘点读取物理系统公布的 `ComputerSystem.EthernetInterfaces`。每台系统最多读取 256 个成员，范围为主机接口集合，包括其中公开的逻辑接口。BMC 管理器的独立接口集合不在采集范围内。缺少该集合链接时省略摘要，空集合报告零。请求沿用已配置地址、TLS 和站点读取额度。越界链接、重复成员、分页计数不一致及读取失败会终止本轮盘点并保留上次快照。 [DMTF EthernetInterface 模型](https://redfish.dmtf.org/schemas/v1/EthernetInterface.json)

项目资产详情和历史包含 `bare_metal.network`。在位接口分为已建立链路、链路断开、无链路、已禁用以及状态未知五组。`Absent` 成员不参与统计，已禁用接口优先归到禁用组。所有已建立链路都上报正速率时，`link_up_speed_mbps` 以十进制字符串保存这些链路的 `SpeedMbps` 合计。已建立链路为零时合计为 `"0"`，任一已建立链路缺少有效速率时省略合计。该值仅描述盘点时上报的活动链路速率。摘要只保存计数和速率，MAC、IP、VLAN 与设备 URI 不入库。

使用 `kind=bare-metal&include_network=true` 可在普通及大批量 CSV 上追加 `network_interface_count`、`network_link_up`、`network_link_down`、`network_no_link`、`network_disabled`、`network_unknown` 和 `network_link_up_speed_mbps`。摘要或速率缺失时相应单元格留空。控制台按裸金属类型导出时自动请求这些列，滚动部署时先升级所有 API 实例，再切换控制台。

```sh
cloud-manager assets export TENANT PROJECT --kind bare-metal --account BMC_ACCOUNT --include-network
cloud-manager assets export-large TENANT PROJECT --kind bare-metal --account BMC_ACCOUNT --include-network --output hosts.csv
```

机房接入预检可逐台核对在位接口数、最少活动链路数和 BMC 上报速率合计。签名发布门禁复核批准清单及当前账号绑定。 [主机链路覆盖验收](../acceptance/inventory-and-capacity.md#redfish-主机链路覆盖验收)

### 内存模块健康与槽位

在站点 Redfish 只读配置中设置 `"inventory_memory": true` 后，手动和定时盘点会读取各物理系统公布的 `Memory` 集合。每台系统最多读取 256 个成员。集合、分页和成员自链接须属于当前系统。错配、重复成员、重复完整槽位坐标和读取失败会保留上一次成功盘点。查询沿用站点凭据、TLS 和读取额度。 [DMTF Memory](https://redfish.dmtf.org/schemas/v1/Memory.json) · [Redfish 状态定义](https://redfish.dmtf.org/schemas/v1/Resource.json)

项目资产和历史中的 `bare_metal.memory` 分别保存上报的槽位、在位、空槽、状态未分类、健康、警告、严重及健康未知的数量。状态已分类且所有在位模块均报告正容量时，`installed_mib` 给出容量合计。完整空集合报告零，未公布集合时省略模块摘要。`memory_gib` 继续表示整机报告的可用内存摘要。控制台可展开警告和严重故障的数字槽位。只有插座、控制器、通道和槽位都上报且可核验时才发布坐标。序列号、设备标签和 BMC 资源路径留在站点。

普通及大批量 CSV 使用 `kind=bare-metal&include_memory=true` 追加内存覆盖、健康、容量及故障槽位列。位置格式为 `严重程度:插座/控制器/通道/槽位`。部署时先升级 API，再切换自动请求新列的控制台。

现场接入可使用账号归属项目的签名预检，逐台核对批准的设备、模块数、容量和故障槽位覆盖。 [内存覆盖验收](../acceptance/inventory-and-capacity.md#redfish-内存模块覆盖验收)

部署前执行 `cloud-manager migrate`，然后升级 API 和告警控制器。启用定时裸金属盘点后，「项目告警」可筛选「裸金属内存健康」。在位模块上报 Warning 或 Critical 时，系统为设备生成一条告警，可从告警打开资产查看已核验的故障槽位。告警降级或恢复需要新鲜盘点完整覆盖槽位状态与在位模块健康。完整证据确认无在位模块时结束监控。 [告警与签名通知](../operations/project-operations.md#项目告警)

```sh
cloud-manager assets export TENANT PROJECT --kind bare-metal --account BMC_ACCOUNT --include-memory
cloud-manager assets export-large TENANT PROJECT --kind bare-metal --account BMC_ACCOUNT --include-memory --output memory.csv
```

### BIOS 和 BMC 固件版本盘点

在站点的 Redfish 只读盘点配置中设置 `"inventory_firmware": true`，然后运行一次手动盘点或等待定时盘点。资产和历史的 `bare_metal.firmware` 展示服务报告的 `redfish_version`、物理系统的 `bios_version` 和按版本排序的 `bmc_firmware_versions`。缺少协议或 BIOS 版本时相应字段留空。BMC 列表只纳入设备的 `ManagedBy` 所指向且通过 `ManagerForServers` 反向确认的 BMC，每台物理系统最多检查 8 个关联管理器。没有关联 BMC 时省略 BMC 版本；关联已公布但地址、版本或反向关系无法验证时保留上次成功盘点。读取沿用站点 TLS 和请求额度，管理 URI 和凭据留在站点。 [DMTF ComputerSystem](https://redfish.dmtf.org/schemas/v1/ComputerSystem.json) · [DMTF Manager](https://redfish.dmtf.org/schemas/v1/Manager.json)

项目资产搜索支持按上述版本做不区分大小写的子串查找。变更历史同时查找更新前后的版本。资产中的版本以最近一次成功盘点为准。需要单台设备的现场发布报告时，使用[版本与物理系统核验](#版本与物理系统核验)，由该命令独立复查设备及其管理器。

普通及大批量 CSV 用 `kind=bare-metal&include_firmware=true` 追加 `redfish_version`、`bios_version` 和 `bmc_firmware_versions`。多个 BMC 版本在同一单元格内以分号分隔。控制台按裸金属类型导出时自动请求版本列。滚动部署时先升级所有 API 实例，再切换控制台。

```sh
cloud-manager assets export TENANT PROJECT --kind bare-metal --account BMC_ACCOUNT --include-firmware
cloud-manager assets export-large TENANT PROJECT --kind bare-metal --account BMC_ACCOUNT --include-firmware --output firmware.csv
```

### 机箱风扇和电源模块健康

在站点的 Redfish 只读盘点配置中设置 `"inventory_chassis_health": true`，再运行手动或定时盘点。采集读取 `ComputerSystem.Links.Chassis`，并用机箱公布的 `Links.ComputerSystems` 反向核对归属。只读取当前物理系统独占机箱的组件。共享及未确认独占的机箱计入未核验数量。每系统最多检查 16 个机箱，以及风扇和电源模块各 512 个成员，含缺席槽位。 [DMTF Chassis](https://redfish.dmtf.org/schemas/v1/Chassis.json)

风扇优先读取 `ThermalSubsystem.Fans` 集合，电源模块优先读取 `PowerSubsystem.PowerSupplies` 集合。未公布对应集合时，兼容 `Thermal.Fans` 和 `Power.PowerSupplies` 的内联数组。跨来源链接、分页不完整、重复成员或读取失败会保留上次成功盘点。请求使用既有 TLS、站点身份及读取额度。 [DMTF 数据模型](https://redfish.dmtf.org/schemas/v1/DSP0268_2025.2.html)

资产及变更历史的 `bare_metal.chassis_health` 记录机箱覆盖范围和已上报组件的数量及健康。已确认的空集合报告零，缺少组件集合时省略对应摘要。缺席槽位从设备计数中排除，未上报健康状态的在位模块计入未知。资产仅保存汇总值。使用 `kind=bare-metal&include_chassis_health=true` 可为普通及大批量 CSV 追加机箱覆盖、风扇和电源模块的健康列。控制台自动请求这些列，滚动部署时先升级 API 实例，再切换控制台。

项目告警可分别追踪风扇和电源模块健康。已确认的故障可以触发告警，降级和恢复要求所有关联机箱均完成独占核验，并完整上报对应组件的健康状态。在「项目告警」筛选「裸金属风扇健康」或「裸金属电源模块健康」，再从详情跳转到资产。 [项目告警](../operations/project-operations.md#项目告警)

在接入现场 BMC 时，账号归属项目可用 `preflight-cloud` 按批准的系统数、风扇数和电源模块数采集只读签名验收证据。 [机箱覆盖验收](../acceptance/inventory-and-capacity.md#redfish-机箱覆盖验收)

```sh
cloud-manager assets export TENANT PROJECT --kind bare-metal --account BMC_ACCOUNT --include-chassis-health
cloud-manager assets export-large TENANT PROJECT --kind bare-metal --account BMC_ACCOUNT --include-chassis-health --output hosts.csv
```

### 机箱温度传感器

在站点的 Redfish 只读配置中设置 `"inventory_chassis_temperature": true`，再运行手动或定时盘点。该选项独立于风扇和电源模块采集，只读取经双向关联确认由当前系统独占的机箱。每系统最多检查 512 个传感器成员，包含缺席、其他类型和未分类成员。优先读取 `Chassis.Sensors` 集合中的 `Temperature` 类型，机箱未公布该集合时使用旧版 `Thermal.Temperatures`。分页、归属、自链接或读取校验失败时保留上次成功盘点。 [DMTF Redfish 数据模型](https://redfish.dmtf.org/schemas/DSP0268_2026.1.html)

资产和变更历史以 `bare_metal.chassis_health.temperature_sensors` 提供覆盖数量、健康计数、未分类数量、有效摄氏读数数量和可选的最高温度。只有可用且带摄氏单位的现代读数或有效的 `ReadingCelsius` 参与汇总。最高温度四舍五入到整数。缺少温度数据时省略摘要，完整的空集合报告零。原始传感器标识保留在 BMC。

普通和大批量 CSV 可用 `kind=bare-metal&include_chassis_temperature=true` 追加温度列。控制台在裸金属导出时自动请求该选项。升级时先运行数据库迁移并升级 API，再切换控制台。温度告警使用 BMC 上报的健康状态，摄氏读数供查看和导出。 [项目告警](../operations/project-operations.md#项目告警)

账号归属项目可用 `preflight-cloud` 按每台设备的传感器数量和有效摄氏读数门槛采集签名证据。 [温度覆盖验收](../acceptance/inventory-and-capacity.md#redfish-温度覆盖验收)

```sh
cloud-manager assets export TENANT PROJECT --kind bare-metal --account BMC_ACCOUNT --include-chassis-temperature
cloud-manager assets export-large TENANT PROJECT --kind bare-metal --account BMC_ACCOUNT --include-chassis-temperature --output temperatures.csv
```

### Redfish 事件触发盘点

先启用该账号的裸金属盘点计划，再由项目管理员在「盘点事件来源」给 BMC 专用项目服务身份授权。机房管理网内配置 Redfish EventService 订阅，`Destination` 指向云管 HTTPS 地址下的 `/v1/tenants/{tenant}/projects/{project}/cloud-accounts/{account}/inventory-events/redfish`。填 `Protocol` 为 `Redfish`、`EventFormatType` 为 `Event`，并把账号已核验的 `redfish:服务UUID:站点` 原样填入 `Context`。支持 `HttpHeaders` 的 BMC 可以配置专用服务 Bearer，其他设备可通过受信任的站点转发器投递。凭据和订阅配置由机房运维保管。 [DMTF Redfish EventService](https://redfish.dmtf.org/schemas/DSP0266_1.20.1.html#post-to-subscription-collection)

每次投递最多 1 MiB、1,024 条事件。云管复核账号、事件来源授权和订阅 `Context`，接受每条事件自己的 `Context` 或旧版投递的顶层 `Context`。带 `/redfish/v1/Systems` 或 `/redfish/v1/Chassis` 路径的条目触发本站点裸金属盘点。其他条目计入 `ignored`。域名、查询参数和带片段的来源地址会被拒绝。所有事件链接仅用于校验和去重，实际读回由盘点计划使用已配置的 BMC 地址发起。

```json
{
  "Destination": "https://cloud-manager.example.net/v1/tenants/TENANT/projects/PROJECT/cloud-accounts/ACCOUNT/inventory-events/redfish",
  "Protocol": "Redfish",
  "EventFormatType": "Event",
  "Context": "redfish:6dfa9bd0-98bf-49a1-ad93-a98567937e16:site-a",
  "HttpHeaders": [{"Authorization": "Bearer <项目专用服务令牌>"}]
}
```

整批通过校验后持久受理并返回 HTTP 202。回执中的 `accepted`、`duplicates` 和 `ignored` 分别记录新增、重复和忽略的条数。条目按 `EventId` 去重。缺少 `EventId` 时使用事件时间、来源路径、消息标识及参数判重。重组投递沿用已保存的逐条回执。正在执行的盘点保留原检查点，限流退避继续生效。可通过 CLI 提交事件并检查回执。

```sh
cloud-manager cloud-accounts inventory-event-submit-redfish TENANT PROJECT ACCOUNT < event.json
```

#### 核验事件送达和盘点完成

应用 `0333_redfish_scheduled_scan_evidence` 和 `0334_redfish_delivery_receipts`，再更新 API、控制器及 CLI。站点记录一个来源为 Systems 或 Chassis、具有新 `EventId` 的 Redfish 事件。使用 `CLOUD_MANAGER_DATABASE_URL` 或对应的 `_FILE` 指向主库，用 `CLOUD_MANAGER_API_TOKEN` 提供项目管理员服务令牌。将实际投递方的服务主体作为 `PRINCIPAL` 传入。

```sh
cloud-manager verify-redfish-event-delivery TENANT PROJECT ACCOUNT SITE PRINCIPAL EVENT_ID
```

命令从主库核对已接收事件、当前授权来源、账号凭据代次和已启用的盘点计划。成功报告包含事件回执摘要、计划 ID、接收时间、扫描代次及完成时间。只有事件提交后才领取、且完整提交资产的调度扫描可以作为证据。手动扫描、仍在运行的扫描、旧凭据或旧授权的回执都无法通过核验。升级前的回执缺少绑定字段，使用升级后的新事件重新核验。报告可与现场 BMC 或转发器的送达记录一起归档。

应用 `0335_redfish_delivery_digest` 并升级 API 后，新回执会在报告中提供首次受理批次的 `delivery_sha256`。重复投递或重组批次不会更新原摘要。保留首次投递的完整 JSON 正文，可用于[签名发布验收](../acceptance/release.md#redfish-事件送达验收)。

应用 `0359_redfish_delivery_scan_proof` 和 `0360_redfish_pending_delivery_index` 后，事件回执在首次符合条件的全量调度盘点提交时固定扫描代次、租约与开始和完成时间。后续盘点仍更新现有资产快照，事件证据继续使用原完成时间。升级前的回执如果还能从现有盘点记录核对，会在该记录被替换前保留对应证明。账号凭据、事件来源授权或计划状态仍按核验时的主库状态检查。分离数据库角色时，盘点控制器需要读取回执并更新这四个 `redfish_scan_*` 列。事件清理会一并移除附在该回执上的证明，需长期保存的材料应在回执保留期内归档。

候选 API 的 `GET /v1/tenants/{tenant}/projects/{project}/cloud-accounts/{account}/inventory-events/redfish/evidence` 接受 `site`、`principal` 和报告中的哈希 `receipt_id`。接口使用项目管理员服务令牌读取同一份主库证明，响应带 `Cache-Control: no-store`。待签和正式验签使用此接口核对归档，账号换代、授权撤销或计划停用均会阻止通过。

#### 使用站点 CLI 管理 EventService 订阅

先运行 `cloud-manager migrate` 应用 `0330_redfish_event_subscriptions` 和 `0331_redfish_subscription_guards`，再部署当前 CLI。CLI 通过 `CLOUD_MANAGER_DATABASE_URL` 或对应的 `_FILE` 连接主库，通过 `CLOUD_MANAGER_REDFISH_PROFILE` 读取私有 BMC 配置，并使用 `CLOUD_MANAGER_API_URL` 和 `CLOUD_MANAGER_API_TOKEN` 指定接收器的 HTTPS 基址及项目管理员服务令牌。创建和停用需要账号处于 `write_enabled`，私有配置须设置 `"allow_event_subscriptions":true`。创建还需要 `CLOUD_MANAGER_REDFISH_EVENT_TOKEN`，该服务身份须已取得同一账号的事件来源授权。BMC 须信任接收器的 TLS 证书。

```sh
cloud-manager redfish-subscription status TENANT PROJECT ACCOUNT SITE
cloud-manager redfish-subscription enable TENANT PROJECT ACCOUNT SITE
cloud-manager redfish-subscription disable TENANT PROJECT ACCOUNT SITE
```

`enable` 在已启用盘点计划和事件来源授权下登记创建，再向已验证 BMC 的 EventService 派发。命令保存登记版本和目标摘要，订阅令牌仅随 HTTPS 请求送往 BMC。`status` 读回订阅并核验站点、接收地址和 TLS 校验设置。`unmanaged` 表示存在匹配的站点自建订阅，由站点运维处理。`disable` 对云管已登记的订阅复核归属和强 ETag，再用 `If-Match` 停用。账号转移前应完成订阅停用。

回执中断时，`creating` 或 `deleting` 会保留在 PostgreSQL。再次运行命令时，云管只读核验这条登记，确认创建存在或停用后确实消失再更新状态。看到待确认状态时可再次运行 `status`。`missing` 表示已登记的订阅在 BMC 上消失，用 `disable` 结清该登记后可重新创建。拒绝或回执变化会保留在项目审计中。 [DMTF EventDestination 数据模型](https://redfish.dmtf.org/schemas/v1/EventDestination.v1_16_0.json)

`operation-recovery freeze` 生效期间，PostgreSQL 拒绝登记新的创建和停用，已有登记仍可通过 `status` 读回结算。解冻后，冻结前已开始核验的 CLI 也须退出，由新的命令发起核验。冻结前已经派发的 BMC 请求需要继续对账。账号转移遇到 `creating`、`active` 或 `deleting` 登记会返回 409。源项目管理员须先将登记结清为 `absent`，再提交转移。若升级前已转移账号且存在旧订阅，先由站点管理员核对 BMC 上的接收地址和项目归属。

订阅登记提交后，Redfish 适配器在发出创建或停用请求前复核项目管理权限、账号绑定、写入开关、恢复冻结和登记版本。创建同时复核投递身份授权和盘点计划。复核失败时 BMC 收不到写请求。CLI 在原账号绑定和登记版本仍有效时恢复登记前的状态。账号或登记版本发生变化时，由当前有权的管理员通过 `status` 核对，必要时按双人恢复流程结算。

#### 结算未生效的订阅变更

应用迁移 `0332_redfish_subscription_recovery`。创建或停用回执丢失后，先运行 `status`。若订阅仍处于待确认状态，站点管理员须隔离原派发进程、撤销其旧 BMC 凭据，并查明旧请求已结束。将现场审计、隔离和只读检查结果归档，计算归档的 SHA-256。完成账号凭据轮换及重新校验后，将新代次写入私有配置。平台还要求登记已满一分钟。

```sh
cloud-manager redfish-subscription request-recovery TENANT PROJECT ACCOUNT SITE REVISION EVIDENCE_SHA256
cloud-manager redfish-subscription approve-recovery TENANT PROJECT ACCOUNT SITE REVISION EVIDENCE_SHA256
```

申请使用项目管理员的服务令牌，`REVISION` 取待确认登记的 `status` 输出。独立审批人核对归档原件后，用项目审批人服务令牌提交相同版本与摘要。审批命令用新凭据读取 BMC。完整订阅清单中无匹配条目时才可撤销待创建登记。原订阅仍精确匹配时才可撤销待停用登记。BMC 上已确认生效的操作继续用 `status` 结算。这两条恢复命令均不派发 BMC 订阅写入。平台原子保存结论和项目审计，站点保管原始证据。原申请的审批可在登记和账号代次保持有效时重试。

### 版本与物理系统核验

站点管理员使用 `CLOUD_MANAGER_API_TOKEN` 和只读的 `CLOUD_MANAGER_REDFISH_PROFILE` 生成某台已盘点设备的现场报告。

```sh
cloud-manager verify-redfish-hardware TENANT PROJECT ACCOUNT SITE SYSTEM_UUID > redfish-hardware.json
```

命令在连接前、每次 BMC 请求前及生成报告前，通过主库复核项目成员权限、资产归属和云账号凭据。服务根请求计入 `identity`，其余请求计入 `control-read`，与相同远端身份的盘点和操作共用 `cmp_cloud_read_budgets`。采证进程的数据库连接需要共享读取额度的更新权限。授权发生变化，或在采证期限内无法取得额度时，命令退出失败并省略报告。

报告记录构建版本、服务 UUID、Redfish 协议版本、物理系统 UUID、电源状态、设备提供的 BIOS 版本，以及关联 BMC 的固件版本。管理路径、地址和凭据留在站点。

BIOS 版本中的括号日期可使用 `年/月/日` 或 `月/日/年` 风格的数字分段。采证保留设备返回的原值，签名发布时仍逐字核对批准版本和前后报告。 [DMTF 机架服务器样例](https://redfish.dmtf.org/redfish/mockups/v1/1887)

适配器交叉核对系统的 `ManagedBy` 和 BMC 的 `ManagerForServers`，并在同一轮重新读取关键资源。服务身份、版本、系统 UUID、关联或状态发生变化时，命令退出失败并省略报告。缺少这些关联的 BMC 仍可使用常规盘点。 [DMTF Redfish 数据模型](https://redfish.dmtf.org/schemas/DSP0268_2026.1.html)

项目还可使用 `preflight-cloud` 一次核对同一账号的完整设备清单及各设备的三个批准版本。启用 `inventory_firmware` 后，在版本 3 清单添加 `redfish_firmware`。签名报告保存设备及版本摘要，版本原文随批准清单归档。 [固件版本签名预检](../acceptance/inventory-and-capacity.md#redfish-固件版本签名预检)

#### 使用 DMTF 样例复验盘点与采证

准备独立的 PostgreSQL 测试库，将 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向它。在云管模块目录执行下列命令。测试通过临时 HTTPS 服务原样读取 DMTF 的服务根、Systems 清单、物理系统和 BMC Manager 响应，再验证平台账号登记、盘点发布、项目授权下的硬件采证，以及 BMC 版本变化前后的项目预检。实体设备的电源和一次性 PXE 按现场验收步骤执行。

```sh
git clone https://github.com/DMTF/Redfish-Mockup-Server.git /path/to/redfish-mockups
git -C /path/to/redfish-mockups checkout --detach 23d21f9a3610f6b6fbb71ffc941296b159a524d2
CLOUD_MANAGER_TEST_REDFISH_MOCKUP_DIR=/path/to/redfish-mockups/public-rackmount1 \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceRedfishDMTFRackmount$'
```

物理存储验收使用 DMTF 的 `public-localstorage` 模型。准备独立 PostgreSQL，下载 DMTF Redfish Publications 的 `2026.2` 版本，检出提交 `4f81814e399213c9055863ddaff42791c6b3706a` 后按下例执行。测试先读取原始样例，再注入明确的磁盘健康变化与 429，核对资产历史、两种 CSV、CLI 和项目隔离。 [DMTF 样例发布仓库](https://github.com/DMTF/Redfish-Publications/tree/4f81814e399213c9055863ddaff42791c6b3706a/mockups/public-localstorage)

```sh
CLOUD_MANAGER_TEST_REDFISH_STORAGE_MOCKUP_DIR=/path/to/Redfish-Publications/mockups/public-localstorage \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceRedfishDMTFStorage$'
```

使用同一份 `public-localstorage` 样例可验证主机链路预检。测试先核对两条活动链路、合计 2,000 Mbit/s，再注入一条链路断开，确认批准清单的链路门槛拒绝该设备。

```sh
CLOUD_MANAGER_TEST_REDFISH_NETWORK_MOCKUP_DIR=/path/to/Redfish-Publications/mockups/public-localstorage \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceRedfishDMTFNetwork$'
```

机箱健康使用同一 `public-rackmount1` 样例。验收现代集合优先读取，并通过隐藏样例中的现代入口复验原始内联数组。测试同时覆盖风扇状态变化、资产历史、CSV 和限流回退。

```sh
CLOUD_MANAGER_TEST_REDFISH_CHASSIS_MOCKUP_DIR=/path/to/redfish-mockups/public-rackmount1 \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceRedfishDMTFChassisHealth$'
```

### 裸金属电源操作

先应用迁移 `0118_bare_metal_power` 并更新 API 和 Worker。管理员使用账号当前 ETag 对 `/cloud-accounts/{account}` 提交 `{"action":"enable-bare-metal-power"}`，再对该站点执行完整盘点。账号初次校验、凭据轮换和恢复后进入待校验或只读状态，需重新启用。可用 `disable-bare-metal-power` 关闭派发。两种操作均递增账号代次并记录审计。

将同一凭据引用配置到 `CLOUD_MANAGER_WORKER_PROFILES`，指向填有当前账号代次并启用了 `"allow_power":true` 的私有配置。Worker 配置使用 BMC 上具备相应电源权限的专用主体，盘点配置可继续使用只读主体。控制台资产行或 `POST /v1/tenants/{tenant}/projects/{project}/bare-metal/power` 受理申请。使用资产归属版本作为 `If-Match`，并提供 `Idempotency-Key`。

```bash
cloud-manager operations bare-metal-power TENANT PROJECT --idempotency-key KEY --if-match REVISION < power.json
```

```json
{"account":"bmc-account","region":"site-a","asset_id":"11112222-3333-4444-8666-777788889999","action":"power-on-bare-metal"}
```

动作包括 `power-on-bare-metal` 开机和 `shutdown-bare-metal` 优雅关机。须由独立审批人批准。队列派发前复核账号和资产代次、审批与工单，并检查同一物理系统 UUID、动作地址与允许的 ResetType。Redfish 完成最后一次设备和动作读取后，Worker 在发送写请求前再次复核租约、审批、工单、账号和资产授权、部署绑定及恢复冻结。持有效租约但复核未通过时，操作以 `dispatch_unavailable` 失败。租约已失效时，由接管的 Worker 对已登记的操作继续只读核对。已经处于目标电源状态时只读确认。相同物理 UUID 同时只保留一项活动电源操作。

每个申请至多提交一次 BMC 写入。连接中断或异步受理后继续只读核对，确认同一系统达到目标状态时原子更新资产、操作状态和发件箱。观测耗尽则保留待复核状态。审批人可用现有 `/operations/{id}/retry-observation` 带证据引用恢复只读对账。真实 BMC 执行和访客关机仍待现场验收。[DMTF ComputerSystem Reset](https://redfish.dmtf.org/schemas/v1/DSP2046_2025.2.html)

电源、部署开机和一次性 PXE 写入收到 `202 Accepted` 及有效 `Retry-After` 时，Worker 将受理事件和首次只读核验时间在同一事务提交。提示支持秒数和 HTTP 日期，按常规 15 秒间隔与 BMC 提示中较长者排程，最长 24 小时。无有效提示时沿用常规间隔。其他 Worker 接管后按持久化时间直接读取已绑定的物理系统，并用设备状态判定结果。 [DMTF Redfish 异步操作](https://redfish.dmtf.org/schemas/DSP0266_1.20.1.html#asynchronous-operations)

应用 `0326_redfish_operation_read_budgets` 后升级 Worker。Redfish 电源、部署开机和 PXE 使用 `cmp_operation_read_budgets` 的 `identity`、`preflight`、`observation` 规则，并与定时盘点按同一 Redfish 远端身份共享 `cmp_cloud_read_budgets`。服务根查询计入身份额度，设备、集合与动作定义读取计入控制面额度。派发登记前和只读对账时，额度不足会延期且不消耗队列尝试。已登记派发后的最终读取若因额度不足无法完成，该申请以 `dispatch_unavailable` 结束，BMC 写入次数为零。配置额度时应保证完整盘点和派发前核验能在各自执行期限内完成。 [共享读取预算](../inventory/project-assets.md#vmware-与-redfish-定时盘点读取预算)

使用 [Redfish 裸金属电源验收](../acceptance/release.md#redfish-裸金属电源验收) 将前后状态报告与操作账本纳入签名发布归档。

### 裸金属一次性 PXE 启动配置

应用 `0119_bare_metal_pxe` 并更新 API 和 Worker。沿用裸金属账号写入开关，在 Worker 的私有 BMC 配置中设置 `"allow_pxe":true`。控制台可从关机资产提交申请，API 为 `POST /v1/tenants/{tenant}/projects/{project}/bare-metal/pxe`。提交使用资产归属版本、幂等键和独立审批。

```bash
cloud-manager operations bare-metal-pxe TENANT PROJECT --idempotency-key KEY --if-match REVISION < pxe.json
```

```json
{"account":"bmc-account","region":"site-a","asset_id":"11112222-3333-4444-8666-777788889999","action":"stage-bare-metal-pxe"}
```

`stage-bare-metal-pxe` 设置下一次启动为 PXE，`cancel-bare-metal-pxe` 取消当前的一次性 PXE。Worker 仅在同一物理系统处于关机状态时处理。设置前须确认 BMC 声明支持 PXE，已有其他启动覆盖时拒绝变更。BMC 须提供强 ETag，更新携带 `If-Match`，并在发送前执行与裸金属电源操作相同的授权复核。目标状态已经满足时直接进入只读确认。PATCH 回执丢失时只观察，不重发。结果以关机状态下读回的启动配置为准。

该操作的终态表示启动配置已核对。开机仍走独立的电源审批。站点部署方负责 PXE 服务、隔离网络和安装内容，系统安装结果与清理回收另行验收。[DMTF BootSourceOverride](https://redfish.dmtf.org/schemas/v1/DSP2046_2025.2.html)

应用 `0320_redfish_pxe_evidence` 后，可用 `verify-redfish-hardware` 采集新操作前后的 `boot_override`。报告区分已禁用覆盖、一次性 PXE、其他覆盖和未报告。已有目标配置的零写入回查、以及 ETag 冲突导致未更新的操作，均不能作为成功写入的发布证据。 [Redfish 一次性 PXE 验收](../acceptance/release.md#redfish-一次性-pxe-验收)

### 裸金属部署与安装收据

应用迁移 `0120_bare_metal_deployments`。先确认一次性 PXE 配置成功，再提交开机申请。在独立开机审批前，由项目管理员关联这两项操作、已选安装镜像的 SHA-256，以及本项目具有只读成员身份的专用安装器服务主体。两个操作必须属于同一账号、站点、物理 UUID 和资产代次。

项目管理员从操作记录打开待审批的裸金属开机，在「裸金属部署」核对系统与预填的 PXE 操作，输入安装器服务主体 ID 和镜像摘要。项目成员可在同一详情刷新部署状态，独立审批人在批准前核对系统 UUID、PXE 操作、安装器和镜像摘要。安装器回报后，详情显示证据摘要和收到回报的时间。

```bash
cloud-manager operations register-deployment TENANT PROJECT < deployment.json
cloud-manager operations approve TENANT PROJECT BOOT_OPERATION --decision approve --deployment-id DEPLOYMENT
cloud-manager operations get-deployment TENANT PROJECT DEPLOYMENT
cloud-manager operations report-deployment TENANT PROJECT DEPLOYMENT < receipt.json
```

登记字段为 `stage_operation`、`boot_operation`、`image_sha256`、`installer_id`。安装器使用自己的服务令牌提交 `system_id`、`image_sha256`、`result` 和 `evidence_sha256`。结果为 `installed` 或 `failed`。API 集合路径为 `/v1/tenants/{tenant}/projects/{project}/bare-metal/deployments`，收据写入路径为 `/{deployment}/receipt`。

项目操作详情的可选字段 `bare_metal_deployment` 包含管理员可登记的 `stage_operation` 或已关联的 `deployment`。批准已关联部署的开机操作时，在 `POST /operations/{operation}/approval` 的正文提供已核对的 `deployment_id`。遗漏、ID 不匹配或待审批部署已过期会返回 409。控制台会随批准发送 ID。

登记保留两小时。Worker 开机前再次校验安装器代次和一次性 PXE 设置，确认同机上电且一次性覆盖已消费才完成开机操作。部署等待安装回报期间，其他平台电源或 PXE 变更及资产归属转移被拒绝。开机明确失败时展示 `boot_failed` 并解除部署保留；待回报任务到期显示 `expired`。开机确认后，指定安装器可登记终态。重复提交相同结果与证据摘要返回原回执，冲突结果被拒绝。账号、资产或安装器代次变化会拦截回报。

站点部署方负责 PXE 网络、镜像供给和安装器。安装收据记录由已绑定安装器提交的证据摘要，现场验收还需核对实际介质、网络隔离、系统启动和清理回收。

站点安装器可用 `k3s-fleet install-confirm -record-attempt FILE` 在提交前保存证据。控制端已入账但响应丢失时，`install-reconcile` 可凭该证据只读确认原回执及入账时间。 [机房装机对账](../operations/k3s-fleet.md#计划与批量装机)

[Redfish 裸金属部署验收](../acceptance/release.md#redfish-裸金属部署验收) 将安装证据原件与已批准的镜像、PXE 配置操作、实际部署开机及安装器回执绑定。

设备完成清理并跨项目交接后，原项目持有同一有效账号代次的读权限时，可以通过 `get-deployment` 查阅回收申请前已记录的安装回执。成功的旧操作在 `bare_metal_power_admission` 或 `bare_metal_pxe_admission` 下提供 `handoff`，包含回收 ID、账号绑定的 Redfish 身份和回收申请时间。历史关联以 `0321_bare_metal_reclaim_transfer` 保存的归属事件为证，当前设备访问按当前归属授权。

迁移 `0324_bare_metal_handoff_recovery` 记录回收申请时的账号代次。回收期间完成换代恢复后，原始操作的 `handoff.recovery` 还标识最后批准的恢复 ID、凭据代次和归属版本。此关联要求同一个设备、BMC 账号及原项目，且原项目仍持有与交接时一致的有效账号读取权。

### 裸金属清理与回收

应用迁移 `0121_bare_metal_reclaims` 后更新 API 和 Worker。平台开机操作一旦进入派发或确认成功，即使派发之后超时或结果未知，设备的每次跨项目转移都要取得本次清理凭证。管理员先关机并确认当前站点盘点显示关机，随后提交账号、地域、物理 UUID 和站点清理服务主体。后者须是项目内启用的只读服务主体。申请需要当前资产归属版本和幂等键。

项目独立审批人批准后，指定服务在 30 分钟内领取一次授权。领取请求与证据回报均携带同一物理 UUID，并使用该服务主体的 Bearer 凭据。站点执行全盘清理及网络隔离，保存可供核验的证据原件，再触发一次同账号、同站点的完整关机盘点。用于回报的盘点须在领取后启动并完整结束。服务端校验关机证据和当前授权代次，登记证据 SHA-256。重复提交相同证据返回原记录。

应用迁移 `0220_bare_metal_scan_proof` 并升级 API 后，为待处理的裸金属回收执行一次新的完整盘点。迁移开始前已有的扫描代次没有新的开始和完成凭证，未完成或中断的代次也无法用于领取、核验和转移。数据库角色分离时，处理盘点的角色须有 `cmp_bare_metal_scan_proofs` 的读取、插入及更新权限，核验回收的角色须有读取权限。

迁移 `0219_bare_metal_reclaim_evidence` 将已验证的历史摘要登记为已使用，并保留历史回收记录。同一租户的其他回收使用相同摘要时，正常回报和恢复审批均返回 409，设备转移后也继续保留摘要。站点按每轮回收归档含回收 ID、物理 UUID 和清理结果的原件，再从原始字节计算摘要。数据库角色分离时，允许处理回收验证的 API 角色向 `cmp_bare_metal_reclaim_evidence` 插入记录。

申请至归属转移完成期间，平台阻止该物理 UUID 的电源和 PXE 变更。独立审批人在领取前可拒绝。授权被领取后，失败或回报缺失会继续保留操作限制，不能通过再次领取解除。所有裸金属归属转移均须有当前可读账号代次下、最近 10 分钟内的完整关机盘点，包括没有平台开机历史的设备。需要清理凭证时，转移与消费凭证在同一事务完成。转移失败保留原凭证和归属。

开始清理前，先确认来源项目和目标项目能读取对应的 Redfish 账号。可用现有账号共享操作授权目标项目，然后更新站点盘点。账号共享、解除共享和凭据轮换都会推进账号代次。归属转移时，若操作者在来源项目的账号读取权已撤销，API 返回 403。目标项目没有账号读取权时返回 409，设备归属和回收凭证均保留。共享读权限只用于盘点与只读核验，电源和 PXE 操作仍需相应的写授权和独立审批。

应用迁移 `0221_redfish_account_transfer` 后，转移已绑定的 Redfish 账号前，先将该账号已盘点过的设备逐台转入目标项目，并确保当前凭据的完整盘点在最近 10 分钟内完成。未明确归入目标项目的历史设备，以及未结算的设备操作、安装或回收都会使账号转移返回 409。未绑定 BMC 的账号可按原流程转移。数据库角色分离时，账号变更角色须能读取库存作用域、库存对象、盘点凭证、资产归属及裸金属任务表。

在控制台的资产列表打开裸金属行的「回收与归属」。项目成员可查看当前回收和证据摘要，管理员可发起回收或登记恢复申请，独立审批人可提交相应决定。凭证验证后，管理员可选择自己同样有管理权限的目标项目并确认转移。转移成功后刷新原项目资产列表。

```bash
cloud-manager operations request-reclaim TENANT PROJECT --idempotency-key KEY --if-match REVISION < request.json
cloud-manager operations current-reclaim TENANT PROJECT --account ACCOUNT --region SITE --system-id UUID
cloud-manager operations review-reclaim TENANT PROJECT RECLAIM < decision.json
cloud-manager operations claim-reclaim TENANT PROJECT RECLAIM < claim.json
cloud-manager operations report-reclaim TENANT PROJECT RECLAIM < receipt.json
cloud-manager operations get-reclaim TENANT PROJECT RECLAIM
```

API 集合路径为 `/v1/tenants/{tenant}/projects/{project}/bare-metal/reclaims`。用 `POST` 申请并用 `GET /{reclaim}` 查询。审批、领取和回报依次用 `POST /{reclaim}/approval`、`POST /{reclaim}/claim`、`POST /{reclaim}/receipt`。申请正文包含 `account`、`region`、`system_id`、`sanitizer_id`。审批正文包含 `decision`，值为 `approve` 或 `reject`。领取正文包含 `system_id`，回报正文包含 `system_id` 和 `evidence_sha256`。平台记录站点服务的清理回报与关机观测。站点须保管证据并验证实际擦除和网络隔离。

用 `GET /current?account=ACCOUNT&region=SITE&system_id=UUID` 查询设备当前的回收。仅当前归属项目可查询，设备没有活动记录时返回 `{"reclaim":null}`。已消费的回收可继续用原 ID 在来源项目追溯。

现场审核时，用有权读取原项目回收记录的令牌核对归档原件。指定现场确认的设备 UUID、该轮回收 ID 及原件的相对路径。普通回收只填 `--evidence`，经过恢复审批的记录同时提供 `--isolation`。原件须位于归档目录内，为非空常规文件，单个不超过 16 MiB。

```bash
cloud-manager operations verify-reclaim-evidence TENANT PROJECT RECLAIM --system-id UUID \
  --artifacts ./archive --evidence erase-report.log --isolation isolation-report.log > reclaim-verification.json
```

核验读取平台的 `verified` 或 `consumed` 回执，按原始字节比对清理及适用的隔离摘要。全部匹配后输出供归档的 JSON，包含项目、设备、回收记录及各原件的摘要。现场审核人仍须结合原件确认擦除范围和网络隔离结果。

发布验收可用 `operations verify-reclaim-release` 将独立签名、逐盘清理原件和网络隔离观测与指定构建的回收回执一起核对。 [裸金属清理与隔离签名验收](../acceptance/virtualization.md#裸金属清理与隔离签名验收)

迁移 `0321_bare_metal_reclaim_transfer` 后，消费凭证和写入归属事件在同一事务中保存关联。读取已消费回执时，`transfer` 返回该次交接的目标项目、归属版本和时间。数据库角色分离时，提供回执读取的 API 角色须具备归属事件表的读取权限。

#### 恢复已领取的回收任务

应用迁移 `0122_bare_metal_reclaim_recoveries`。若站点服务领取后失联，管理员须先使原服务授权代次失效，并取得现场证据，确认旧服务已隔离且对应物理设备已清理。管理员随后通过 `POST /{reclaim}/recovery` 登记 `recovery_id`、`system_id`、`isolation_sha256` 和 `evidence_sha256`。恢复 ID 由调用方生成。同一申请人以相同 ID 和正文重试会返回原记录。拒绝后可用新 ID 提交新证据。

在申请后启动并完成一轮显示关机的站点盘点。独立审批人核对原始证据，通过 `POST /{reclaim}/recovery/approval` 提交该申请的 `recovery_id` 与 `decision`。批准时平台复核当前账号和申请人代次、原清理授权及关机盘点，并记录审批与证据摘要。查询回收时可读到最新恢复申请。恢复过程保持设备操作限制，经过验证的凭证由原归属转移流程消费。

迁移 `0224_bare_metal_recovery_isolation` 将既有已批准恢复的隔离摘要加入原清理证据登记表。新恢复申请须提交不同的隔离和清理摘要。批准时，两份摘要均在同一事务内登记。同一租户使用已登记的摘要作为任一类证据时，回报或批准返回 409。拒绝和事务回滚均不占用摘要，原审批人的幂等重试仍返回原回执。部署时先迁移，再更新 API 副本。

应用迁移 `0323_bare_metal_reclaim_rebinding` 后，账号代次推进也可以触发已验证凭证的恢复流程。未消费凭证显示 `credential_stale: true` 时，控制台提供恢复入口并暂缓转移。按上述流程撤销原站点服务的授权代次，归档新的隔离和清理证据，以当前账号代次完成整轮关机盘点并获得独立审批。通过后可继续使用原回收 ID，按回执中的当前归属版本转移。原申请的幂等重试使用最初的 `If-Match`。每个回收至多保留一个待审批恢复申请，旧审批及证据摘要继续保留。账号再次变化时可为新代次申请恢复。

应用迁移 `0327_bare_metal_offline_interruption` 并升级 API 和盘点进程。清理核验之后观测到非关机状态，或完整盘点缺少该设备，都会中断关机证据。设备重新盘点为关机后，回执仍显示 `evidence_stale: true`，交接返回 409，CLI 也会拒绝用该回执核验发布证据。管理员可撤销原清理授权并提交新的隔离与清理证据，在同一账号代次完成新的完整关机盘点后，由独立审批人重新核验。恢复申请提交后再出现中断时，由审批人拒绝该申请，管理员以新 ID 和新证据重提。迁移会标记当时仍处于非关机或缺失状态的设备，后续中断以平台提交的观测为准。

```bash
cloud-manager operations recover-reclaim TENANT PROJECT RECLAIM < recovery.json
cloud-manager operations review-reclaim-recovery TENANT PROJECT RECLAIM < decision.json
```
