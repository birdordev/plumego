# 告警投递失败与重投

部署时应用数据库迁移 `0420_project_alert_delivery_retries`。项目管理员在「运维 → 项目告警 → 告警投递」查看终态失败和重投历史。列表可翻页，展示接收端标识、关联告警、事件标识、失败时间、尝试次数、稳定原因代码对应的说明和适用的 HTTP 状态。

两种列表均可按告警详情中的六位编号和接收端标识组合筛选。告警编号可能对应同项目内的多条告警，接收端标识须完整匹配。从已按编号筛选的项目告警列表打开投递面板时，会带入该编号。

修复接收端后，使用「重新投递」并确认事件和接收端。平台保留原事件 ID、原消息及原接收端，重新排入现有发布器。Webhook 的投递标识和 SMTP 的 `Message-ID` 保持一致。重投历史保留原失败证据、入队时间和当前投递状态，项目审计记录发起人。接收端可能在确认丢失后收到重复消息，可继续沿用既有事件身份去重。

已关闭的接收端、已退出通知范围的触发事件和已恢复的告警触发事件无法从网页重投。恢复事件可以在同一接收端的触发事件确认送达后重投。权限和条件在入队事务内再次核对。页面查询只返回诊断字段，接收地址、邮件收件人、消息正文和签名由发布器配置保管。 [PostgreSQL 行锁文档](https://www.postgresql.org/docs/18/explicit-locking.html#LOCKING-ROWS)

API 路径为 `/v1/tenants/{tenant}/projects/{project}/alert-delivery-failures`。GET 支持 `view=failed` 或 `view=history`，以及 `limit`、`cursor`、`ref` 和 `sink`。翻页须沿用同一视图和筛选条件。POST `/{sink}/{event}/retry` 传入列表返回的原始 `failed_at`。持续重试同一失败请求会读回原入队结果，后续发生的新失败使用新的时间戳。

## 工作负载告警通知

SMTP、企业微信、钉钉和飞书对 Docker、Podman、containerd 容器及 Kubernetes Pod 的持续异常附加固定排查提示。容器采集源告警区分上报逾期与引擎不可用，Pod 采集源告警提示检查上报和命名空间权限。提示沿用通知渠道的英文格式，省略原始日志、对象路径和未识别的状态文本。

- `aligned` 表示最新观测已不再报告该对象异常。对象可能已被替换或移除，可结合容器或 Pod 事件核对。对于采集源，此状态表示已恢复上报。
- `monitoring_ended` 表示监控结束，通知会明确说明尚未证实业务恢复。
- 需要同时收到 Podman 容器异常及采集失联消息时，在接收组中选择 `podman_container_unhealthy` 和 `container_source_unhealthy`。后者覆盖项目中各运行时的容器来源。

签名 Webhook 保留既有结构化事件。可用事件的 `alert_id` 关联同一告警，用 `id` 与 SMTP 的 Message-ID 中 @ 之前的部分核对同一事件。开启与结案各自拥有独立事件 ID。
