# 三云托管数据库改名发布验收

验收覆盖腾讯云 MySQL、PostgreSQL 和 SQL Server，阿里云 RDS，以及华为云 RDS。`provider_api_version` 分别使用 `2017-03-20`、`2017-03-12`、`2018-03-28`、`2014-08-15` 和 `v3`。放量范围按厂商、账号、地域与动作核对，策略中的 `database_rename.product` 按实例所属产品填写。 [改名操作及厂商接口](../resources/object-storage-and-databases.md#托管数据库实例改名)

## 采集厂商只读证据

在已批准的沙箱实例上完成改名及独立审批，等待 `database_name_observed` 结案。在下一次改名进入队列前，使用候选提交的干净构建采证。设置 `CLOUD_MANAGER_DATABASE_URL` 或 `CLOUD_MANAGER_DATABASE_URL_FILE` 指向 PostgreSQL 主库，使用有权读取账本的数据库身份。`CLOUD_MANAGER_API_TOKEN` 使用目标项目管理员令牌。`CLOUD_MANAGER_CONTROLLER_PROFILES` 指向私有配置映射，配置与映射文件权限为 `0600` 或更严格。配置须声明与账本一致的 `credential_revision`，厂商凭据只需查询目标实例和核验账号身份。

```sh
cloud-manager verify-database-rename TENANT PROJECT OPERATION_ID > database-rename-readback.json
```

采证逐次复核项目管理员授权、账号凭据代次和实例归属，以及成功操作的审批与唯一派发。厂商读取核对同一地域、实例 ID、产品、当前显示名和可操作状态。待执行或已派发的后续改名会使旧操作无法再采证。采证期间撤权或换绑时不生成报告。厂商回执存在时，只在采证报告记录其 SHA-256 摘要。

## 在发布策略中绑定改名意图

成功用例要求启用 `require_api_revision` 与 `require_worker_revision`，在 `target` 固定实例与 `database-instance` 类型。以下是阿里云 RDS 用例。

```json
{
  "name": "rds-rename",
  "provider": "alibaba-ecs",
  "account": "rds-sandbox",
  "region": "cn-hangzhou",
  "action": "rename-database-instance",
  "expected_status": "succeeded",
  "provider_api_version": "2014-08-15",
  "target": {"asset_id": "rm-example", "resource_kind": "database-instance"},
  "database_rename": {
    "product": "alibaba-rds",
    "current_name": "Original_db",
    "name": "Approved_db",
    "ownership_revision": 1,
    "credential_revision": 2,
    "receipt": "native"
  }
}
```

将 `database-rename-readback.json` 作为该用例的 `raw_result`。待签和正式验签都核对动作和范围、审批到结案的事件指纹、唯一首次派发、批准窗口内的候选版本及原名和目标名称。`receipt` 可填写 `native` 或 `absent`。后者要求账本无厂商回执，并用同一实例的独立只读证据核对目标名称。故障注入的原始观测按演练材料另行保存。已有的改名成功用例需要补齐上述字段及新采证报告。 [通用签名发布流程](release.md#目标环境操作发布证据)
