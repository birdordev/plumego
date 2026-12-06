# 三云托管数据库备份发布验收

从已批准的沙箱实例提交手动全量备份并独立审批。操作以 `database_backup_observed` 成功结案后，在候选提交的干净构建上采证。腾讯云 MySQL、PostgreSQL 和 SQL Server 分别使用 API 版本 `2017-03-20`、`2017-03-12` 和 `2018-03-28`。阿里云 RDS 使用 `2014-08-15`，华为云 RDS 使用 `v3`。 [阿里云 RDS API](https://help.aliyun.com/en/rds/developer-reference/api-rds-2014-08-15-overview) · [华为云备份列表](https://support.huaweicloud.com/api-rds/rds_09_0005.html)

设置 `CLOUD_MANAGER_DATABASE_URL` 或 `CLOUD_MANAGER_DATABASE_URL_FILE` 指向 PostgreSQL 主库，`CLOUD_MANAGER_API_TOKEN` 使用目标项目管理员令牌，`CLOUD_MANAGER_CONTROLLER_PROFILES` 指向私有配置映射。配置文件权限为 `0600` 或更严格，凭据代次及厂商身份须与主库一致。采证使用账号身份和备份相关的只读权限。

```sh
cloud-manager verify-database-backup TENANT PROJECT OPERATION_ID > database-backup-readback.json
```

采证核对源实例当前归属、引擎和凭据代次，从厂商接口读回同一份成功备份。报告使用同一派发记录的起始时间，支持派发后 30 天内采证。记录备份和回执的组合摘要，省略原始任务标识、备份标识和关联标记。厂商证据缺失、备份标识不同或状态无法确认时采证失败。采证期间撤销项目权限、轮换凭据或移交资产时，报告不会发布。

成功用例须启用 `require_api_revision` 和 `require_worker_revision`。以下为阿里云 RDS 用例。

```json
{
  "name": "rds-manual-backup",
  "provider": "alibaba-ecs",
  "account": "rds-sandbox",
  "region": "cn-hangzhou",
  "action": "create-database-backup",
  "expected_status": "succeeded",
  "provider_api_version": "2014-08-15",
  "target": {"asset_id": "rm-example", "resource_kind": "database-instance"},
  "database_backup": {
    "engine": "mysql",
    "ownership_revision": 1,
    "credential_revision": 2,
    "receipt": "native"
  }
}
```

华为云可使用 `receipt: absent` 验收丢失回执后由专属标记确认的单次备份。腾讯云和阿里云成功用例都需 `native`。将采证结果作为该用例的 `raw_result`。待签和正式验签均检查账本审批、一次派发、只读观测、成功终态、批准范围及备份摘要。已有成功用例须补充策略绑定和新采证报告。 [签名发布流程](release.md#目标环境操作发布证据)

发布备份操作时归档此次验签结果。数据库数据完整性和可恢复性还需在隔离目标上实际恢复，并核对应用数据和恢复耗时。 [备份与恢复操作](../resources/object-storage-and-databases.md)
