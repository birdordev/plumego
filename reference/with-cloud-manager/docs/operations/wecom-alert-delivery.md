# 企业微信告警投递

执行 `migrate` 应用 `0430_project_alert_chat_delivery`，再升级 API、控制台和事件发布器。先在项目中配置告警接收组，再把群机器人的 Webhook 中 `key` 参数放入仅发布进程可读的私有事件配置。 [企业微信群机器人配置](https://cloud.tencent.cn/document/product/1759/128391)

```json
{
  "id": "ops-wecom",
  "tenant": "example",
  "project": "ops",
  "include_alerts": true,
  "alert_group": "on-call",
  "wecom": {
    "key": "<从企业微信群机器人 Webhook 的 key 参数取得>"
  }
}
```

将该对象加入事件配置数组，执行 `event-register ops-wecom`，然后由 `event-publisher live` 投递。省略通用 Webhook 的 `endpoint`、`secret` 以及 SMTP 配置。消息包含告警类型、项目、规则、告警 ID、投递 ID 和时间。轮换群机器人时以新的接收端 ID 登记新密钥，使用旧配置停用旧接收端，再核对旧端积压。

返回 HTTP 2xx 且业务码为零时记为送达。业务限流码 `45009` 延迟至少一分钟后再尝试，沿用事件发布器的重试上限。无有效业务码或业务拒绝时，可在项目的告警投递失败台账查看渠道、状态与是否允许重投。台账与审计记录不保存群机器人密钥和原始响应。 [腾讯云企业微信 Webhook 文档](https://docs.cloudbase.net/recipes/connect-wecom-webhook-cloud-function)
