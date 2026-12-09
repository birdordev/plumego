# Pod 监控

监控依项目授权，将一个 Kubernetes 集群锚点和一个命名空间绑定到指定本地连接器。集群使用已验证的身份命名空间 UID。Pod 用对象 UID 标识，同名重建会形成新的对象。接口使用现有项目会话或服务令牌。

项目管理者在「资源 → Pod 监控 → 登记监控范围」登记范围，也可以调用 `POST /v1/tenants/{tenant}/projects/{project}/pod-monitor/scopes`。请求字段为 `cluster`、`namespace`、`site` 和 `connector`，其中 `cluster` 为身份命名空间 UID，`connector` 为已登记的连接器 ID。

查看者可用 `GET .../pod-monitor/scopes` 获取范围，或附带 `connector` 查看该连接器登记的范围。命名空间下的 `/pods` 返回最新完整清单，支持按状态、节点、名称、Pod UID 和直接控制器 UID 查询，排序可选 UID、名称或状态。下一页传回接口返回的 `next` 作为 `after`，基线切换使旧游标失效时可回到首页。`/pods/{uid}` 返回经过选择的状态、资源声明和归属字段。

连接器按代次分批上报。中央在完整基线提交前继续提供上次成功读数，丢失响应时可重放最近一批。连接器撤销后平台停止接受其上报。

## 启用私网采集

在现有连接器的私有 Kubernetes 站点配置中增加 `"pod_monitor": true`。先为对应的集群 UID 和命名空间绑定连接器，再启动 `local-connectors watch`。站点只读 ServiceAccount 在这些命名空间需要 `pods` 的 `get`、`list` 和 `watch` 权限。能直连 Kubernetes API 的云端或机房主机也可以从该路径接入。

连接器以独立循环观察 Pod。每个命名空间最多 10,000 个 Pod，连接器最多观察 32 个命名空间。基线采用分页和有界上报；增量只有在中央游标与预期相同才写入。游标过期后重新列举，旧的完整代次在新清单提交前仍然可读。中央不会把断线或读取失败解释为 Pod 已删除。

## 控制台与使用量

在「资源 → Pod 监控」选择已纳管的集群和命名空间，也可以从连接器快照或已纳管站点的工作负载进入。页面显示状态分布、就绪率、CPU 和内存用量及其覆盖率。点击 Pod 可查看容器重启、上次退出及 requests／limits。由连接器发布的 Pod 可读取关联的发布或回滚回执。范围、筛选和时间窗口保存在控制台链接中。

在站点 profile 增加 `"pod_metrics": true` 后，授权同一 ServiceAccount 访问目标命名空间的 `metrics.k8s.io` 下 `pods` 列表。连接器约每 30 秒尝试采样。中央使用 Pod 真实创建时间和采样窗口关联 UID，丢弃可能属于旧同名 Pod 的样本。未配置 Metrics API 时继续显示状态。用量超过三分钟后从当前指标卡排除。默认保存最多七天的命名空间分钟汇总，支持 15 分钟、1 小时、24 小时和 7 天窗口。

## 诊断

站点可为同一监控范围配置 `"pod_events": true` 和 `"pod_logs": true`。事件读取需要在批准命名空间拥有 `events` 列表权限。事件按 Pod UID 归档七天，工作台显示规范化原因、发生时间、次数及已知的发布操作标识。

日志读取额外需要目标命名空间的 `pods/log` 只读权限。只有项目管理员可发起诊断任务，并由发起者读取五分钟内的结果。连接器拉取的任务限定到指定 Pod UID、一个容器及当前或上一个实例。站点从最近日志提取时间、级别和有限的诊断代码，原始消息留在集群。申请和提交回执写入项目审计。

## 项目告警

Pod 持续异常两分钟后，告警控制器按集群、命名空间和 Pod UID 创建一条活动告警，沿用项目告警的确认、审计和通知渠道。范围数据超过三分钟未更新时，已打开的告警保持原状态。新鲜的快照确认 Pod 恢复或移除后结案，撤销连接器则记录为监控结束。告警详情可以跳到对应命名空间并以 UID 筛选。

## 接入 Prometheus 历史数据

在 API 进程设置 `CLOUD_MANAGER_POD_HISTORY_PROFILE`，指向权限 `0600` 的 JSON。使用 HTTPS 和专用 CA。填写管理网 CIDR，绑定真实项目、集群锚点和命名空间。源集群标签与命名空间的组合只能归一个批准范围。私网站点可使用现有时序数据出口，将站点指标向批准的时序平台发送。

```json
{
  "endpoint": "https://metrics.example.com",
  "ca_pem": "<approved CA>",
  "allowed_endpoint_cidrs": ["10.0.40.0/24"],
  "bindings": [
    {"tenant":"example","project":"platform","cluster":"<anchor uid>","namespace":"app","source_cluster":"dev-k3s"}
  ]
}
```

时序平台提供以下预聚合序列，标签包含 `cluster`、`namespace` 和 `pod_uid`。采集侧应先去除重复抓取目标并根据当前 Pod UID 关联标准指标。固定查询只访问批准范围并限额。图表缺测时断线。

| 序列 | 单位与来源 |
| --- | --- |
| `cmp:pod_cpu_milli` | 均值毫核。容器 CPU 累积秒数先取速率再求和并乘 1000 |
| `cmp:pod_memory_bytes` | 内存工作集字节。按 Pod 内有效容器合计 |
| `cmp:pod_receive_bytes_per_second`、`cmp:pod_transmit_bytes_per_second` | Pod 网络实际接收和发送的字节速率。只上报能可靠归因的 Pod 接口，并标记 `network_scope="pod"` |
| `cmp:pod_throttled_period_ratio` | CPU 限流周期比例，范围 0 至 1 |

现有 Metrics API 周期汇总继续支持命名空间 CPU、内存趋势。连接 Prometheus 后，命名空间可查看网络和限流，Pod 详情可查看该 UID 的历史曲线。每次请求最多 241 个点，单次远程查询最多三秒，并分别限制单租户与总并发。 [Prometheus 区间查询](https://prometheus.io/docs/prometheus/latest/querying/api/#range-queries)
