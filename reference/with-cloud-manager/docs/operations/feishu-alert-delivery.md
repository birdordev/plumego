# 飞书告警投递

执行 `migrate` 应用 `0431_project_alert_feishu_delivery`，再升级 API、控制台和事件发布器。先在项目中配置接收组，再创建飞书群自定义机器人，并从 Webhook 地址的最后一段取得 `key`。开启签名校验后，将签名密钥写入发布器的私有事件配置。 [飞书自定义机器人指南](https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot?lang=zh-CN)

```json
{
  "id": "ops-feishu",
  "tenant": "example",
  "project": "ops",
  "include_alerts": true,
  "alert_group": "on-call",
  "feishu": {
    "key": "<飞书群自定义机器人 Webhook 的最后一段>",
    "signing_secret": "<开启签名校验后显示的密钥>"
  }
}
```

将该对象加入事件配置数组，执行 `event-register ops-feishu`，再由 `event-publisher live` 投递。机器人使用关键词或 IP 白名单验证时，可省略签名密钥。关键词可使用消息固定前缀 `[Cloud Manager]`。只轮换签名密钥时使用同一接收端 ID 并重启发布器。更换机器人时登记新的接收端 ID，使用旧配置停用旧接收端。

只有 HTTP 2xx 且业务字段 `code` 为零时才记为成功。限流码 `11232` 会延迟至少一分钟再尝试，沿用发布器重试上限。失败台账可按现有流程查询与重投，重投沿用原事件 ID，签名时间戳按发送时间生成。机器人密钥、签名及原始响应留在发送路径内。 [飞书接口返回字段与限流说明](https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot?lang=zh-CN)
