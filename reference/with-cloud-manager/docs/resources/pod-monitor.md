# Pod 监控

监控依项目授权，将一个 Kubernetes 集群锚点和一个命名空间绑定到指定本地连接器。集群使用已验证的身份命名空间 UID。Pod 用对象 UID 标识，同名重建会形成新的对象。接口使用现有项目会话或服务令牌。

项目管理者使用 `POST /v1/tenants/{tenant}/projects/{project}/pod-monitor/scopes` 登记范围。请求字段为 `cluster`、`namespace`、`site` 和 `connector`，其中 `cluster` 为身份命名空间 UID，`connector` 为已登记的连接器 ID。

查看者可用 `GET .../pod-monitor/scopes` 获取范围。命名空间下的 `/pods` 返回最新完整清单，支持按状态、节点和名称分页查询，`/pods/{uid}` 返回详情。返回的 Pod 数据只包含经过选择的状态、资源声明和归属字段。

连接器按代次分批上报。中央在完整基线提交前继续提供上次成功读数，丢失响应时可重放最近一批。连接器撤销后平台停止接受其上报。
