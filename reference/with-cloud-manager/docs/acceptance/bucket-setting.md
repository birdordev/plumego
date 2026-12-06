# 三云对象桶设置变更发布验收

适用动作为腾讯云 COS、阿里云 OSS 和华为云 OBS 的版本控制和默认加密，以及阿里云 OSS 和华为云 OBS 的桶级公共访问阻止。用于批准策略中的 `provider_api_version` 分别为 `cos-xml`、`oss-rest`、`obs-rest`，表示已验收的存储协议。 [COS API](https://cloud.tencent.com/document/product/436/10111) · [OSS API 权限](https://www.alibabacloud.com/help/en/oss/user-guide/authorization-syntax-and-elements) · [OBS 桶版本控制 API](https://support.huaweicloud.com/intl/en-us/api-obs/obs_04_0038.html)

## 采集只读证据

在批准的隔离项目中完成变更，并在同一桶开始下一次同类变更前采证。使用候选提交的干净构建。`CLOUD_MANAGER_DATABASE_URL` 或 `CLOUD_MANAGER_DATABASE_URL_FILE` 指向主库，数据库身份只读。`CLOUD_MANAGER_API_TOKEN` 为该项目管理员的服务令牌。`CLOUD_MANAGER_CONTROLLER_PROFILES` 指向私有盘点配置映射。映射与凭据配置权限为 `0600` 或更严格，配置须声明当前 `credential_revision`。

```sh
cloud-manager verify-bucket-setting lab storage OPERATION_ID > bucket-readback.json
```

采证要求独立审批、单次派发和已由厂商读回确认的成功终态。每次厂商读取前及生成报告前都会复核项目管理员授权、桶归属、云账号凭据代次和操作证据。账号凭据必须匹配账本中的远端账号。厂商读回前后均复核同一桶的创建时间和实际地域，排除同名重建。采证不执行云端写入。报告记录目标配置、稳定的操作事件指纹，以及厂商回执存在时的 SHA-256。

## 签名发布策略

成功用例必须启用 `require_api_revision` 和 `require_worker_revision`，登记含创建时间的 `target.asset_id` 及已批准的 `bucket_setting`。作用域 `region` 固定为 `global`，`bucket_setting.location` 记录实际桶地域。示例为 OSS 版本控制。

```json
{
  "name": "oss-enable-versioning",
  "provider": "alibaba-ecs",
  "account": "oss-sandbox",
  "region": "global",
  "action": "set-bucket-versioning",
  "expected_status": "succeeded",
  "provider_api_version": "oss-rest",
  "target": {"asset_id": "test-bucket@2026-11-28T10:30:00Z", "resource_kind": "object-bucket"},
  "bucket_setting": {
    "location": "cn-hangzhou",
    "current_state": "disabled",
    "target_state": "enabled",
    "ownership_revision": 1,
    "credential_revision": 2,
    "receipt": "native"
  }
}
```

`enable-bucket-encryption` 用例登记 `unconfigured` 到 `aes256`。`enable-bucket-public-access-block` 用例登记 `disabled` 到 `enabled`，OBS 也可登记 `partial` 到 `enabled`。`receipt` 使用 `native` 或 `absent`。`absent` 表明账本没有回执，同时厂商读回与已批准目标一致。若演练要求证明网络丢失回执，须另留原始故障注入记录。

将 `bucket-readback.json` 作为该用例的 `raw_result` 原样归档并签名。`operations verify-release` 核对批准窗口内的构建、在线账本、审批到读回的事件顺序、桶身份、配置和回执。旧版对象桶成功用例需要补采证据并更新策略后才可通过当前门禁。 [签名归档通用步骤](release.md#目标环境操作发布证据)

使用 `require_exact_rollout_coverage` 时，对象桶用例以账号、`global` 和动作为放量规则，厂商实际地域仍由 `bucket_setting.location` 核对。 [发布时核对完整启写范围](release.md#发布时核对完整启写范围)

## 合规保留拦截的签名验收

执行 `cloud-manager migrate` 应用 `0373_bucket_retention_preflight_evidence` 后再升级 API 和 Worker。在批准的沙箱使用已经启用版本控制且已配置对象锁或 WORM 的专用桶。申请暂停版本控制并独立审批。Worker 在读取合规保留后重新核对同一桶的创建时间和地域，再以 `bucket_versioning_retention_protected` 结束操作。候选提交的干净 Worker 构建会在同一事务保存带构建版本的终态证据。

用例沿用上面的桶身份、实际地域、归属及凭据代次字段。将 `expected_status` 设为 `failed`，`expect_no_dispatch` 设为 `true`。在 `bucket_setting` 中填写 `current_state` 为 `enabled`、`target_state` 为 `suspended`，并设置 `receipt` 为 `absent`、`require_retention_block` 为 `true`。策略同时要求 API 和 Worker 的构建版本，并包含同厂商、账号、`global`、动作和协议版本下的成功用例。

```sh
cloud-manager operations events TENANT PROJECT OPERATION_ID --limit 50 > bucket-retention-events.json
jq -e '.events[] | select(.status == "failed" and .preflight_evidence.outcome_reason == "bucket_versioning_retention_protected")' \
  bucket-retention-events.json > bucket-retention-block.json
```

将 `bucket-retention-block.json` 作为该用例的 `raw_result`。待签和正式验签都核对独立审批、当前构建、桶及配置意图、终态指纹，以及线上事件中的零派发和无回执。权限不足、无法确认桶身份和厂商响应异常无法充当该证据。 [COS 对象锁限制](https://cloud.tencent.com/document/product/436/55293) · [OSS 对象级保留](https://www.alibabacloud.com/help/en/oss/user-guide/object-level-retention-policy-object-worm) · [OBS 版本控制限制](https://support.huaweicloud.com/intl/en-us/api-obs/obs_04_0038.html)

## 源桶复制拦截的签名验收

执行 `cloud-manager migrate` 应用 `0374_bucket_replication_preflight_evidence` 后再升级 API 和 Worker。使用事先批准的专用源桶。COS 可验证活动规则，OSS 可验证活动、启动或清理中的规则，OBS 可验证全部停用但仍保留配置的规则。测试使用现有复制配置，发布门禁只读取账本和归档。 [COS 复制与版本控制](https://intl.cloud.tencent.com/zh/document/product/436/19237) · [OSS 复制状态](https://www.alibabacloud.com/help/en/oss/developer-reference/getbucketreplication) · [OBS 源桶变更要求](https://support.huaweicloud.com/usermanual-obs/obs_03_0003.html)

沿用合规保留用例的桶身份、归属代次、构建版本和零派发设置。以 `require_replication_block: true` 指定复制拦截，按独立审批填写本次版本控制的当前和目标状态。验收需要同范围的成功用例及读回证据。用例只声明一种拦截原因。

```sh
cloud-manager operations events TENANT PROJECT OPERATION_ID --limit 50 > bucket-replication-events.json
jq -e '.events[] | select(.status == "failed" and .preflight_evidence.outcome_reason == "bucket_versioning_replication_protected")' \
  bucket-replication-events.json > bucket-replication-block.json
```

将 `bucket-replication-block.json` 作为 `raw_result`。同名重建桶、读权限不足、格式异常和合规保留拦截均无法提供复制保护证据。回执丢失后的已派发操作走现有只读对账路径。
