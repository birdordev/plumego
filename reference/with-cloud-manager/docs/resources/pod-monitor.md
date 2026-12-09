# Pod 监控

监控依项目授权，将一个 Kubernetes 集群锚点和一个命名空间绑定到指定本地连接器。集群使用已验证的身份命名空间 UID。Pod 用对象 UID 标识，同名重建会形成新的对象。接口使用现有项目会话或服务令牌。

项目管理者使用 `POST /v1/tenants/{tenant}/projects/{project}/pod-monitor/scopes` 登记范围。请求字段为 `cluster`、`namespace`、`site` 和 `connector`，其中 `cluster` 为身份命名空间 UID，`connector` 为已登记的连接器 ID。

查看者可用 `GET .../pod-monitor/scopes` 获取范围。命名空间下的 `/pods` 返回最新完整清单，支持按状态、节点和名称分页查询，`/pods/{uid}` 返回详情。返回的 Pod 数据只包含经过选择的状态、资源声明和归属字段。

连接器按代次分批上报。中央在完整基线提交前继续提供上次成功读数，丢失响应时可重放最近一批。连接器撤销后平台停止接受其上报。

## 启用私网采集

在现有连接器的私有 Kubernetes 站点配置中增加 `"pod_monitor": true`。先为对应的集群 UID 和命名空间绑定连接器，再启动 `local-connectors watch`。站点只读 ServiceAccount 在这些命名空间需要 `pods` 的 `get`、`list` 和 `watch` 权限。能直连 Kubernetes API 的云端或机房主机也可以从该路径接入。

连接器以独立循环观察 Pod。每个命名空间最多 10,000 个 Pod，连接器最多观察 32 个命名空间。基线采用分页和有界上报；增量只有在中央游标与预期相同才写入。游标过期后重新列举，旧的完整代次在新清单提交前仍然可读。中央不会把断线或读取失败解释为 Pod 已删除。

## 控制台与使用量

在「资源 → Pod 监控」选择已纳管的集群和命名空间。页面显示状态分布、就绪率、代表性 CPU 和内存用量及其覆盖率。点击 Pod 可查看容器重启、上次退出及 requests／limits。范围、筛选和时间窗口保存在控制台链接中。

在站点 profile 增加 `"pod_metrics": true` 后，授权同一 ServiceAccount 访问目标命名空间的 `metrics.k8s.io` 下 `pods` 列表。连接器约每 30 秒尝试采样。中央使用 Pod 真实创建时间和采样窗口关联 UID，丢弃可能属于旧同名 Pod 的样本。未配置 Metrics API 时继续显示状态。用量超过三分钟后从当前指标卡排除。默认保存最多七天的命名空间分钟汇总，支持 15 分钟、1 小时、24 小时和 7 天窗口。
