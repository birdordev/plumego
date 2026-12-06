# 三云托管数据库恢复发布验收

从已批准的沙箱源实例申请备份集或时间点恢复。等待操作以 `database_recovery_observed` 结案，再用候选构建独立采证。适用于腾讯云、阿里云和华为云恢复到新实例，以及腾讯云 SQL Server 恢复到已有实例的同地域和跨地域路径。

配置 `CLOUD_MANAGER_DATABASE_URL` 或 `CLOUD_MANAGER_DATABASE_URL_FILE` 指向 PostgreSQL 主库。`CLOUD_MANAGER_API_TOKEN` 使用目标项目管理员令牌，`CLOUD_MANAGER_CONTROLLER_PROFILES` 指向私有配置映射。配置权限为 `0600` 或更严格，凭据代次和厂商身份须与主库一致。厂商凭据只授予账号身份查询和对应恢复场景的读回权限。跨地域用例须在配置中包含源与目标地域。依赖厂商时间或预先批准的已有目标时，沿用相应恢复配置中的时区和目标放置参数。

```sh
cloud-manager verify-database-recovery TENANT PROJECT OPERATION_ID > database-recovery-readback.json
```

采证按主库记录核对审批、源与目标当前归属、凭据代次及隔离网络。厂商每次读回前重新核对授权和操作，报告输出前再核对一次。报告包含规范化恢复参数摘要、目标 ID 和目标地域，以及由原回执和目标组成的读回摘要。原始回执、备份集或备份文件标识、选择的库名和凭据不会写入报告。

签验策略须启用 `require_api_revision` 和 `require_worker_revision`。将报告用作该用例的 `raw_result`。独立复核人应先核对账本中的恢复意图与批准记录，再绑定报告中的 `database_recovery` 字段。待签和正式验签都会核对审批事件、一次派发、观察、成功终态、候选构建、采证时间和报告摘要。

| 策略字段 | 批准内容 |
|---|---|
| `target.asset_id` | 源实例 ID。`resource_kind` 为 `database-instance`。 |
| `database_recovery.engine` | `mysql`、`postgresql` 或 `sqlserver`，按厂商和资源支持矩阵选择。 |
| `database_recovery.target_id`、`target_region` | 账本中的目标实例 ID 和地域。 |
| `database_recovery.spec_sha256` | 采证中的恢复意图摘要，包含已选择的备份、恢复点和放置参数。 |
| `database_recovery.ownership_revision`、`credential_revision`、`target_ownership_revision` | 源归属版本、凭据代次和目标归属版本。 |
| `database_recovery.receipt` | 常规路径使用 `native`。腾讯云 MySQL 时间点恢复经原生关联证据完成只读结案时可使用 `absent`。 |
| `database_recovery.data` | 预先登记的数据基线、恢复点、恢复点后标记摘要及数据见证公钥。 [数据见证流程](database-recovery-data.md) |
| `data.max_dispatch_to_completion_ms`、`data.max_dispatch_to_target_sample_ms` | 写在 `database_recovery.data` 中的两项事前恢复时限，以正整数毫秒给出。 [托管资源恢复计时](release.md#托管资源恢复计时) |

腾讯云 MySQL、PostgreSQL 和 SQL Server 分别绑定 `2017-03-20`、`2017-03-12` 和 `2018-03-28`。阿里云 RDS 绑定 `2014-08-15`，华为云 RDS 绑定 `v3`。既有成功用例须加入对应策略字段并重新采证。 [签名发布流程](release.md#目标环境操作发布证据)

成功用例还须归档隔离目标的数据见证及其独立签名。真实沙箱演练记录所选样本的恢复结果、隔离网络访问和恢复耗时。 [数据库恢复操作](../resources/object-storage-and-databases.md)
