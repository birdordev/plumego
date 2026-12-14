# 钉钉告警投递

执行 `migrate` 应用 `0432_project_alert_dingtalk_delivery`，再升级 API、控制台和事件发布器。在钉钉发布企业内部应用机器人，并为应用开通机器人发送群聊消息权限。将机器人加入目标群，取得应用 AppKey、AppSecret、机器人编码和群会话 OpenConversationId。 [群机器人发送接口](https://s.apifox.cn/apidoc/docs-site/467052/api-140274320)

```json
{
  "id": "ops-dingtalk",
  "tenant": "example",
  "project": "ops",
  "include_alerts": true,
  "alert_group": "on-call",
  "dingtalk": {
    "app_key": "<企业内部应用 AppKey>",
    "app_secret": "<企业内部应用 AppSecret>",
    "robot_code": "<机器人编码>",
    "open_conversation_id": "<目标群会话 OpenConversationId>"
  }
}
```

将配置放入仅发布进程可读的事件配置数组。执行 `event-register ops-dingtalk`，再由 `event-publisher live` 发送告警和恢复通知。轮换 AppSecret 后重启发布器即可继续使用原接收端 ID。更换应用、机器人或会话时登记新 ID，使用旧配置停用旧接收端。

钉钉应用令牌按接收端在发布器内存中缓存。明确拒绝令牌时刷新并补发一次。请求成功且返回消息处理标识时才结算为送达。限流使用现有队列退避，失败台账不保存 AppSecret、访问令牌和原始响应。遇到网络中断或确认丢失时，重投沿用原事件 ID，钉钉群里可能出现重复通知。 [企业内部应用令牌接口](https://dingtalk.apifox.cn/api-139698997)
