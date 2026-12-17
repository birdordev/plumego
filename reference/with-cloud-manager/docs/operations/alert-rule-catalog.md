# 项目告警规则工作台

项目管理员在「运维 → 告警 → 告警规则」可查看未撤销连接器下的站点流量规则来源。按连接器 ID 筛选，表格显示站点、最后采集时间、已配置和启用的规则数。每页最多 40 个来源。

选择站点后，可设置 4xx 比例、5xx 比例和慢请求比例。每条规则可独立设置启用状态、阈值、统计窗口与最少样本数。工作台与站点流量页使用同一个阈值编辑器、API 和审计记录。并发更新遇到版本冲突时，先重新读取规则，再提交变更。

预算告警区提供项目预算和云账号预算入口。预算按其原有账期、币种、成本口径和账号维度生效。

如需自动化发现可编辑的站点，使用 `GET /v1/tenants/:tenant/projects/:project/alert-rule-sources/website-traffic`。接口可接收单个 `connector` 和上一页响应中的 `next` 值作为 `after` 参数。编辑操作继续使用连接器内的站点流量规则接口。

## Linux 主机阈值

升级前运行 `migrate` 应用 `0433_local_host_threshold_alerts`。在项目告警工作台的「告警规则 → Linux 主机阈值」中选择已通过 Linux 连接器上报的主机。表格显示已启用规则数和最后采样时间。项目管理员编辑规则，项目成员可读取已知连接器的规则和告警。

每台连接器可配置三项规则。CPU 以毫核计量，内存以 MiB 计量，文件系统以配置采集项中的最高占用率计量，9000 基点等于 90%。窗口范围为 2–15 个已完成的分钟桶。窗口内每个有效采样都达到或超过阈值才触发，全部低于阈值才恢复。重复采样、缺样、过期样本和混合窗口保留当前告警状态。禁用规则、撤销连接器或采集到新的主机身份时，原告警以监控结束关闭。重新绑定须显式保存规则。

使用 `GET /v1/tenants/:tenant/projects/:project/alert-rule-sources/linux-hosts` 枚举当前项目主机，可用上一页的 `next` 作为 `after`。使用 `GET /v1/tenants/:tenant/projects/:project/local-connectors/:connector/host-threshold-rules` 读取阈值。对同一路径追加 `/:metric` 并发起 PUT，正文提供 `resource`、`after`、`enabled`、`window_minutes` 和 `threshold`。创建时版本为 0。资源身份或版本已变化时返回 409，重新读取可获得最新状态。可在接收组中按 `linux_host_threshold` 匹配，并在连接器诊断时间线查看告警开闭。

### Linux 主机扩展指标

应用迁移 `0452_local_host_detail_threshold_alerts` 和 `0462_local_host_io_threshold_alerts`，升级 API、告警控制器和控制台。在同一个 Linux 主机规则编辑区可配置以下监测项。

| 指标 | 采样值与单位 |
| --- | --- |
| `disk_io_bps` | 每块已配置磁盘的读写字节速率相加，取最高的单盘值，单位为字节/秒 |
| `disk_busy_bp` | 在已配置磁盘中取最高的 I/O 忙碌占比，9000 基点等于 90% |
| `network_drops_ps` | 每张已配置网卡的收发丢包速率相加，取最高的单网卡值，单位为包/秒 |
| `network_errors_ps` | 每张已配置网卡的收发错误速率相加，取最高的单网卡值，单位为次/秒 |
| `inode_bp` | 在已配置且提供 inode 总数的文件系统中，取最高占用率，9000 基点等于 90% |
| `swap_bp` | Swap 已用量占总量的比例，9000 基点等于 90% |

扩展指标沿用连续分钟窗口和主机身份绑定。该分钟没有可用目标，或配置中的目标读取失败时，视为缺样。inode 总数为零的挂载点不参与统计。未启用 Swap 时没有可用占用率。缺样和混合窗口保留已有告警，停用规则、撤销连接器或上报替换主机时关闭监控。

启用磁盘忙碌占比和网卡错误速率规则前，先升级采集端以取得对应样本。旧样本缺少这些读数时按缺样处理。项目接收组通过现有 `linux_host_detail_threshold` 规则订阅两项告警及恢复事件，事件的来源状态字段记录触发指标。

原规则列表继续返回基础三项。扩展规则从 `/host-threshold-rules/details` 读取，写入沿用 `PUT /host-threshold-rules/:metric`。主机目录中的 `detail_configured`、`detail_enabled` 单独报告扩展规则数量。接收组可按 `linux_host_detail_threshold` 设置投递，告警详情可打开对应连接器及其诊断时间线。扩展评估由新版控制器负责，旧版控制器仍处理原有规则。

### Linux 服务自动重启

应用迁移 `0478_local_host_service_restart_alerts`，升级 API、控制台和告警控制器。采集端需支持 [systemd 自动重启计数](../inventory/local-connectors.md#采集来宾和裸金属-linux-用量)。在同一主机的扩展规则中设置「服务自动重启增量」，使用 2–15 分钟窗口及单个服务的次数阈值。规则使用独立的窗口起点样本和随后各分钟的样本。

任何一个服务在完整窗口内计数持续不减且增量达到阈值时，按主机打开一条告警。只有所有已观测目标都具备完整证据且增量均低于阈值时才恢复。旧样本、漏采、样本重传或服务计数回落均可能使证据不完整，保留未能验证恢复的告警。停用规则、撤销连接器或更换主机会关闭监控。告警和恢复事件沿用 `linux_host_detail_threshold` 接收组，来源指标为 `service_restart_increase`。

应用 `0479_local_host_service_restart_evidence` 后，新告警详情显示触发窗口的起止时间、阈值、达到阈值的服务及窗口两端计数。证据在首次打开告警时保存，规则编辑、样本到期与告警恢复后仍可查。详情 API 的可选字段为 `service_restart_evidence`。升级前由旧版控制器打开的告警没有这份证据。

点击详情里的服务名可打开原主机的一小时重启趋势。图表按首次触发时间固定，包含触发窗口及其后 15 分钟的可用样本。同一连接器改为上报其他主机后，链接仍查询原主机。历史样本保留七天，过期后仍可从告警详情读取已保存的触发证据。趋势 API 为 `host-metric-history?metric=service_restarts&window=1h&resource=…&entity=…&until=…`。`until` 为精确到分钟的 RFC 3339 排他右边界。

### Linux 主机压力指标

运行 `migrate` 应用 `0456_local_host_pressure_threshold_alerts`，再升级 API、告警控制器和控制台。在同一主机的「Linux 主机压力阈值」中选择资源、阻塞类型和内核统计窗口。CPU 支持至少一个任务受阻，内存和 I/O 还支持所有非空闲任务同时受阻。内核统计窗口可选 10、60 或 300 秒。独立的 2–15 分钟告警窗口要求每个已完成分钟均有有效采样，达到阈值触发，全部低于阈值恢复。缺测保留当前告警状态。阈值使用基点，例如 1000 对应 10%。[主机采样说明](../inventory/local-connectors.md#采集来宾和裸金属-linux-用量)

使用 `GET /host-threshold-rules/pressure` 读取已配置规则，沿用 `PUT /host-threshold-rules/:metric` 修改。例如 `pressure_cpu_some_10s`、`pressure_memory_full_60s` 和 `pressure_io_full_300s`。主机目录通过 `pressure_configured` 和 `pressure_enabled` 返回独立计数。通知接收组可选择 `linux_host_pressure_threshold`。告警可从连接器诊断时间线回查，停用规则、替换主机或撤销连接器时以监控结束关闭。

## 连接器失联与主机采样中断

升级前运行 `migrate` 应用 `0434_local_monitor_freshness_alerts`。项目告警列表可按两类规则筛选，详情可进入对应连接器，时间线保留打开和关闭记录。通知接收组、维护窗口和单条告警静默沿用项目配置。

- `local_connector_offline` 在已建立心跳的本地连接器超过 90 秒未上报时触发。收到下一次心跳后恢复。等待首次连接的记录保持待接入状态。
- `linux_host_sampling_stale` 在连接器心跳正常、已采集过 Linux 样本且最后一个样本超过 5 分钟时触发。恢复心跳后仍需新样本才能恢复采样告警。连接器失联期间保留已有采样告警，暂停创建新的采样告警。完整快照已移除 Linux 主机时，采样告警以监控结束关闭。
- 撤销连接器时，仍打开的两类告警均以监控结束关闭。一次持续失联或采样中断只会产生一条打开记录和一次关闭记录。

## Pod 和容器采集源告警

运行 `migrate` 应用 `0435_workload_source_alerts`。项目告警详情可进入对应的命名空间或容器引擎，连接器诊断时间线记录打开和关闭，投递沿用项目接收组和维护窗口。

- `kubernetes_pod_source_stale` 按集群和命名空间评估。在现有 Pod 采集源超过 3 分钟无新鲜状态快照或增量上报时触发。成功上报空清单也会刷新状态。
- `container_source_unhealthy` 按连接器和引擎评估。Docker 兼容采集源和 Colima/containerd 超过 90 秒未上报，或连续 90 秒报告引擎不可用时触发。触发时记录上报超时或引擎不可用，同一次中断只产生一条打开记录。
- 连接器失联时暂停打开下游采集告警，已打开的记录保留。采集恢复后关闭。撤销连接器或移除采集源后以监控结束关闭。

### Pod 命名空间数量阈值

应用迁移 `0453_pod_namespace_threshold_alerts`，升级 API、告警控制器和控制台。在「运维 → 告警 → 告警规则 → Pod 命名空间阈值」选择已绑定的命名空间。管理员可为异常 Pod 和长时间 Pending 的 Pod 分别设置启用状态、最少数量（1–10,000）和持续时间（1–60 分钟）。可同时使用已有的逐 Pod 异常告警。

达到阈值的每个 Pod 必须在相同状态下持续至最近一次成功观测。未发布完的快照不参与评估。超过 3 分钟的采集间隔会重新计算观察时长，采集过期期间保留已打开的告警。恢复时要求最新快照中的相关 Pod 数量低于阈值，状态未知的 Pod 会计入可能受影响数量。规则停用、连接器撤销或命名空间监控移除会以监控结束关闭告警。每个命名空间及状态同一时间最多有一条打开的告警。

使用 `GET /v1/tenants/:tenant/projects/:project/pod-monitor/clusters/:cluster/namespaces/:namespace/threshold-rules` 读取规则。向同一路径追加 `/unhealthy` 或 `/pending` 发起 PUT，正文提供 `after`、`enabled`、`minimum_pods` 和 `duration_minutes`。创建时版本为 0，版本冲突时重新读取。通知接收组可筛选 `kubernetes_pod_namespace_threshold`。告警详情可打开对应命名空间和状态筛选，连接器诊断时间线保留告警开闭。

### 容器引擎和 Compose 项目阈值

应用迁移 `0454_container_group_threshold_alerts`，升级 API、告警控制器和控制台。在「运维 → 告警 → 告警规则 → 容器分组阈值」选择已登记的 Docker 兼容引擎或 Colima/containerd 命名空间，再选择整台引擎、独立容器或一个精确的 Compose 项目名。管理员可以保存、停用或删除规则。每个引擎可保存最多 130 个范围，数量阈值为 1–128，持续时间为 1–60 分钟。Podman 通过 Docker 兼容采集入口使用同一规则。

计数使用最后一次成功采集。容器须持续异常至该次观测时刻才计入触发条件。失联或引擎不可用时保留已有告警，重新采集后从新的异常起始时间累计。最新快照的异常容器及状态未知容器总数低于阈值时恢复。一个范围同一时间最多有一条打开的告警。停用、删除规则或撤销连接器会以监控结束关闭。

使用 `GET /v1/tenants/:tenant/projects/:project/local-connectors/:connector/container-monitor/:engine/threshold-rules` 读取规则和已观察到的 Compose 项目。追加 `/:group` 后可 PUT 或 DELETE。整台引擎使用 `_all`，独立容器使用 `_standalone`，Compose 使用原项目名。PUT 正文包含 `enabled`、`minimum_containers`、`duration_minutes`。创建须提供 `If-Match: "0"`，更新和删除须提供查询返回的带引号版本。删除后重建会获得新版本。通知接收组可筛选 `container_group_threshold`，告警详情会定位到相应监控范围。

## 站点访问日志采集源告警

运行 `migrate` 应用 `0436_website_traffic_source_health`。启用现有 Nginx 或 Caddy 日志采集配置后，新版连接器会每 30 秒上报读取状态，状态变化也会及时上报。日志没有新增访问时仍可显示采集正常。流量统计与采集健康分别显示各自的时间。

`website_traffic_source_unhealthy` 在站点持续 90 秒报告日志不可读，或超过 2 分钟没有健康上报时触发。接收组可按规则选择投递。收到成功读取的上报后关闭。连接器失联期间暂停打开该站点的采集告警，撤销连接器或移除其采集源记录后以监控结束关闭。尚未发出新版健康上报的既有站点显示等待状态。

`local_repository_unhealthy` 检查备份仓库的配额、保护基线和检查结果新鲜度。按连接器、计划、异常原因独立告警。见[备份仓库异常通知](snapshot-reclaim.md#备份仓库异常通知)。

`local_protection_schedule_unhealthy` 根据新鲜的连接器观测，在定时备份的本地采集失败、站外复制失败或错过计划时段 15 分钟时触发。每个连接器及计划只保留一条活动告警，接收组可按此规则订阅。为连接器配置计划文件和启用时间后，首份回执前也能检测逾期。恢复回执须晚于已记录的失败。只核对远端清单的回执可结案单纯逾期，已记录执行失败时须等待完整载荷校验。旧回执缺少校验范围时仍按原有时序条件判定。若曾错过计划时段，还须证明该时段或之后的执行已经成功。结案会保留成功回执的时段和完成时间，用于过滤迟到的旧故障。连接器掉线或观测过期时保留已有告警，撤销连接器或确认配置已移除时以监控结束结案。 [备份计划配置](remote-snapshot-catalog.md#在控制台查看备份计划)

先应用迁移 `0480_local_protection_quota_alerts`，再升级 API、告警控制器、通知发布器和控制台。备份采集失败且回执包含配额原因时，新告警及签名 Webhook 的 `source_status` 为 `snapshot_count`（快照数量上限）或 `snapshot_bytes`（仓库剩余配额不足或单份快照过大）。旧回执与其他采集错误仍为 `capture_failed`。已错过计划时段时优先显示 `overdue`。同一告警在恢复前保持首次触发原因，不因后续失败重复投递。最新尝试请查看[备份计划](remote-snapshot-catalog.md#在控制台查看备份计划)。

连接器使用 `PUT /v1/tenants/:tenant/projects/:project/local-connectors/:connector/website-traffic/:site/health` 上报 `at`、`format` 和 `readable`。接口仅接受绑定服务身份。相同时间和状态可重试，时间更早或同一时间的不同状态返回 409。项目告警详情可进入对应站点的流量面板。

## 站点流量历史

运行 `migrate` 应用 `0437_website_traffic_daily`。迁移会从库里仍保留的分钟记录回填，因此可以补齐迁移前仍有明细的日期。回填期间数据库会暂时阻止对分钟表写入，数据量大的环境在低流量时段执行迁移。

原有 1 小时、24 小时和 7 天窗口继续读取分钟明细。新增的近 30 天和近 90 天窗口按 UTC 日汇总，含当日已经采集的流量。计数、字节数、状态码分类及分位数直方图均随游标在同一事务更新，重复提交同一个已确认批次不会累加。没有流量记录的日期保留为空白。分钟明细到期后，日统计仍保留在 90 天窗口内，由项目告警控制器分批清理到期日统计。

## 恢复目标

`local_recovery_overdue` 在恢复操作超过 RTO 截止时间，或原生项目隔离恢复超过授权后的回执等待期限，且仍等待读回时触发。同一目标的所有逾期操作都退出等待后才结案。结案不等于达标。见[恢复逾期通知](recovery-ledger.md#恢复逾期通知)。

`local_recovery_objectives_unhealthy` 在已授权写入的恢复操作超出 RPO 或 RTO（`missed`）或结束后缺少实测（`unmeasured`）时触发。对象编号由连接器、恢复类型和计划目标名组成。告警详情可跳转到[站点恢复台账](recovery-ledger.md#恢复目标告警)。首次启用会评估已有终态记录。
