# 告警投递失败与重投

部署时应用数据库迁移 `0420_project_alert_delivery_retries`。项目管理员在「运维 → 项目告警 → 告警投递」查看 Webhook 和 SMTP 终态失败。列表可翻页，展示接收端标识、关联告警、事件标识、失败时间、尝试次数、稳定原因代码对应的说明和适用的 HTTP 状态。

修复接收端后，使用「重新投递」并确认事件和接收端。平台保留原事件 ID、原消息及原接收端，重新排入现有发布器。Webhook 的投递标识和 SMTP 的 `Message-ID` 保持一致。重投历史保留原失败证据、入队时间和当前投递状态，项目审计记录发起人。接收端可能在确认丢失后收到重复消息，可继续沿用既有事件身份去重。

已关闭的接收端、已退出通知范围的触发事件和已恢复的告警触发事件无法从网页重投。恢复事件可以在同一接收端的触发事件确认送达后重投。权限和条件在入队事务内再次核对。页面查询只返回诊断字段，接收地址、邮件收件人、消息正文和签名由发布器配置保管。 [PostgreSQL 行锁文档](https://www.postgresql.org/docs/18/explicit-locking.html#LOCKING-ROWS)

API 路径为 `/v1/tenants/{tenant}/projects/{project}/alert-delivery-failures`。GET 支持 `view=failed` 或 `view=history`，以及 `limit` 和 `cursor`。POST `/{sink}/{event}/retry` 传入列表返回的原始 `failed_at`。持续重试同一失败请求会读回原入队结果，后续发生的新失败使用新的时间戳。
