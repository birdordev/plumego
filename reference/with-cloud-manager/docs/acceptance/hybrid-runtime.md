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
