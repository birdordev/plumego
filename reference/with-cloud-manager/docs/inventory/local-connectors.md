# 本地连接器

项目通过连接器接收站点进程主动发送的只读盘点。连接器状态和最后一份完整快照可从云管 API 和 CLI 读取。云管使用数据库时间标记接收时刻，超过 90 秒未收到新上报时显示离线并保留快照。

## 登记与授权

1. 运行 `cloud-manager migrate` 应用 `0376_local_connectors`，再部署新版 API。
2. 为连接器创建专用项目服务账号，角色设为 `viewer`。每个服务账号只绑定一个连接器。使用[项目服务账号和凭据](../governance/access.md)为该主体签发短期 Bearer 凭据。
3. 使用项目管理员身份登记。以下命令使用现有 CLI 的 `CLOUD_MANAGER_API_URL` 和 `CLOUD_MANAGER_API_TOKEN`。远端地址使用 HTTPS。

```sh
cloud-manager local-connectors register TENANT PROJECT <<'JSON'
{"id":"dev-mac","agent":"local-inventory-agent"}
JSON
```

更换短期凭据时可以保持同一服务主体。同样的连接器标识撤销后永久停止接收数据。要替换已撤销的绑定，为新专用主体登记新标识。

## 上报与查询

连接器使用自己的 Bearer 凭据上报。先执行 `get` 读取当前序号，从当前值加一。省略 `resources` 表示心跳，只更新在线状态。空数组表示一次完整的空盘点。完整盘点最多包含 500 项，上报请求体最大 256 KiB。资源使用明确的种类、名称、状态和父资源 ID。父资源必须包含在同一快照内。

```sh
cloud-manager local-connectors publish TENANT PROJECT dev-mac <<'JSON'
{"sequence":1,"resources":[{"id":"colima:dev","kind":"colima-profile","name":"dev","state":"running"}]}
JSON
cloud-manager local-connectors list TENANT PROJECT
cloud-manager local-connectors get TENANT PROJECT dev-mac
```

发送回执丢失时，可重放最后一次相同序号和相同内容的报告。重放沿用原时间戳。跳号、旧序号或相同序号的不同内容返回冲突。上报失败后保留最后一次完整快照，心跳不会更新快照时间。管理员可执行 `local-connectors revoke TENANT PROJECT dev-mac`，撤销与项目审计在同一事务提交。

API 位于 `/v1/tenants/{tenant}/projects/{project}/local-connectors`。通过 `GET` 查询集合和单条记录，`POST` 登记，`DELETE` 撤销，`PUT /{connector}/observation` 上报。API 对外只返回采集后的结构化资产，采集凭据和运行时连接配置放在站点。
