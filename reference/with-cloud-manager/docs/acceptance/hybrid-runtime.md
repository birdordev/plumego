# 跨环境利用率与容量验收

[返回验收目录](../../acceptance.md)

## 采集与适用范围

- 三云使用闲置分析已写入的真实指标序列。对接账号运行 `idle-controller` 并开启实例采集计划，验收要求最近的七天 CPU 采样窗完整。验收报告记录序列覆盖和 CPU 峰值。三云实例纳管/放量的签名流程继续使用原有发布门禁。
- Docker 在连接器的 `docker` 配置中启用 `collect_stats`，仅采集批准 Compose 项目的运行中容器。每轮最多 32 个容器、4 个并发读取，超出或读失败时保留盘点，缺测容器没有利用率字段。CPU 换算为毫核，内存使用量扣除失活文件页。Docker Engine 可见的 CPU 和内存配置单独标在 Engine 节点上。 [Docker 容器指标](https://docs.docker.com/engine/containers/runmetrics/)
- Kubernetes／k3s 的私有读取 profile 使用 `node_metrics: true`。命名空间权限保持不变，额外为采集身份授予 `metrics.k8s.io` 的 `nodes` 列表读取。需要 metrics-server 或兼容的 Metrics API。节点样本附带采样时间和窗口，节点容量使用 Kubernetes allocatable 数据。 [Kubernetes 指标管道](https://kubernetes.io/docs/tasks/debug/debug-cluster/resource-metrics-pipeline/)
- Colima／Lima 在对应读源上增加 `collect_guest_stats: true`，对运行中的 Linux 来宾读两次内核计数，计算 CPU 忙时毫核和内存用量。每个来源最多采样四台运行实例。VM 停止或读失败时保留配置容量，利用率标记缺测。
- Redfish 提供近期完整盘点的物理核心数、内存和原始磁盘容量。需要主机真实用量时，在裸金属 Linux OS 上安装独立连接器，将 `linux_host.name` 与 `linux_host.system_uuid` 写入配置。OS 读取身份必须能访问只读 DMI UUID 文件和 `/proc`。连接器验证 DMI UUID 后才上报主机级 CPU、内存和容量。验收清单的 Redfish 用例与 `resource_kind: "linux-host"` 的连接器用例可使用同一小写 `system_uuid` 核对同一台主机。 [Linux /proc](https://docs.kernel.org/filesystems/proc.html)
- 同一报告中各层容量按用例分别展示，避免把物理机、VM、容器和节点的重叠资源相加。控制台「本地资源」显示采到的用量和采样时间。

## 项目验收

清单必须同时包含至少一个连接器和一个云或机房作用域。下例数值需要替换为目标项目已批准的资产、基础容量和延迟门槛。三云可按实际覆盖范围分别使用 `tencent-cvm`、`alibaba-ecs`、`huawei-ecs`。

```json
{
  "tenant": "example",
  "project": "platform",
  "checks_per_second": 100,
  "duration_seconds": 60,
  "workers": 16,
  "maximum_p95_ms": 250,
  "cases": [
    {"name":"cloud-vm","source":"public-cloud","account":"tencent","region":"ap-guangzhou","provider":"tencent-cvm","minimum_items":10,"minimum_measured":8,"maximum_age_seconds":14400},
    {"name":"datacenter","source":"redfish","account":"dc01","region":"rack-a","provider":"redfish","minimum_items":2,"minimum_cpu_milli":16000,"minimum_memory_bytes":"34359738368","minimum_storage_bytes":"536870912000","maximum_age_seconds":86400},
    {"name":"private-nodes","source":"connector","connector":"dev-k3s","resource_kind":"kubernetes-node","minimum_items":2,"minimum_measured":2,"minimum_cpu_milli":4000,"maximum_age_seconds":120},
    {"name":"compose-usage","source":"connector","connector":"dev-mac","resource_kind":"container","minimum_items":2,"minimum_measured":2,"maximum_age_seconds":120}
  ]
}
```

```sh
cloud-manager verify-hybrid-capacity example platform < approved-hybrid-capacity.json > hybrid-capacity-evidence.json
```

使用项目只读身份。命令先检查每个作用域，再以固定到达速率混合请求，并在结束后逐项复核。跨源 P95 按用例计算，任一用例丢请求、请求失败、超过延迟门槛、证据过期、权限/身份不符或容量不足均以非零状态退出。远端清点限制为每个作用域 8 页、每页 125 条，超出时应缩小批准作用域。可设置 `api_revision` 校验每个响应与指定构建一致。保留批准清单和报告，报告记录清单摘要、测量窗口、覆盖率、各来源各单位的用量、检查前后容量、P95 和失败计数。禁止把七天 CPU 峰值百分比与容器或节点的短窗口毫核读数直接相加。

混合读取报表与现有 [资产与操作写入验收](inventory-and-capacity.md) 配套。目标环境同时运行写入、导出或故障演练时，使用批准的真实账号和资源下限，并记录各命令的重叠运行窗口。控制面节点隔离、备用库提升及旧实例拒绝写入沿用 [本地恢复验收](local-recovery.md)。对本地连接器另外保持站点执行目录，验证中央控制库恢复到旧队列状态、冻结期间拒绝写入、以及重启站点后只读对账。只有目标环境采集和故障演练报告都通过后，才可确认目标环境的容量及高可用指标。

## 20 节点机房与三云联合验收

在同一租户和项目下配置三家云账号、机房观测连接器和私网 k3s 连接器。按[机房交付流程](../operations/k3s-fleet.md)完成 3 台 Server 和 17 台 Agent 的纳管。保留已审批的机房计划、`k3s-fleet plan -plan fleet.json` 输出，以及同一计划登记私网 k3s 时 `k3s-fleet enroll` 返回的 `anchor`。填写 `maximum_site_api_ms` 时使用站点内实际 API 就绪探针的延迟门槛。

在混合验收清单中填写 `api_revision`，并配置以下用例。

| 用例 | 清单要求 |
| --- | --- |
| 机房观测 | 一个独立的 `connector` 用例，`resource_kind` 为 `k3s-fleet`，`minimum_items` 为 20。 |
| 私网 k3s | 一个 `connector` 用例，连接器 ID 与机房计划的 `enrollment.connector` 一致，`resource_kind` 为 `kubernetes-node`，`minimum_items` 和 `minimum_measured` 均为 20。 |
| Redfish | 机房计划中的每个 BMC 账号配置一个 `redfish` 用例。`region` 与计划的 `site` 一致，`minimum_items` 等于该账号在计划中的机器数。 |
| 三云采集 | 同时覆盖 `tencent-cvm`、`alibaba-ecs` 和 `huawei-ecs`。每个作用域的 `minimum_items` 与 `minimum_measured` 相等，返回的每台实例都必须具备完整且新鲜的七天 CPU 证据。 |

用已批准计划和登记结果生成联合验收清单。示例中的站点 API 门槛为 200 毫秒，按现场批准值设置。

```sh
jq --slurpfile planned approved-fleet-output.json --slurpfile enrolled enrollment-output.json \
  --argjson maximum_site_api_ms 200 \
  '.joint_site = {
    fleet_plan: $planned[0].plan,
    fleet_plan_sha256: $planned[0].sha256,
    kubernetes_anchor: $enrolled[0].anchor,
    maximum_site_api_ms: $maximum_site_api_ms
  }' hybrid-capacity.json > approved-hybrid-capacity.json

cloud-manager verify-hybrid-capacity example platform < approved-hybrid-capacity.json > hybrid-capacity-evidence.json
```

工具校验机房快照的计划摘要、Redfish 资产归属代次、BMC 和主机健康、k3s 服务及 Server 的 etcd 状态，再比较机房快照与集群连接器的节点名称和 Node UID 集合。`kubernetes_anchor` 使用登记结果中的连接器专用命名空间 UID。负载开始前固定节点集合，轮询和负载后复核继续使用同一集合。同名节点更换、API 或节点版本偏离计划、数据过期及采集不完整均会使验收失败。报告的 `joint_site` 部分记录计划摘要、节点集合摘要和计划节点数。

将报告与现场故障演练及资产写入验收的证据一起归档。现场演练覆盖实际 API 入口切换、单 Server 故障、站点连接器重连、PDB 阻塞、BMC 装机回执丢失和业务探针恢复。连接器断联报告应包含断联时保留的原快照摘要，以及重连后重新采集的快照摘要。联合读取通过后，可据报告确认已配置范围的采集覆盖、容量与读取延迟。
