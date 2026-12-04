# 资产盘点和厂商接入

[返回云管文档目录](../../README.md)

## 资产盘点与恢复

- 账号的远端身份一经校验即固定。凭据引用和账号模式变化会提高代次。项目成员撤销或角色变化也提高代次。
- 盘点按租户、账号、地域和种类领取。空地域用于全局种类，具体映射由后续适配器提供。相同范围只允许一份有效租约。同凭据下接管到期租约会保留扫描代次和游标，并更新领取版本。游标过期或凭据代次变化会重新扫描。
- 每页事务同时保存资产和检查点。取得行锁后和提交前都使用数据库时钟核对扫描租约，定时盘点还会核对计划租约。等待锁期间到期时整页回滚，保留最近成功提交的资产、游标和完整扫描时间。重复对象按外部 ID 合并。扫描有可核对的分页上限。
- 游标失效、停滞或回到该轮已见的位置时，结束当前扫描代次，恢复后从首页重扫。停滞页和循环页不提交资产或缺失标记。腾讯云、阿里云和华为云的明确授权拒绝也走这条恢复路径。限流、临时故障和归属核验失败保留已提交检查点。旧租约收到的错误无法作废接管后的检查点。
- 变更 Worker 确认新资源时，与资产登记及终态事件一同使目标作用域的旧扫描失效。若已有扫描在读，迟到页会被拒绝，下一次领取从第一页开始。确认事务回滚时保留原扫描租约和检查点。
- 完整扫描只产生缺失候选。点查回写在锁定盘点范围后锁住资产行，重新核对候选状态和账号代次。另一笔确认已恢复或移除该资产时，迟到回包会被判为过期。授权和限流失败保留既有资产。云适配器负责将权威缺失与暂时不可见区分。
- 操作应用使用安装角色迁移。运行角色在完成权限定义后由各进程单独装配。产品以独立模块依赖 PostgreSQL 驱动。

首发合同见 [范围](../../scope.md)、[能力矩阵](../../capabilities.yaml)、[提交边界](../../state-transitions.md) 和 [验收](../../acceptance.md)。

### 盘点新鲜度

控制台「盘点新鲜度」和 `GET /v1/tenants/{tenant}/projects/{project}/governance/inventory-freshness` 提供项目可见的启用全量盘点计划。只读角色可查询自有和有效共享账号。各作用域按账号、地域和资源种类区分。停用计划、不可读账号、未排程的临时扫描和集群内专项计划不计入分母。

默认以最近 900 秒内、使用当前账号凭据版本完成的全量盘点为新鲜。较早的有效结果标为 `stale`，当前版本尚无完整结果标为 `pending`。进行中的同凭据盘点可以保留上次完成的状态，凭据轮换后须等新一轮完整提交。报告包含观测时间、汇总计数、最近完整盘点及下次执行计划。近期完成比例使用 `fresh / total`，没有启用范围时无比例。

调度汇总与新鲜度汇总使用同一个观测时间。每项计划在调度明细中有一种状态。

| 状态 | 含义 |
| --- | --- |
| `leased` | 当前计划已被控制器领取，计划租约仍有效。 |
| `scheduled` | 计划尚未到期，没有账号冷却推迟它的执行时间。 |
| `cooldown` | 账号仍在限流退避，冷却结束晚于计划时间。 |
| `account_busy` | 计划已到期，同账号另一个计划的租约仍有效。 |
| `ready` | 计划已到期，当前快照中没有有效的计划或账号租约，也没有账号冷却。 |

明细包含相应的有效租约和冷却截止时间。最近完整盘点、新鲜度及扫描运行标记独立统计，手动触发的扫描也可能仍在运行。可领取计划最久逾期以 `as_of` 减去当前 `ready` 范围中最早的 `next_at` 计算，向下取整为秒。没有 `ready` 范围时 API 返回 0。这个值是瞬时积压指标，历史等待分布需持续采样。

API 支持 `provider`、`account`、`state`、`dispatch_state`、`order`、`window_seconds`、`limit` 和 `after`。两个状态筛选只作用于明细。默认按计划 ID 排列。选择控制台「最早计划优先」或传入 `order=next_at`，按计划时间升序查看，同一时间按计划 ID 排列。窗口为 60 至 604800 秒，分页默认 50 条且最多 100 条。查询下一页时保留筛选和排序，并把 `next` 原样传入 `after`。每页的汇总和明细共享同一数据库快照。连续翻页使用各请求的最新快照，期间重新排程可能移动明细位置。

```sh
cloud-manager governance inventory-freshness TENANT PROJECT --provider tencent-cvm --window-seconds 900
cloud-manager governance inventory-freshness TENANT PROJECT --provider alibaba-ecs --state stale
cloud-manager governance inventory-freshness TENANT PROJECT --provider huawei-ecs --state pending
cloud-manager governance inventory-freshness TENANT PROJECT --dispatch-state ready --order next_at
```

从项目总览打开「机房与本地集群」，或在盘点新鲜度里选择同名范围，可在一张报表中查看 Redfish 地域和裸金属，以及自建 Kubernetes 集群、节点、持久卷、服务、入口路由、配额与限额、工作负载快照、HPA 和 PDB 策略快照及持续订阅。账号所属项目可查看带目标 ID 的计划，授权共享项目可查看站点的全量盘点计划。使用 `scope=site` 查询，响应中的 `target_id` 返回快照及订阅计划所绑定的集群 ID。

站点报表的完成时间须对应当前凭据代次，且不早于计划最近启用时间。节点、快照及订阅采用控制器已提交的成功结果。持续订阅采用独立的账号租约额度，普通盘点的账号冷却不影响订阅调度状态。发布采证使用默认全量盘点范围，并在该范围查询指纹和重复完成计数。

```sh
cloud-manager governance inventory-freshness TENANT PROJECT --scope site --order next_at
```

目标环境可通过 `cloud-manager governance asset-capacity TENANT PROJECT < workload.json` 验收项目资产查询。它使用同一个只读资产 API，按清单中的预期条数和资源作用域验证响应，并输出带清单摘要的固定到达率报告。清单可加入 `inventory`，采样三家优先云的盘点新鲜度与范围指纹。加入 `operations` 后，命令按预定时刻启动负载，并使用同一时间窗口核验操作受理数量、队列等待和云端收敛。配置和发布判定见[目标环境资产查询验收](../acceptance/inventory-and-capacity.md#目标环境资产查询验收)。

目标沙箱可并行运行 `cloud-manager operations measure-admission TENANT PROJECT < admission-workload.json`。命令向既有提交端点发送清单内的单项或批量请求，错过完整到达时隙的请求计为丢弃。报告从 HTTP 传输交接起记录实际尝试，分开记录客户端排队、HTTP 受理往返和回执，并可用同一窗口关联操作延迟报告。[操作受理 API 往返验收](../acceptance/inventory-and-capacity.md#操作受理-api-往返验收)

发布策略可启用 `capacity`，将两份负载清单和两份报告纳入签名证据。`operations verify-release` 检查同一部署及窗口，并用实时账本的操作 ID 集合摘要逐组对账。启用 `require_worker_revision` 时，一并查询整组操作的 Worker 版本证据。资产负载清单包含 `inventory.repeat_since` 时，发布核验也重新检查每个批准范围的两轮盘点计数。启用 `capacity.inventory_dispatch` 后，从签名绑定的控制器日志重算同一窗口内批准租户和厂商的领取次数及等待 p95。再启用 `require_scope_coverage` 时，发布项目所属租户仅统计清单内的账号、地域和资源类型，并须覆盖每个批准范围。[混合容量证据随操作发布核验](../acceptance/release.md#混合容量证据随操作发布核验)

在 `capacity.inventory_dispatch` 启用 `require_controller_revision` 可核对这批领取的控制器构建。部署使用干净 Git 工作区构建的候选控制器，并采集所有相关副本的领取日志。纳入验收的记录缺少 `controller_revision` 或与批准提交不符时，发布核验失败。报告按租户和厂商列出未核验的领取数。

使用 `capacity.inventory_dispatch.require_scope_binding` 可把领取日志与盘点采样的同一计划和凭据代次绑定。须同时启用 `require_scope_coverage` 与 `capacity.require_inventory_continuity`。发布核验按当前项目下的每家厂商重算摘要，并拒绝混用不同计划、凭据代次或启用时间的证据。

启用 `capacity.require_inventory_continuity` 后，发布核验要求归档的各轮盘点使用相同的范围绑定摘要，并从批准的 API 构建回读当前摘要、新鲜度和两轮完成证据。凭据轮换或计划重新启用后，需要重新采集容量验收。[盘点连续性核验](../acceptance/release.md#盘点连续性核验)

启用 `capacity.require_workload_api_revision` 和 `require_api_revision` 时，两份负载清单都须填写候选 `api_revision`。发布核验同时检查归档中的资产查询、盘点及结算读数、逐笔写入受理回执，以及当前 API 的构建版本。构建版本不符的受理回执仍随报告保存，供操作对账。[负载采集时的 API 构建核验](../acceptance/release.md#负载采集时的-api-构建核验)

混合负载采集和签名发布核验都检查数据库的观测时间。每个厂商须有负载前和负载结束后的快照，且至少有一轮采样的所有厂商快照都落在负载窗口内。

目标环境可使用只读的 `inventory-sample` 收集发布证据。`--expected-scopes` 填该项目和厂商筛选下已批准的作用域数。

```sh
cloud-manager governance inventory-sample TENANT PROJECT --provider tencent-cvm --expected-scopes 200 > inventory.ndjson
```

默认采集 31 次，每次完成后等 30 秒。每行样本保存服务端观测时间、900 秒窗口、新鲜度计数和调度汇总。样本须匹配预期范围数量，且至少 95% 在窗口内完成。完整运行输出 `type: summary` 结尾记录，任一样本未达门槛时退出状态非零。中断、请求失败或观测时间未递增时，保留已写样本并以非零状态退出。可用 `--account` 缩小范围，或用 `--samples` 和 `--interval` 调整采样。

使用 `--scope-manifest` 从标准输入读取已批准的清单，让每次观测逐项匹配租户项目下的厂商、账号、地域和资源类型。同数量换范围也会使样本失败。清单不超过 1 MiB，范围不能为空或重复。全局范围的 `region` 使用空字符串。

```json
{
  "tenant": "lab",
  "project": "compute",
  "scopes": [
    {"provider": "tencent-cvm", "account": "tc", "region": "ap-guangzhou", "kind": "instance"}
  ]
}
```

```sh
cloud-manager governance inventory-sample lab compute --provider tencent-cvm --scope-manifest < scopes.json > inventory.ndjson
```

API 的 `scope_fingerprint=true` 返回同一数据库快照内完整可见范围的 `scope-v1:` 指纹。该值随范围成员变化，与明细分页、排序、新鲜度及调度状态无关。响应也提供 `scope_binding_fingerprint`，将范围绑定到当前凭据版本、计划 ID 和最近一次启用时刻。清单模式的样本记录预期和实际范围指纹，以及绑定摘要。

验收两轮全量盘点时，给清单模式增加 `--repeat-since`，传入验收起点的 RFC 3339 时间。API 对应参数为 `repeat_since`，须与 `scope_fingerprint=true` 一起使用，时间最多精确到微秒。每个样本的 `repeat_summary` 分别统计在当前凭据版本下完成两轮、一轮和零轮的范围。扫描须从验收起点与当前计划启用时间中较晚的时刻起启动，并在观测快照前成功提交末页。计划重新启用后，验收从新启用时刻重新累计。最后一个样本必须覆盖清单中每个范围的两轮完成，同时所有样本仍须通过原有新鲜度门槛。结尾记录增加 `repeat_threshold_met`。

升级时先运行 `cloud-manager migrate` 应用当前版本的迁移。盘点完成记录依赖 `0134_inventory_completion`，调度报告依赖 `0137_inventory_account_dispatch`。窗口内两轮盘点依赖 `0223_inventory_repeat_window`。升级 API 和验收 CLI 后重新采集 `window_basis` 为 `scan_started_and_completed_since_activation` 的报告。缺少起始时间的历史扫描仍可为普通新鲜度提供基线。95% 目标须在真实厂商环境运行并采样。

## OpenStack 只读盘点

以安装角色完成迁移，再建立租户、项目并通过下方账号 API 登记 `openstack` 类型的待校验账号。账号的凭据引用必须和只读应用凭据文件的 `credential_ref` 相同。文件路径由 `CLOUD_MANAGER_OPENSTACK_PROFILE` 指定，文件权限为 `0600` 或更严格。

```json
{
  "credential_ref": "openstack/site-a/reader/v1",
  "site": "site-a",
  "project": "<Keystone 项目 UUID>",
  "identity_url": "https://keystone.example.com/v3",
  "application_id": "<应用凭据 ID>",
  "secret": "<由密钥管理系统写入>",
  "endpoint_origins": ["https://nova.example.com", "https://neutron.example.com", "https://cinder.example.com", "https://glance.example.com"]
}
```

```sh
go run ./cmd/cloud-manager verify-openstack tenant-id account-id
go run ./cmd/cloud-manager scan-openstack tenant-id account-id - region
go run ./cmd/cloud-manager scan-openstack tenant-id account-id RegionOne instance
```

地域从已授权的 Keystone 服务目录提取。区域内可盘点 `zone`、`instance`、`volume`、`network`、`subnet`、`security-group`、`security-group-rule` 和 `image`。站点标识由运维分配，在同一 Keystone 部署的全部配置中保持一致。服务目录仅使用允许的 HTTPS 源。账号校验成功后固定站点和 Keystone 项目身份，待校验账号转为只读。轮换时发布新版本文件、通过账号 API 更新凭据引用，再校验远端身份。

失败会退出并让出领取，后续执行从已提交游标续跑。调用失败、权限不足以及可能掩盖未授权结果的 404 保持原有资产记录。相关协议参见 [Keystone](https://docs.openstack.org/api-ref/identity/v3/) 与 [Nova](https://docs.openstack.org/api-ref/compute/)。

## VMware vSphere 只读盘点

通过项目云账号 API 登记 `vmware-vsphere`。使用 vCenter 只读服务主体，在 `CLOUD_MANAGER_VSPHERE_PROFILE` 指定的私有 JSON 文件写入 `credential_ref`、`endpoint`、`username`、`password`、`vcenter_uuid` 和 `datacenters`。`endpoint` 是受部署方管理的 HTTPS 源，`datacenters` 是允许读取的数据中心托管对象 ID 数组。私有 CA 可通过 `ca_pem` 提供。凭据文件权限为 `0600` 或更严格。

适配器先验证 TLS 证书和 vCenter UUID，再登录。每次连接复核配置中的所有数据中心可见。会话及容器视图随任务退出关闭，服务端会话 Cookie 与分页令牌只存在于当前任务内存。[vSphere ServiceInstance](https://developer.broadcom.com/xapis/vsphere-web-services-api/latest/vim.ServiceInstance.html) · [ContainerView](https://developer.broadcom.com/xapis/vsphere-web-services-api/latest/vim.view.ContainerView.html)

```bash
cloud-manager verify-vsphere tenant-id vcenter-account
cloud-manager scan-vsphere tenant-id vcenter-account - region
cloud-manager scan-vsphere tenant-id vcenter-account datacenter-7 instance
cloud-manager scan-vsphere tenant-id vcenter-account datacenter-7 image
cloud-manager scan-vsphere tenant-id vcenter-account datacenter-7 network
```

数据中心映射为地域，虚拟机映射为实例，VM 模板映射为镜像。VM 和模板以 `config.instanceUuid` 标识，网络使用已核验数据中心内的托管对象 ID。虚拟机关联的标准网络、分布式端口组及不透明网络可通过现有项目拓扑查询。平台控制台支持按类型和账号查看这些资产。定时控制器可使用同一凭据引用和数据中心范围。[VirtualMachine 属性](https://developer.broadcom.com/xapis/vsphere-web-services-api/latest/vim.VirtualMachine.html)

适配器先完整消费 PropertyCollector 分页，再将排序后的本地盘点数据分批提交。跨进程使用内容指纹和偏移续跑，结果发生变化时使旧代次重启。权限收缩后未看到的资源保留为缺失候选。项目仍按原有账号和资产归属授权；实例写入由账号授权层拒绝。单次采集上限为 100,000 个远端对象，另有响应体与内存预算，超限使采集失败。[PropertyCollector](https://developer.broadcom.com/xapis/vsphere-web-services-api/latest/vmodl.query.PropertyCollector.html)

## AWS EC2 只读盘点

使用 AWS SDK 的工作负载身份加载基础凭据，由它承担待纳管账号中的专用读取角色。角色信任配置中为每个账号绑定分配的外部 ID。通过账号 API 登记 `aws-ec2` 类型的待校验账号，凭据引用与 `CLOUD_MANAGER_AWS_PROFILE` 指向的私有文件一致。

```json
{
  "credential_ref": "aws/account-a/reader/v1",
  "region": "us-east-1",
  "role_arn": "arn:aws:iam::<账号 ID>:role/CloudInventoryReader",
  "external_id": "<此云账号的外部 ID>"
}
```

```sh
go run ./cmd/cloud-manager verify-aws tenant-id account-id
go run ./cmd/cloud-manager scan-aws tenant-id account-id - region
go run ./cmd/cloud-manager scan-aws tenant-id account-id us-east-1 instance
```

校验确认实际承担的角色、账号和分区，远端身份为 `分区:账号 ID`。区域内盘点 `zone`、`instance`、`volume`、`network`、`subnet`、`security-group`、`security-group-rule` 和账号自有 `image`。云端暂时不可见的点查结果保持待核对。AWS 停滞或失效的分页标识由控制器按协议拒绝或重新扫描。相关协议见 [STS GetCallerIdentity](https://docs.aws.amazon.com/STS/latest/APIReference/API_GetCallerIdentity.html) 与 [EC2 最终一致性](https://docs.aws.amazon.com/ec2/latest/devguide/eventual-consistency.html)。

### 安全组规则盘点

可以为 `security-group` 和 `security-group-rule` 分别登记定时扫描，也可手动执行。AWS 读角色需增加 `ec2:DescribeSecurityGroupRules`，Neutron 只读配置需允许列出和查看 Keystone 项目内的安全组规则。两个适配器均核对返回的账号或项目及父安全组标识。列表包括在产品外创建的规则，保留 IPv4、IPv6、协议、端口或 ICMP 字段及厂商返回的远端条件。 [EC2 DescribeSecurityGroupRules](https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_DescribeSecurityGroupRules.html) · [Neutron List security group rules](https://docs.openstack.org/api-ref/network/v2/#list-security-group-rules)

```sh
go run ./cmd/cloud-manager scan-aws tenant-id aws-account us-east-1 security-group
go run ./cmd/cloud-manager scan-aws tenant-id aws-account us-east-1 security-group-rule
go run ./cmd/cloud-manager scan-openstack tenant-id openstack-account RegionOne security-group
go run ./cmd/cloud-manager scan-openstack tenant-id openstack-account RegionOne security-group-rule
```

规则可先落库，等同一租户、账号和地域的父安全组完成有效观测后才按父组归属显示。列表、历史、CSV 和拓扑都使用同一授权。规则的 `ownership_source` 为 `security_group`，归属版本和项目继承父组，组归属移转后自动生效。父组待确认缺失、标签归属冲突或项目账号授权被撤销时，规则停止可见。完整扫描中未返回的规则会显示为待确认缺失，单次 404 保留记录。

## 腾讯云、阿里云和华为云只读盘点

正式纳管前可运行 `cloud-manager preflight-cloud`，按批准的账号、地域、资源类型和请求预算验证厂商读取权限。单账号清单使用下表的私有配置，多账号清单按凭据引用复用 `CLOUD_MANAGER_CONTROLLER_PROFILES` 映射。已纳管的账号可使用 `cloud-manager preflight-cloud TENANT PROJECT` 在 PostgreSQL 主库上只读核对项目授权、凭据代次和恢复状态，并在发布时在线复核。连接到热备时，项目预检在访问厂商前失败。预检期间发生冻结或解冻须重新采集。[只读预检与报告](../acceptance/inventory-and-capacity.md#三云只读盘点预检)

AWS 和 OpenStack 使用各自纳管命令的私有配置，也支持按项目核对已登记的只读账号。[AWS 与 OpenStack 预检范围及现场复验](../acceptance/inventory-and-capacity.md#aws-与-openstack-只读盘点预检)

VMware 与 Redfish 的只读预检覆盖站点证书和批准资源。VMware 将销毁视图和注销纳入同一个请求预算。[VMware 与 Redfish 预检清单](../acceptance/inventory-and-capacity.md#vmware-与-redfish-只读盘点预检)

登记账号时，腾讯云使用 `tencent-cvm`，阿里云使用 `alibaba-ecs`，华为云使用 `huawei-ecs`。三者使用现有账号登记 API、凭据代次、持久分页及项目资产 API。区域内可盘点 `zone`、`instance`、`network`、`subnet`、`security-group`、`security-group-rule`、`volume` 和 `image`。使用 `- region` 查看配置的地域范围。

| 厂商 | 私有配置环境变量 | 远端身份绑定 | 手动扫描示例 |
| --- | --- | --- | --- |
| 腾讯云 CVM | `CLOUD_MANAGER_TENCENT_PROFILE` | STS 返回的 `AccountId`，即所属主账号 UIN | `cloud-manager scan-tencent TENANT ACCOUNT ap-guangzhou instance` |
| 阿里云 ECS | `CLOUD_MANAGER_ALIBABA_PROFILE` | STS 返回的 `AccountId` | `cloud-manager scan-alibaba TENANT ACCOUNT cn-hangzhou instance` |
| 华为云 ECS | `CLOUD_MANAGER_HUAWEI_PROFILE` | IAM Token 返回的账号 Domain ID 和项目 ID | `cloud-manager scan-huawei TENANT ACCOUNT cn-north-4 instance` |

私有配置文件权限使用 `0600` 或更严格。通用字段为 `credential_ref`、`regions` 和 `account_id`。腾讯云与阿里云使用 `access_key_id`、`access_key_secret` 和临时凭据所需的 `security_token`，使用仅具备扫描所需权限的 CAM 或 RAM 身份。华为云配置一个地域及对应的 `project_id`，由凭据管理流程提供项目级 `iam_token`。华为云 Token 临近过期前需替换私有文件中的同项目 Token。更换凭据引用时先通过账号接口轮换，再核对远端身份。 [腾讯云 STS](https://cloud.tencent.com/document/api/1312/66098) · [阿里云 STS](https://api.alibabacloud.com/document/Sts/2015-04-01/GetCallerIdentity) · [华为云 Token 验证](https://support.huaweicloud.com/intl/en-us/ally-visitor-1-api-iam/en-us_topic_0057845585.html)

为三云纳管配置写入正整数 `credential_revision`。普通运行兼容尚未添加字段的旧配置。存在代次时，Worker、盘点、闲置分析和控制台代理会在联系厂商前核对账号代次。首次核验或凭据引用轮换后处于 `pending` 时，在新文件填写当前代次加一，核验成功后的 `read_only` 使用该代次。已经核验的账号使用当前代次。通过账号接口或 CLI 读取最新版本，身份或授权变更后与新凭据一起更新私有文件，再恢复运行与采证。基于项目的发布预检必须填写该字段。

分别使用 `cloud-manager verify-tencent TENANT ACCOUNT`、`cloud-manager verify-alibaba TENANT ACCOUNT` 或 `cloud-manager verify-huawei TENANT ACCOUNT` 核验远端身份。核验通过后账号进入 `read_only`，后续扫描验证目标资源的读取权限。定时扫描沿用 `cmp_inventory_schedules`，并在 `CLOUD_MANAGER_CONTROLLER_PROFILES` 的映射文件中加入相同的凭据引用和私有配置文件路径。主机资产 API 返回厂商、地域、状态和最近观测时间。 [腾讯云 CVM](https://cloud.tencent.com/document/product/213/15728) · [阿里云 ECS](https://help.aliyun.com/en/ecs/developer-reference/api-ecs-2014-05-26-describeinstances) · [华为云 ECS](https://support.huaweicloud.com/intl/en-us/api-ecs/ecs_02_0107.html)

将上述命令末尾的 `instance` 改为其他资源种类即可盘点相应资源。网络、块存储、镜像、可用区与主机权限分别授予。

| 厂商 | 只读网络 API | 分页及作用域 |
|---|---|---|
| 腾讯云 | [DescribeVpcs](https://cloud.tencent.com/document/api/215/15778)、[DescribeSubnets](https://cloud.tencent.com/document/api/215/15784)、[DescribeSecurityGroups](https://cloud.tencent.com/document/product/215/15808) | 走 VPC API 的字符串 `Offset` 和 `Limit`，安全组响应中的地域须与配置相符 |
| 阿里云 | [DescribeVpcs](https://www.alibabacloud.com/help/en/vpc/developer-reference/api-vpc-2016-04-28-describevpcs)、[DescribeVSwitches](https://www.alibabacloud.com/help/en/vpc/developer-reference/api-vpc-2016-04-28-describevswitches)、[DescribeSecurityGroups](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-describesecuritygroups) | VPC 和交换机使用页号并按已验证账号筛选及核对资源拥有者。安全组使用 ECS 的 `NextToken` |
| 华为云 | [ListVpcs](https://support.huaweicloud.com/api-vpc/vpc_apiv3_0003.html)、[ListVirsubnets](https://support.huaweicloud.com/intl/en-us/api-vpc/ListVirsubnets.html)、[ListSecurityGroups](https://support.huaweicloud.com/api-vpc/vpc_apiv3_0011.html) | 使用项目级 VPC v3 API，逐条核对项目 ID，按 `page_info.next_marker` 续页 |

项目的 `/assets/topology` 会解析已经盘点且对该项目可见的目标。三家均提供子网到 VPC 以及云主机到 VPC、安全组的关系。腾讯云和阿里云还会记录云主机到子网的关系，阿里云会记录安全组到 VPC 的关系。只读列表未提供生命周期状态的资源以 `observed` 展示。

块存储盘点分别调用腾讯云 CBS、阿里云 ECS 和华为云 EVS。卷拓扑展示厂商返回的挂载关系，同一卷到同一主机只保留一条边。华为云续页从厂商返回的链接中提取校验后的标记，请求仍发送到区域 EVS 端点。 [腾讯云 CBS DescribeDisks](https://cloud.tencent.com/document/product/362/16315) · [阿里云 ECS DescribeDisks](https://www.alibabacloud.com/help/zh/ecs/developer-reference/api-ecs-2014-05-26-describedisks) · [华为云 EVS ListVolumes](https://support.huaweicloud.com/api-evs/evs_04_2006.html)

镜像盘点限定在已验证账号或 IAM 项目拥有的镜像。腾讯云发送并核对 `PRIVATE_IMAGE`，阿里云发送并核对 `ImageOwnerAlias=self`，华为云发送并核对项目 `owner`。拓扑会关联已纳管的实例启动镜像。 [腾讯云 CVM DescribeImages](https://cloud.tencent.com/document/api/213/15715) · [阿里云 ECS DescribeImages](https://www.alibabacloud.com/help/zh/ecs/developer-reference/api-ecs-2014-05-26-describeimages) · [华为云 IMS ListImages](https://support.huaweicloud.com/api-ims/ims_03_0602.html)

可用区使用厂商在实例、子网和卷中引用的区标识，支持三类资源的 `in_zone` 拓扑。阿里云和华为云的可用区列表仅提供区信息，资产状态记为 `observed`。 [腾讯云 CVM DescribeZones](https://cloud.tencent.com/document/product/213/15707) · [阿里云 ECS DescribeZones](https://www.alibabacloud.com/help/zh/ecs/developer-reference/api-ecs-2014-05-26-describezones) · [华为云 ECS ListServerAzInfo](https://support.huaweicloud.com/intl/zh-cn/api-ecs/ecs_02_1501.html)

安全组规则沿用父安全组的项目可见范围。部署时分别为 `security-group` 和 `security-group-rule` 配置扫描计划，使项目查询能解析规则归属。腾讯云和阿里云从已验证账号的安全组列表逐组读取，阿里云还检查规则页返回的地域和安全组。华为云按项目分页并逐条核对项目 ID。三家都保留入站、出站和允许或拒绝等字段。 [腾讯云 DescribeSecurityGroupPolicies](https://cloud.tencent.com/document/api/215/15804) · [阿里云 DescribeSecurityGroupAttribute](https://www.alibabacloud.com/help/zh/ecs/developer-reference/api-ecs-2014-05-26-describesecuritygroupattribute) · [华为云 ListSecurityGroupRules](https://support.huaweicloud.com/api-vpc/vpc_apiv3_0017.html)

阿里云、华为云使用厂商规则 ID。腾讯云规则资产使用基于父组、方向、匹配条件、动作及描述计算的 ID，重复规则按出现次数区分。单纯调整排序或优先级会更新资产展示，规则 ID 保持稳定。

已通过厂商协议 TLS 夹具和真实 PostgreSQL 验收，覆盖三家多页扫描、规则页限流后的断点续跑、作用域不匹配拒绝、卷挂载去重、镜像归属和拓扑查询。真实云账号的地域、权限及限流行为仍需在沙箱验收。
