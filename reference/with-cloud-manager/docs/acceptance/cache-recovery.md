# 三云托管缓存恢复发布验收

从已批准的沙箱缓存实例申请恢复，等待操作以 `cache_recovery_observed` 成功结案。使用候选构建独立采证。范围覆盖腾讯云 Redis 新建恢复、阿里云 Tair 普通备份集及经典分片新建恢复、华为云 DCS 导入已有隔离目标。华为云已有隔离目标支持主备、Redis Cluster 和 Proxy。

Worker 在登记目标的事务内复核本次读回使用的恢复意图、关联标记、目标回执和经典分片摘要。任一项在读回期间发生变化时，操作以 `cache_recovery_requires_evidence` 进入待复核，保留原有回执和预留。恢复与原申请一致的意图后，可由独立复核人发起只读续查。

配置 `CLOUD_MANAGER_DATABASE_URL` 或 `CLOUD_MANAGER_DATABASE_URL_FILE` 指向 PostgreSQL 主库。`CLOUD_MANAGER_API_TOKEN` 使用当前项目管理员令牌，`CLOUD_MANAGER_CONTROLLER_PROFILES` 指向私有配置映射，私有文件权限为 `0600` 或更严格。厂商身份、账号范围、凭据代次和地域须与主库一致。使用查询账号身份、缓存实例及恢复结果所需的只读权限。华为云配置沿用目标的放置参数、访问约束及拓扑模式，并关闭 `allow_huawei_cache_recovery`。

```sh
cloud-manager verify-cache-recovery TENANT PROJECT OPERATION_ID > cache-recovery-readback.json
```

采证检查独立审批、源和目标归属版本、隔离网络和厂商关联证明，华为云同时核对目标已由该操作占用。阿里云经典分片恢复会核对原备份操作中任务和分片文件集合的摘要，并对照厂商返回的目标拓扑。开始采证前、每次厂商查询前以及报告输出前均复核权限和绑定。报告记录恢复参数摘要、目标 ID 和读回摘要。原始备份 ID、分片文件名、厂商回执、关联标记及凭据留在各自的受控系统中。

成功用例须同时启用 `require_api_revision` 和 `require_worker_revision`。`target.asset_id` 绑定源实例 ID，`target.resource_kind` 为 `cache-instance`。用例的 `cache_recovery` 字段包含以下批准内容。

| 字段 | 批准内容 |
|---|---|
| `product` | `tencent-redis`、`alibaba-tair` 或 `huawei-dcs`。 |
| `target_id` | 恢复成功账本中的目标实例 ID。 |
| `spec_sha256` | 批准的恢复参数摘要，包含源、备份选择、目标配置和放置。 |
| `classic_backup_sha256` | 阿里云经典分片恢复操作详情返回的备份任务及文件集合摘要。其他路径省略。 |
| `ownership_revision`、`credential_revision`、`target_ownership_revision` | 源归属版本、凭据代次及目标归属版本。 |
| `receipt` | 正常回执使用 `native`。发生回执丢失且以厂商关联证据只读结案时使用 `absent`。 |
| `data` | 事前登记的键值基线、批准的备份时间、恢复点后标记集合摘要和数据见证公钥。 [Redis 数据见证](cache-recovery-data.md) |
| `data.max_dispatch_to_completion_ms`、`data.max_dispatch_to_target_sample_ms` | 事前批准的两项恢复时限，以正整数毫秒给出。 [托管资源恢复计时](release.md#托管资源恢复计时) |

腾讯云 Redis、阿里云 Tair 和华为云 DCS 分别绑定 `2018-04-12`、`2015-01-01` 和 `v2`。将报告用作该用例的 `raw_result`，待签和验签阶段都会对照在线账本校验独立审批、一次派发、观察、成功终态、候选构建和证据窗口。已有恢复成功用例需要补齐策略字段和独立读回报告。 [签名发布流程](release.md#目标环境操作发布证据)

成功用例还须归档隔离目标的数据见证及其独立签名。沙箱现场演练记录覆盖的分片、样本验证结果和恢复耗时。 [缓存恢复操作](../resources/object-storage-and-databases.md)
