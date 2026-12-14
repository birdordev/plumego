# 腾讯云短信告警

运行 `migrate` 应用 `0455_project_alert_tencent_sms`，升级 API、控制台及事件发布器。在腾讯云短信开通应用，准备已审核的告警触发和恢复模板。两个通知类模板均使用一个接收六位告警编号的变量。短信管理员提供应用 ID、地域、接收手机号和审核通过的签名。中国大陆手机号必须填写签名内容。 [腾讯云 SendSms](https://cloud.tencent.com/document/api/382/55981)

```json
{
  "id": "ops-sms",
  "tenant": "example",
  "project": "ops",
  "include_alerts": true,
  "alert_group": "on-call",
  "tencent_sms": {
    "secret_id": "<授权凭据 ID>",
    "secret_key": "<授权凭据密钥>",
    "region": "ap-guangzhou",
    "sdk_app_id": "1400000000",
    "sign_name": "<已审核签名>",
    "phone_number": "+12025550123",
    "opened_template_id": "101",
    "resolved_template_id": "102"
  }
}
```

将配置放入仅事件发布器可读的事件配置数组，使用授权范围仅覆盖目标短信应用与发送操作的凭据。使用短期凭据时同时提供 `security_token`。执行 `event-register ops-sms`，由 `event-publisher live` 投递。每个接收端绑定一个 E.164 手机号。更换手机号、应用、签名、地域或模板时登记新 ID，再停用旧接收端。轮换凭据时可继续使用原 ID。 [腾讯云 TC3 签名](https://cloud.tencent.com/document/api/1207/47565)

短信只包含已审核的模板文本和告警 ID 末六位，触发与恢复共享同一编号。在项目告警页输入该编号可查询匹配的告警。腾讯云回传完整事件 ID，并返回与请求手机号一致的受理记录后，发布器结算为已受理。手机实际收件由腾讯云运营商回执确认。

明确的请求频率限制使用现有队列退避。发送后连接中断、回执不匹配或发布器在结算之前退出时，状态按待核验处理，平台会阻止同一条短信重新派发。使用投递失败详情中的事件 ID 和失败时间，在腾讯云核查处理结果。手机号、密钥、令牌及供应商原始响应保留在发布侧，不进入项目投递失败或重投历史。
