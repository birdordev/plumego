# 三云托管缓存备份发布验收

在获批的沙箱实例上完成独立审批和手动备份，等待 `cache_backup_observed`。腾讯云 Redis、阿里云 Tair 和华为云 DCS 分别使用 API 版本 `2018-04-12`、`2015-01-01` 和 `v2`。 [腾讯云备份列表](https://cloud.tencent.com/document/product/239/20011) · [阿里云备份文件](https://help.aliyun.com/en/redis/developer-reference/api-r-kvstore-2015-01-01-describebackups-redis) · [华为云备份记录](https://support.huaweicloud.com/api-dcs/ListBackupRecords.html)

用候选提交的干净构建执行采证。`CLOUD_MANAGER_DATABASE_URL` 或 `CLOUD_MANAGER_DATABASE_URL_FILE` 指向 PostgreSQL 主库，`CLOUD_MANAGER_API_TOKEN` 使用目标项目管理员令牌，`CLOUD_MANAGER_CONTROLLER_PROFILES` 指向私有配置映射。配置文件权限为 `0600` 或更严格。凭据代次及厂商身份须与主库一致，厂商凭据需要读取账号身份、源实例和对应的备份记录。

```sh
cloud-manager verify-cache-backup TENANT PROJECT OPERATION_ID > cache-backup-readback.json
```

采证核对当前源实例归属、凭据代次和唯一派发，最长运行 5 分钟。腾讯云和华为云重新核对账本记录的备份标识；阿里云逐一重新读取原始任务，核对完整文件集合及适用的云原生备份集。分片文件顺序变化允许通过，文件缺失、替换或重复会失败。备份任务检查点仅供 Worker 续跑，采证无需读取或写入这些检查点。阿里云报告含本轮观测的有效期限，要求证据在采证结束时仍有效。原始备份、任务和文件标识留在账本，报告仅记录组合摘要。

成功用例启用 `require_api_revision` 和 `require_worker_revision`。以下为阿里云 Tair 用例。

```json
{
  "name": "tair-manual-backup",
  "provider": "alibaba-ecs",
  "account": "tair-sandbox",
  "region": "cn-hangzhou",
  "action": "create-cache-backup",
  "expected_status": "succeeded",
  "provider_api_version": "2015-01-01",
  "target": {"asset_id": "r-example", "resource_kind": "cache-instance"},
  "cache_backup": {
    "product": "alibaba-tair",
    "ownership_revision": 1,
    "credential_revision": 2,
    "receipt": "native"
  }
}
```

腾讯云和华为云可用 `receipt: absent` 验收回执丢失后由操作专属标记独立确认的备份。阿里云需要原始任务回执。将只读报告作为 `raw_result` 提交，待签与正式验签会核对批准范围、构建、审批、派发和归档摘要。已有成功用例需补充上述字段和采证报告。 [签名发布流程](release.md#目标环境操作发布证据)

在真实沙箱保存厂商验收结果，并在隔离目标验证各分片的实际数据恢复与耗时。 [托管缓存备份与恢复](../resources/object-storage-and-databases.md)
