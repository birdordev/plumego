# 对象存储、托管数据库和缓存

[返回云管文档目录](../../README.md)

## 对象存储桶盘点

执行 `cloud-manager migrate` 后，使用已核验账号扫描 `global` 范围。定时计划同样使用 `region=global` 和 `kind=object-bucket`，一次列举覆盖已授权账号的桶。返回的实际地域位于 `object_bucket.location`。

```bash
cloud-manager scan-tencent tenant-id account-id global object-bucket
cloud-manager scan-alibaba tenant-id account-id global object-bucket
cloud-manager scan-huawei tenant-id account-id global object-bucket
```

| 厂商 | 读取权限和认证 |
|---|---|
| 腾讯云 COS | 使用配置的访问密钥为 `GetService` 请求签名，授权 `name/cos:GetService`。[API 与分页](https://intl.cloud.tencent.com/document/product/436/8291) · [签名](https://cloud.tencent.com/document/api/436/7778) |
| 阿里云 OSS | 使用配置的首个地域构造 OSS 接入点，向 `ListBuckets` 发送 V4 签名，授权 `oss:ListBuckets`。[API 与分页](https://www.alibabacloud.com/help/en/oss/developer-reference/listbuckets) · [签名](https://www.alibabacloud.com/help/en/oss/developer-reference/recommend-to-use-signature-version-4) |
| 华为云 OBS | 通过已验证的 IAM Token 获取 15 分钟临时签名凭据，临时策略只授予 `obs:bucket:ListAllMyBuckets`。通过配置的地域接入点列举对象桶。[IAM 临时凭据](https://support.huaweicloud.com/api-iam/iam_04_0002.html) · [OBS API](https://support.huaweicloud.com/api-obs/obs_04_0020.html) |

在控制台选择“对象存储桶”，或通过资产、差异与导出接口筛选 `kind=object-bucket`。库存保存桶名、产品、实际地域、创建时间和可用的存储类型。资产 ID 采用 `桶名@UTC创建时间`，同名重建且创建时间变化时生成独立资产和归属记录。CSV 追加 `product`、`location`、`storage_class` 和 `created_at`。

腾讯云与阿里云按厂商标记续页，华为云使用有界账号列表。每页核对远端归属。完整盘点后，缺失的旧资产进入待确认状态。可在盘点命令后追加完整资产 ID，重新读取同一账号的桶清单。启用缺失确认前，需确认服务身份具备整个账号的列桶权限，且访问策略不会按标签或其他条件裁剪结果，再在私有厂商配置中设置 `"bucket_list_account_wide": true`。只有具备该配置且完整清单中找不到原创建批次时，才移除库存记录。

```bash
cloud-manager scan-alibaba tenant-id account-id global object-bucket \
  'example-bucket@2025-01-01T10:00:00Z'
```

## 对象桶版本控制

执行 `cloud-manager migrate` 应用 `0143_bucket_versioning`，先盘点对象桶，再用资产的完整 ID 刷新版本控制状态。桶所在地域须在厂商配置的 `regions` 中。刷新使用厂商的虚拟主机端点，桶名须为单个 DNS 标签。

```sh
cloud-manager refresh-tencent-bucket-versioning TENANT ACCOUNT 'BUCKET@UTC_CREATION_TIME'
cloud-manager refresh-alibaba-bucket-versioning TENANT ACCOUNT 'BUCKET@UTC_CREATION_TIME'
cloud-manager refresh-huawei-bucket-versioning TENANT ACCOUNT 'BUCKET@UTC_CREATION_TIME'
```

在资源清单的对象桶操作中选择「查看版本控制」，或调用 `GET /v1/tenants/{tenant}/projects/{project}/assets/object-buckets/{asset}/versioning?account={account}`。返回值 `disabled`、`enabled`、`suspended` 分别表示未开启、已开启、已暂停，并附观测时间。未采集或已失效的快照返回 404。刷新在查询前后核对桶名、创建时间、地域和已验证的远端账号。失败保留有效的旧快照，缺失或更换凭据代次的桶隐藏旧结果。

刷新另需目标桶的版本状态读取权限。腾讯云使用 `cos:GetBucketVersioning`，阿里云使用 `oss:GetBucketVersioning`，华为云使用 `obs:bucket:GetBucketVersioning`，华为云为本次读取申请仅限目标桶的临时凭据。当前功能只读。 [腾讯云 COS](https://cloud.tencent.com/document/product/436/19888) · [阿里云 OSS](https://www.alibabacloud.com/help/en/oss/developer-reference/getbucketversioning) · [华为云 OBS](https://support.huaweicloud.com/api-obs/obs_04_0038.html)

## 对象桶版本控制变更

腾讯云 COS、阿里云 OSS 和华为云 OBS 支持启用、恢复及暂停已盘点对象桶的版本控制。控制台在「查看版本控制」中使用当前观测发起申请。项目 API 为 `POST /v1/tenants/{tenant}/projects/{project}/object-buckets/versioning`，须提供 `Idempotency-Key` 和包含桶归属版本的 `If-Match`。请求体提供 `account`、完整的 `asset_id`、`current_state` 和 `target_state`。例如将 `disabled` 改为 `enabled`。

```json
{"account":"example-cos","asset_id":"examplebucket-1250000000@2025-01-01T10:00:00Z","current_state":"disabled","target_state":"enabled"}
```

```sh
cloud-manager operations set-bucket-versioning TENANT PROJECT --idempotency-key REQUEST_KEY --if-match REVISION < request.json
```

应用迁移 `0163_bucket_versioning_change` 并更新 API 和 Worker。派发要求账号启用写入、Worker 私有配置设置 `allow_bucket_versioning_changes`，且请求获得独立审批。厂商凭据须允许在受管地域列举自有桶、读取桶版本控制与源桶复制配置，并更新版本控制。启用过的桶采用 `suspended` 暂停后续版本行为，已有对象版本按厂商规则保留。 [腾讯云 PUT Bucket versioning](https://cloud.tencent.com/document/product/436/19889) · [阿里云 PutBucketVersioning](https://help.aliyun.com/en/oss/developer-reference/putbucketversioning) · [华为云 SetBucketVersioning](https://support.huaweicloud.com/api-obs/obs_04_0037.html)

平台在登记派发前复核远端桶身份和原状态，实时读取源桶复制，并在获取所需临时凭据后完成最后一次列桶核对。COS 的复制规则全部停用时可继续复核。OSS 须等复制任务清理完成，OBS 须先移除源桶复制配置，包括全部规则停用的配置。存在活动或转换中的规则、权限不足或厂商响应无法确认时，Worker 拦截写入。确认复制约束并重新核对桶身份后，记录 `bucket_versioning_replication_protected`。干净构建可通过迁移 `0374_bucket_replication_preflight_evidence` 保存带 Worker 版本的终态证据。 [COS 复制规则状态](https://cloud.tencent.com/document/api/436/19222) · [OSS 复制状态](https://www.alibabacloud.com/help/en/oss/developer-reference/getbucketreplication) · [OBS 变更要求](https://support.huaweicloud.com/usermanual-obs/obs_03_0003.html) · [复制拦截签验](../acceptance/bucket-setting.md#源桶复制拦截的签名验收)

这些读取使用操作预算及共享远端账号额度。当前尝试期限内无法取得额度时，任务在登记派发前延期并归还本次尝试次数。Worker 在发送 PUT 前复核当前租约、审批、工单、放量规则、账号及桶的写入授权、变更意图和恢复冻结，通过后最多发送一次 PUT。持有效租约但复核未通过时，以 `dispatch_unavailable` 失败。租约失效后，接管者对已登记的操作进行只读核对。厂商写入接口按桶名寻址，桶标识包含创建时间，现场仍需协调厂商侧并行变化。结果未知时只读查询原版本控制接口，证据不足时进入待复核。确认目标状态后，版本控制观测、操作终态和事件发件箱同事务提交。版本控制观测服务与操作观测按采集开始时间排序，防止迟到结果覆盖较新观测。

暂停版本控制还须实时确认合规保留未配置。已启用对象锁、OSS 对象级 WORM、待锁定或已锁定的桶级 WORM 时，操作在登记派发前以 `bucket_versioning_retention_protected` 失败。读取被拒或配置无法解析也会阻止发送。暂停动作的额外读取权限与下面的合规保留盘点相同。 [COS 对象锁定限制](https://cloud.tencent.com/document/product/436/55293) · [OSS 桶级 WORM](https://www.alibabacloud.com/help/en/oss/user-guide/oss-retention-policies) · [OSS 对象级 WORM](https://www.alibabacloud.com/help/en/oss/user-guide/object-level-retention-policy-object-worm) · [OBS 版本控制限制](https://support.huaweicloud.com/intl/en-us/api-obs/obs_04_0038.html)

升级时先用 [恢复冻结](../operations/recovery-and-events.md#恢复期间冻结云端派发) 暂停新派发，等旧 Worker 退出并核对在途写入，再升级所有写入 Worker 和运行迁移。用沙箱桶确认复制读取权限和暂停动作所需的保留配置读取权限，再按恢复流程提交对账证据并解冻。回退旧 Worker 前同样冻结。各写入 Worker 按相同的复制与保留复核规则部署后再启写。

合规保留拦截以读取后的桶身份核对为准。部署 `0373_bucket_retention_preflight_evidence` 后，干净构建的 Worker 为确认的拦截写入带构建版本的操作终态证据。发布可将该事件与批准的桶和暂停意图一并签验。 [合规保留拦截的签名验收](../acceptance/bucket-setting.md#合规保留拦截的签名验收)

## 对象桶合规保留盘点

执行 `cloud-manager migrate` 应用 `0368_bucket_retention`，升级 API、CLI、控制台和普通盘点控制器。完成对象桶盘点后，可登记 `kind=object-bucket-retention`、`region=global` 的定时计划，资源 ID 留空。计划沿用桶创建批次和地域校验、账号读取预算、分批续跑和凭据代次隔离。回退控制器前先停用并排空该计划。

```sh
cloud-manager refresh-tencent-bucket-retention TENANT ACCOUNT BUCKET_ID
cloud-manager refresh-alibaba-bucket-retention TENANT ACCOUNT BUCKET_ID
cloud-manager refresh-huawei-bucket-retention TENANT ACCOUNT BUCKET_ID
cloud-manager assets bucket-retention TENANT PROJECT BUCKET_ID --account ACCOUNT
```

控制台对象桶操作提供「查看合规保留」。项目 API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/object-buckets/{asset}/retention?account=ACCOUNT`。响应包含 `retention.state` 和观测时间，有保留期时同时返回 `period` 和 `unit`，单位为 `days` 或 `years`，保留厂商原始单位。支持状态包括明确未配置、对象锁已开启、桶级 WORM 待锁定、桶级 WORM 已锁定。对象锁与默认保留期分别反映开关和策略。单个对象版本的实际保留状态需按版本核对。

| 厂商 | 读取权限与判断 |
|---|---|
| 腾讯云 COS | 使用已授权的对象锁配置读权限，查询 `GET /?object-lock`。默认保留期以天为单位。仅 404 `NoSuchObjectLockConfiguration` 记为未配置。 [配置读取](https://cloud.tencent.com/document/product/436/55291) · [COS 错误码](https://cloud.tencent.com/document/product/436/7730) |
| 阿里云 OSS | 先以 `oss:GetBucketWorm` 查询桶级策略。明确返回 404 `NoSuchWORMConfiguration` 后，再以 `oss:GetBucketObjectWormConfiguration` 查询对象级配置。只有两项读取均明确缺少对应配置时才报告未配置。任一步限流均使用同一读取预算与账号冷却。 [桶级 WORM](https://www.alibabacloud.com/help/en/oss/developer-reference/getbucketworm) · [对象级 WORM](https://help.aliyun.com/en/oss/developer-reference/getbucketobjectwormconfiguration) · [对象级缺失响应](https://help.aliyun.com/en/oss/developer-reference/get-bucket-object-worm-configuration-ossutil) |
| 华为云 OBS | 通过 `obs:bucket:GetBucketObjectLockConfiguration` 申请只包含该桶和此动作的临时凭据。该接口返回 400 `InvalidRequest` 时，按接口文档记为桶级 WORM 开关未开启。 [OBS API](https://support.huaweicloud.com/api-obs/obs_04_0168.html) |

权限拒绝、桶缺失、未知状态和格式异常保留上一份有效观测。未采集、桶失效或凭据代次变化时，项目查询返回 404。策略标识与厂商错误原文留在适配器内。

## 对象桶生命周期盘点

执行 `cloud-manager migrate` 应用 `0367_bucket_lifecycle`，升级 API、CLI、控制台和普通盘点控制器。先完成对象桶盘点，在相应云账号下登记 `kind=object-bucket-lifecycle`、`region=global` 的定时计划，资源 ID 留空。调度沿用账号读取预算、分批前后的桶身份校验与限流续跑。回退控制器前先停用并排空该计划。

```sh
cloud-manager refresh-tencent-bucket-lifecycle TENANT ACCOUNT BUCKET_ID
cloud-manager refresh-alibaba-bucket-lifecycle TENANT ACCOUNT BUCKET_ID
cloud-manager refresh-huawei-bucket-lifecycle TENANT ACCOUNT BUCKET_ID
cloud-manager assets bucket-lifecycle TENANT PROJECT BUCKET_ID --account ACCOUNT
```

控制台提供「查看对象桶生命周期」。项目 API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/object-buckets/{asset}/lifecycle?account=ACCOUNT`，返回 `summary` 和观测时间。摘要包含已启用、已停用的规则数，以及已启用规则中配置了当前对象过期、历史版本过期、过期删除标记清理、存储类型转换和未完成分片上传清理的规则数。同一规则可以计入多类动作。同一规则中的多段存储类型转换只计一次。过期删除标记清理只统计显式启用该动作的规则。规则标识、筛选条件与厂商错误原文留在适配器内。

| 厂商 | 读取权限 | 无生命周期规则的明确响应 |
|---|---|---|
| 腾讯云 COS | `cos:GetBucketLifecycle` | 404 `NoSuchLifecycleConfiguration`。 [读取 API](https://cloud.tencent.com/document/product/436/8278) · [规则节点](https://cloud.tencent.com/document/product/436/8280) |
| 阿里云 OSS | `oss:GetBucketLifecycle` | 404 `NoSuchLifecycle`。 [读取 API](https://www.alibabacloud.com/help/en/oss/developer-reference/getbucketlifecycle) · [规则节点](https://www.alibabacloud.com/help/en/oss/developer-reference/putbucketlifecycle) |
| 华为云 OBS | `obs:bucket:GetLifecycleConfiguration`，临时凭据限定桶与单一动作 | 404 `NoSuchLifecycleConfiguration`。 [读取 API](https://support.huaweicloud.com/api-obs/obs_04_0035.html) |

状态为 `unconfigured`、`inactive` 或 `active`。权限不足、桶缺失、启用规则无法解析或中途失去读取资格时保留上一份有效观测。未采集、桶已失效或凭据代次切换后，项目查询返回 404。摘要只描述厂商配置的规则及动作，实际对象匹配和过期时间取决于厂商评估与对象状态。

## 源桶复制盘点

执行 `cloud-manager migrate` 应用 `0364_bucket_replication`，升级 API 和盘点控制器。先完成对象桶盘点，再在三云账号下登记 `kind=object-bucket-replication`、`region=global` 的定时计划，资源 ID 留空。计划沿用桶配置的账号读取预算和分批续跑，独立于全量盘点新鲜度。回退盘点控制器前先停用并排空该计划。

```sh
cloud-manager refresh-tencent-bucket-replication TENANT ACCOUNT BUCKET_ID
cloud-manager refresh-alibaba-bucket-replication TENANT ACCOUNT BUCKET_ID
cloud-manager refresh-huawei-bucket-replication TENANT ACCOUNT BUCKET_ID
cloud-manager assets bucket-replication TENANT PROJECT BUCKET_ID --account ACCOUNT
```

控制台的对象桶操作提供「查看源桶复制」。项目 API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/object-buckets/{asset}/replication?account=ACCOUNT`，返回状态和观测时间。缺失、失效或超出项目可见范围的快照返回 404。权限不足、未知错误、异常 XML 与桶重建均保留上一份有效快照。规则目标、角色和厂商响应留在适配器内。

| 厂商 | 读取权限 | 状态映射 |
|---|---|---|
| 腾讯云 COS | `cos:GetBucketReplication` | 任一规则 `Enabled` 为 `active`，全部 `Disabled` 为 `inactive`。仅明确的 `ReplicationConfigurationNotFoundError` 记为 `unconfigured`。 [读取 API](https://cloud.tencent.com/document/api/436/19222) · [错误码](https://www-sg.tencentcloud.com/document/product/436/7730) |
| 阿里云 OSS | `oss:GetBucketReplication` | 存在 `doing` 为 `active`，只有 `starting` 或 `closing` 为 `transitioning`。明确的 `NoSuchReplicationConfiguration` 记为 `unconfigured`。 [读取 API](https://www.alibabacloud.com/help/en/oss/developer-reference/getbucketreplication) |
| 华为云 OBS | `obs:bucket:GetReplicationConfiguration`，临时凭据限定桶和单一动作 | 任一规则 `Enabled` 为 `active`，全部 `Disabled` 为 `inactive`。明确的 `NoSuchReplicationConfiguration` 记为 `unconfigured`。 [读取 API](https://support.huaweicloud.com/api-obs/obs_04_0047.html) |

源桶读取只覆盖该桶发起的复制关系。目标桶的入站关系需在对应源桶逐一核对。审批和运行窗口中须协调源桶、目标桶和厂商侧变更，因为复制读取与版本控制 PUT 是独立请求。 [COS 版本控制限制](https://cloud.tencent.com/document/product/436/19889) · [OSS 版本控制与复制](https://www.alibabacloud.com/help/en/oss/user-guide/crr-in-specific-scenarios) · [OBS 版本控制与复制](https://support.huaweicloud.com/usermanual-obs/obs_03_0003.html)

## 对象桶默认加密

执行 `cloud-manager migrate` 应用 `0144_bucket_encryption`。先盘点对象桶，再按完整资产 ID 刷新默认服务端加密。地域和桶名使用与版本控制查询相同的约束。

```sh
cloud-manager refresh-tencent-bucket-encryption TENANT ACCOUNT 'BUCKET@UTC_CREATION_TIME'
cloud-manager refresh-alibaba-bucket-encryption TENANT ACCOUNT 'BUCKET@UTC_CREATION_TIME'
cloud-manager refresh-huawei-bucket-encryption TENANT ACCOUNT 'BUCKET@UTC_CREATION_TIME'
```

控制台资源清单提供「查看默认加密」，项目 API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/object-buckets/{asset}/encryption?account={account}`。快照只保存配置状态和观测时间。状态为 `aes256`、`sm4`、`kms` 或 `unconfigured`。厂商明确返回缺少加密配置的错误码时，记录为 `unconfigured`。还未观测、资产不可见或观测已失效时返回 404。桶内对象的实际加密状态需按对象核对。

腾讯云需要 `cos:GetBucketEncryption`，阿里云需要 `oss:GetBucketEncryption`，华为云需要 `obs:bucket:GetEncryptionConfiguration`。华为云为读取配置申请仅限目标桶的临时凭据。目标沙箱需验证阿里云配置响应的实际状态码和正文，读取算法需要完整 XML。 [腾讯云 COS](https://cloud.tencent.com/document/product/436/40137) · [阿里云 OSS](https://help.aliyun.com/zh/oss/developer-reference/getbucketencryption) · [华为云 OBS](https://support.huaweicloud.com/api-obs/obs_04_0063.html)

## 启用对象桶默认加密

资源清单的「查看默认加密」为有执行权限的成员显示「申请启用默认加密」。申请只接受已盘点、已归属且观测为 `unconfigured` 的桶。目标固定为厂商托管的 AES256，仅作用于后续上传。已有对象及 KMS、SM4 等既有配置保持原样。

`POST /v1/tenants/{tenant}/projects/{project}/object-buckets/encryption` 接收 `account` 和含创建时间的 `asset_id`。请求携带 `Idempotency-Key` 和桶归属版本的 `If-Match`。受理即返回待独立审批的操作。

```sh
cloud-manager operations enable-bucket-encryption TENANT PROJECT --idempotency-key REQUEST_KEY --if-match REVISION < request.json
```

应用迁移 `0164_bucket_encryption_enable` 并升级 API 和 Worker。派发需要账号启用写入，并开启 Worker 私有配置 `allow_bucket_encryption_enable`。此开关默认为关闭。已设置发布规则的账号须允许 `global` 范围的 `enable-bucket-encryption` 动作。厂商授权包括列举自有桶、读取默认加密，以及目标桶的 `cos:PutBucketEncryption`、`oss:PutBucketEncryption` 或 `obs:bucket:PutEncryptionConfiguration`。华为云从 IAM 申请限制到目标桶和单一动作的临时凭据。 [腾讯云 COS](https://cloud.tencent.com/document/product/436/40136) · [阿里云 OSS](https://help.aliyun.com/en/oss/developer-reference/putbucketencryption) · [华为云 OBS](https://support.huaweicloud.com/api-obs/obs_04_0062.html)

Worker 在审批后重读远端状态和创建时间，沿用版本控制的最终写入复核，最多发送一次配置写入。厂商接口按桶名寻址，使用平台整改期间需协调外部写入和同名重建。回执丢失后继续只读对账。证据不足时保留待复核和同桶互斥。确认远端为 AES256 后，在同一事务中更新防护报告使用的观测、操作终态和发件箱。较晚开始的定时观测优先保留。

## 定时采集对象桶配置

执行 `cloud-manager migrate` 应用 `0145_bucket_setting_schedules`。升级所有普通盘点控制器后，项目管理员可为腾讯云、阿里云和华为云账号分别登记「对象桶默认加密」与「对象桶版本控制」。计划使用 `global` 范围，并从 `object-bucket` 盘点已发现且当前有效的资产中选择桶。账号仍需具有对应配置的只读权限。

```sh
cloud-manager cloud-accounts schedule-add TENANT PROJECT ACCOUNT <<'JSON'
{"region":"global","kind":"object-bucket-encryption","interval_seconds":3600,"enabled":true}
JSON
```

版本控制使用 `kind=object-bucket-versioning`。一批最多读取 16 个桶，前后分别用账号清单核对桶创建批次与实际地域。批次间释放账号租约，约 5 秒后可继续领取。扫完当前范围后按配置间隔开始新一轮。单桶拒绝或身份无法确认时保留其原观测，下一轮重新尝试。计划列表的 `bucket_batch_rejected` 表示最近提交批次中未更新观测的桶数。可在防护报告查看具体桶的观测覆盖。

遇到限流时，控制器提交已复核的部分，按厂商退避时间冷却整个账号，从未处理的桶续跑。若复核清单失败，保留上一个已提交游标。停用会拦截在途批次，重新启用或立即排队会从已提交游标继续。换用新凭据后从头采集，当前盘点须先完成新代次的扫描。回退控制器前先停用两类计划。配置采集计划归对象桶防护，不计入全量盘点新鲜度。

## 对象桶 ACL

运行 `cloud-manager migrate` 应用 `0267_bucket_acl`。升级 API、盘点控制器和告警进程后，在云账号采集计划中登记 `object-bucket-acl`，地域为 `global`，留空资源 ID。计划沿用桶配置的账号预算、分页续跑和凭据版本校验。回退控制器前先停用并排空 ACL 采集。该计划的覆盖单独计入桶防护报告。

腾讯云、阿里云和华为云读取桶 ACL。采集前后核对同一账号拥有的桶、地域和创建批次。ACL 响应的所有者也须匹配已核验账号。可以读取当前快照，或在已配置厂商凭据的环境手动刷新。

```sh
cloud-manager refresh-tencent-bucket-acl TENANT ACCOUNT BUCKET_ID
cloud-manager refresh-alibaba-bucket-acl TENANT ACCOUNT BUCKET_ID
cloud-manager refresh-huawei-bucket-acl TENANT ACCOUNT BUCKET_ID
cloud-manager assets bucket-acl TENANT PROJECT BUCKET_ID --account ACCOUNT
```

项目 API 路径为 `GET /v1/tenants/{tenant}/projects/{project}/assets/object-buckets/{asset}/acl?account=ACCOUNT`。控制台可从资源清单打开「查看桶 ACL」。快照仅提供状态和采集时间。所有者、受权者和原始厂商响应停留在适配器内。权限不足、未知响应、限流或桶重建会保留上一份有效快照。

状态按发现的最强公开授权分为 `no_public_grant`、`public_read`、`public_write` 和 `public_admin`。公开读取类包括读取桶或读取 ACL，公开管理包括改写 ACL。COS 的所有用户和所有已认证用户组都纳入评估。OSS 映射桶 ACL 的三种预设。OBS 纳入 Everyone 及含通配符的账号授权。桶策略、对象 ACL 和公共访问阻断也会影响实际访问，需要各自的证据。[腾讯云 COS 桶 ACL](https://cloud.tencent.cn/document/product/436/7733) · [阿里云 OSS 桶 ACL](https://www.alibabacloud.com/help/tc/oss/developer-reference/getbucketacl) · [华为云 OBS 桶 ACL](https://support.huaweicloud.com/api-obs/obs_04_0031.html)

## 桶级公共访问阻断

执行 `cloud-manager migrate` 应用 `0268_bucket_public_access_block`，升级 API 与盘点控制器。在 OSS 或 OBS 账号下登记 `object-bucket-public-access-block` 采集计划，地域使用 `global`，留空资源 ID。计划沿用桶配置采集的账号预算、分批续跑和凭据代次校验，不计入全量盘点覆盖。回退控制器前先停用计划并排空在途批次。

OSS 使用签名请求读取桶的单一开关，需要 `oss:GetBucketPublicAccessBlock`。OBS 使用针对同一桶的临时凭据和 `obs:bucket:GetBucketPublicAccessBlock` 读取四个开关。全部开启映射为 `enabled`，全部关闭映射为 `disabled`，OBS 只开启部分时映射为 `partial`。COS 在这项报告中归为 `not_applicable`。权限拒绝、地域接口返回 405、未知响应和桶重建均不刷新观测。 [OSS 桶级读取](https://www.alibabacloud.com/help/en/oss/developer-reference/getbucketpublicaccessblock) · [OBS 桶级读取](https://support.huaweicloud.com/intl/en-us/api-obs/obs_04_0175.html) · [COS 操作清单](https://cloud.tencent.com.cn/document/product/436/10111)

```sh
cloud-manager refresh-alibaba-bucket-public-access-block TENANT ACCOUNT BUCKET_ID
cloud-manager refresh-huawei-bucket-public-access-block TENANT ACCOUNT BUCKET_ID
cloud-manager assets bucket-public-access-block TENANT PROJECT BUCKET_ID --account ACCOUNT
```

项目 API `GET /v1/tenants/{tenant}/projects/{project}/assets/object-buckets/{asset}/public-access-block?account=ACCOUNT` 返回状态和采集时间。控制台的 OSS 和 OBS 桶详情提供相同快照。配置只反映桶级控制，评估实际访问还需核对账号级阻断、桶策略、对象 ACL 和访问点权限。

### 申请启用桶级公共访问阻断

具有操作权限的项目成员可在「资源清单 → 对象桶 → 查看公共访问阻断」提交申请。项目 API 为 `POST /v1/tenants/{tenant}/projects/{project}/object-buckets/public-access-block`。请求携带 `Idempotency-Key`、归属版本 `If-Match` 和已观测的当前状态。OSS 接受 `disabled`，OBS 接受 `disabled` 或 `partial`。OSS 开启桶级开关，OBS 同时开启四项阻断。提交前应核对依赖公开授权的访问链路，启用后这类访问可能中断。 [OSS 桶级写入](https://www.alibabacloud.com/help/en/oss/developer-reference/putbucketpublicaccessblock) · [OBS 桶级写入](https://support.huaweicloud.com/intl/en-us/api-obs/obs_04_0174.html)

```sh
cloud-manager operations enable-bucket-public-access-block TENANT PROJECT \
  --idempotency-key KEY --if-match 3 <<'JSON'
{"account":"ACCOUNT","asset_id":"BUCKET@2025-01-01T00:00:00Z","current_state":"disabled"}
JSON
```

申请需要独立审批。Worker 发出 PUT 前重新核对桶的创建时间、归属版本和云端当前状态。回执缺失时通过只读续查确认结果，确认后原子更新防护快照和操作事件。

执行 `cloud-manager migrate` 应用 `0281_bucket_public_access_block_enable` 后升级 API 和 Worker。派发需要账号允许写入，并开启默认关闭的 Worker 私有设置 `allow_bucket_public_access_block_enable`。已设置发布规则的账号须允许 `global` 范围内的 `enable-bucket-public-access-block`。授权应覆盖自有桶列表、目标桶的公共访问阻断读取，以及 `oss:PutBucketPublicAccessBlock` 或 `obs:bucket:PutBucketPublicAccessBlock`。OBS 写入使用限定到目标桶和单一动作的 IAM 临时凭据。回退前排空 `cmp.bucket.public-access-block.v1` 队列。

## 对象桶防护报告

控制台「治理 → 对象桶防护」和项目 API `GET /v1/tenants/{tenant}/projects/{project}/governance/bucket-protection` 汇总三家云的桶默认加密、版本控制、ACL、公共访问阻断、源桶复制、生命周期和合规保留。点击桶名可打开带账号和完整资产 ID 筛选的资源清单。报告从本地资产库和已采集快照读取，可按厂商、账号和实际地域筛选。

```sh
cloud-manager governance bucket-protection TENANT PROJECT \
  --provider alibaba-ecs --location cn-hangzhou --finding encryption_unconfigured
```

有效观测窗口默认 86400 秒，可设置 60 至 604800 秒。过期结果保留已知状态和观测时间。资产盘点待确认、凭据不匹配或缺少快照时，对应配置显示为无有效观测。只有有效观测才计入明确未配置默认加密或版本控制未启用，后者包含未开启和已暂停。

`finding` 支持 `inventory_unavailable`、`encryption_unconfigured`、`versioning_inactive`、`acl_public`、`encryption_needs_observation`、`versioning_needs_observation`、`acl_needs_observation`、`public_access_block_incomplete` 和 `public_access_block_needs_observation`，只影响明细。桶级阻断未完全启用需有当期的 `partial` 或 `disabled` 快照。待观测涵盖过期或缺失快照的适用桶。汇总保留当前厂商、账号和地域范围内的全部可见桶。明细按账号和完整资产 ID 续页，默认每页 50 条，最大 100 条。续页时保留筛选项，并将 `next` 传给 `after`。

源桶复制支持 `replication_not_active` 和 `replication_needs_observation`。未运行筛选匹配当期状态为未配置、停用或转换中的桶。生命周期支持 `lifecycle_expiration_configured` 和 `lifecycle_needs_observation`。明细中的 `expiration_configured` 表示已启用规则配置了当前对象或历史版本过期。合规保留支持 `retention_unconfigured`、`retention_pending_lock` 和 `retention_needs_observation`，汇总关注数合计当期未配置与待锁定的桶。上述筛选帮助定位需要核对的配置，是否要求某项防护由项目政策决定。逐桶核验请使用对应的配置详情。

## 对象桶防护告警

执行 `cloud-manager migrate`，并升级 API 与 `alert-controller`。对应的采集计划启用后，独立告警进程按项目和账号汇总有效观测。最近 24 小时内确认未配置默认加密会触发 `bucket_encryption_unconfigured`。确认版本控制未开启或已暂停会触发 `bucket_versioning_inactive`。确认桶 ACL 存在公开授权会触发 `bucket_acl_public`。每个项目、账号和规则最多有一条活动告警，多个桶命中时合并。

项目成员可在「项目告警」查看，并从详情打开按账号和关注项筛选的防护报告。只有归属当前项目的桶参与其告警计算，单纯共享账号不会复制告警。已有告警在相关桶的有效观测全部显示防护正常后关闭。缺少快照、快照过期、凭据换代、账号暂不可读或桶待确认时保留该告警。停用对应计划或全部相关桶移出项目范围时结束监控并关闭相应告警。管理员可确认告警。触发、确认与恢复写入审计，已订阅项目告警的接收端可收到触发和恢复通知。

应用 `0282_bucket_public_access_block_alerts` 后，OSS 和 OBS 已启用的桶级阻断采集计划会参与告警评估。最近 24 小时内确认桶级设置为 `disabled` 或 `partial` 时触发 `bucket_public_access_block_incomplete`，供项目成员打开对应的防护报告和整改入口。告警描述桶级配置。匿名访问是否成立仍取决于其他访问控制。

应用 `0370_bucket_data_protection_alerts` 后升级 API 和 `alert-controller`。项目管理员可以在源桶复制、生命周期或合规保留采集计划上启用「发现配置时发出项目告警」，也可通过创建或修改计划时设置 `alert_on_finding: true`。现有计划默认为关闭，修改计划时省略该字段保留既有值。开关和计划启用状态都生效时，最近 24 小时的有效观测按账号汇总。开关变化写入项目审计。

```sh
cloud-manager cloud-accounts schedule-change TENANT PROJECT ACCOUNT SCHEDULE_ID REVISION <<'JSON'
{"interval_seconds":3600,"enabled":true,"alert_on_finding":true}
JSON
```

| 规则 | 发出通知时的配置 | 防护报告筛选 |
|---|---|---|
| `bucket_replication_not_active` | 源桶复制未配置、停用或转换中 | `replication_not_active` |
| `bucket_lifecycle_expiration_configured` | 已启用规则配置了当前对象或历史版本过期 | `lifecycle_expiration_configured` |
| `bucket_retention_incomplete` | 合规保留未配置或桶级保留待锁定 | `retention_incomplete` |

同项目、账号和规则只保留一条活动告警。所有受监控桶的有效观测均不再命中时，告警按 `aligned` 恢复。过期、缺失、地域错配、待确认和旧凭据下的观测保留活动告警。停用计划、关闭开关或全部相关资产移出项目范围时，告警按 `monitoring_ended` 结束。恢复和结束会写入事务通知。可通过 `cloud-manager alerts list TENANT PROJECT --rule bucket_retention_incomplete --status all` 查看历史。

当账号下归属该项目的相关桶均有新鲜的 `enabled` 观测时，以 `aligned` 结案。计划停用或项目下已无相关桶时，以 `monitoring_ended` 结案。告警详情和结案 Webhook 均包含 `resolution_reason`，便于接收端区分两个结果。重新发现问题会创建新告警。

```sh
cloud-manager alerts list TENANT PROJECT --rule bucket_encryption_unconfigured
cloud-manager alerts list TENANT PROJECT --rule bucket_versioning_inactive --status all
cloud-manager alerts list TENANT PROJECT --rule bucket_public_access_block_incomplete --status all
```

## 托管数据库盘点

执行 `cloud-manager migrate` 后，用已核验的云账号按地域扫描 `database-instance`。定时控制器使用同一资源类型和账号配置。

```bash
cloud-manager scan-tencent tenant-id account-id ap-guangzhou database-instance
cloud-manager scan-alibaba tenant-id account-id cn-hangzhou database-instance
cloud-manager scan-huawei tenant-id account-id cn-north-4 database-instance
```

| 厂商 | 盘点范围与权限 |
|---|---|
| 腾讯云 | 云数据库 MySQL、PostgreSQL、SQL Server。一个地域的盘点顺序读取三个产品，完整盘点需要相应的三项 `DescribeDBInstances` 权限。[MySQL](https://cloud.tencent.com/document/api/236/15872) · [PostgreSQL](https://cloud.tencent.com/document/product/409/16773) · [SQL Server](https://cloud.tencent.com/document/api/238/19969) |
| 阿里云 | ApsaraDB RDS 实例，使用地域接入点和 `rds:DescribeDBInstances`。[API](https://www.alibabacloud.com/help/en/rds/developer-reference/api-rds-2014-08-15-describedbinstances) · [接入点](https://www.alibabacloud.com/help/zh/rds/developer-reference/api-rds-2014-08-15-endpoint) |
| 华为云 | IAM 项目内的云数据库 RDS v3 实例，使用 `rds:instance:listAll` 或相应角色策略的列表权限。[API](https://support.huaweicloud.com/api-rds/rds_01_0004.html) |

在控制台选择“托管数据库”，或在项目资产、差异、拓扑和 CSV 导出接口传 `kind=database-instance`。资产响应的数据库字段为 `database_instance`，包含产品、引擎和已知版本。资产和历史支持按这些字段搜索，已纳管且可见的 VPC 在拓扑中显示。连接地址、登录账号和厂商响应中的连接配置不进入库存。CSV 增加 `product`、`engine` 和 `engine_version` 三列。

限流或临时请求失败时可从已提交的检查点续跑。续页总数变化会使游标失效，下次扫描从头开始。已完成全量盘点中的缺失实例会显示为待确认。追加精确实例 ID 进行缺失复核，只有同作用域的完整空结果才会移除本地资产。

```bash
cloud-manager scan-alibaba tenant-id account-id cn-hangzhou database-instance rm-example
```

使用签名 TLS 夹具及 PostgreSQL 验证了三家盘点链路。真实厂商地域支持、IAM 和限流仍需沙箱验证。

## 托管数据库备份盘点

应用迁移 `0167_database_backups`。先盘点数据库实例，再由运维使用对应厂商的私有凭据刷新该实例。备份采集使用最近 30 天的固定查询窗口，逐页确认返回数量与作用域。单次最多 5,000 条，限流、重复页和响应不完整时保留上一次完整快照。

```sh
cloud-manager refresh-tencent-database-backups TENANT ACCOUNT REGION ASSET_ID
cloud-manager refresh-alibaba-database-backups TENANT ACCOUNT REGION ASSET_ID
cloud-manager refresh-huawei-database-backups TENANT ACCOUNT REGION ASSET_ID
cloud-manager assets database-backups TENANT PROJECT ASSET_ID --account ACCOUNT --region REGION
```

| 厂商 | 采集产品与权限 |
|---|---|
| 腾讯云 | MySQL 和 SQL Server 使用各自的 `DescribeBackups`。PostgreSQL 使用 `DescribeBaseBackups`。凭据还需可精确查询同一实例。 [MySQL](https://cloud.tencent.com/document/api/236/15842) · [PostgreSQL](https://intl.cloud.tencent.com/document/product/409/54343) · [SQL Server](https://cloud.tencent.com/document/product/238/19943) |
| 阿里云 | RDS MySQL、PostgreSQL、SQL Server 和 MariaDB 支持 `rds:DescribeBackups`，还需实例查询权限。 [DescribeBackups](https://help.aliyun.com/zh/rds/developer-reference/api-rds-2014-08-15-describebackups) |
| 华为云 | RDS MySQL、PostgreSQL 和 SQL Server 支持 `rds:backup:list`，还需实例查询权限。 [ListBackups](https://support.huaweicloud.com/api-rds/rds_09_0005.html) |

腾讯云无偏移的时间默认按北京时间解释。实例使用其他时区时，在腾讯云私有配置的 `database_backup_time_zones` 对象里以实例 ID 指定 IANA 时区，例如 `{"mssql-example":"UTC"}`。显式带偏移的时间按厂商响应转换为 UTC。大小按厂商单位归一为字节，并以十进制字符串返回。

有权查看该资产的项目成员可在资源清单点击「查看备份」，也可调用 `GET /v1/tenants/{tenant}/projects/{project}/assets/databases/{asset}/backups`。查询使用 `account`、`region` 和可选的 `limit`。续页携带上一页的 `next_offset` 和 `observed_at`，以 `offset`、`observed_at` 传入。CLI 对应 `--offset` 和 `--observed-at`。观测被更新时返回 409，重新读取首页。没有有效快照返回 404，完整采集结果为空时返回空列表。

仅存储备份 ID、状态、类型、方式、时间、大小及已知的备份范围和格式。签名下载链接、备份名和库名均在采集时丢弃。快照显示的是查询时可见的备份元数据，恢复前仍需核对厂商的有效备份和实际可恢复范围。

腾讯云 SQL Server 备份记录根据厂商声明返回可选的 `scope`（`instance` 或 `database_set`）和 `format`（`package` 或 `per_database`），控制台显示对应范围和格式。仅同地域、在查询窗口内完成、使用有效原生数字 ID 的整实例打包备份标记 `recovery_eligible`。单库备份组保留原有 `group-` 展示标识。字段缺失的旧快照仍可读，刷新后才取得厂商证据。 [备份字段](https://cloud.tencent.com/document/product/238/19976#Backup) · [备份集恢复](https://cloud.tencent.com/document/product/238/19950)

## 华为云 RDS 手动全量备份

执行 `cloud-manager migrate` 后升级 API 和 Worker。将账号设为可写，并在 Worker 私有凭据配置中启用 `"allow_database_backup": true`。按账号和地域设置写入发布规则时，允许 `create-database-backup`。厂商账号需要读取实例、创建备份和读取备份列表的权限。覆盖 MySQL、PostgreSQL 和 SQL Server 的单机及主备实例。SQL Server 申请省略数据库列表，全量备份覆盖用户数据库。含单库列表的结果会转待复核。 [查询实例](https://support.huaweicloud.com/api-rds/rds_01_0004.html) · [创建手动备份](https://support.huaweicloud.com/api-rds/rds_09_0004.html) · [查询备份](https://support.huaweicloud.com/api-rds/rds_09_0005.html) · [SQL Server 备份范围](https://support.huaweicloud.com/intl/zh-cn/usermanual-rds-mssql/rds_11_0010.html)

操作员可以从资源清单提交，也可调用 `POST /v1/tenants/{tenant}/projects/{project}/databases/backups`。用 `If-Match` 固定实例归属版本，并用 `Idempotency-Key` 重放同一申请。

```sh
cloud-manager operations create-database-backup TENANT PROJECT --idempotency-key KEY --if-match 1 <<'JSON'
{"account":"ACCOUNT","region":"cn-north-4","asset_id":"97000000000040008000000000000001in01"}
JSON
```

独立审批通过后，Worker 复核目标实例并提交一次整实例备份。备份名称由平台生成。收到回执时按备份 ID 核对，回执丢失时按专属名称和派发时间核对唯一匹配。账本保存已确认的备份 ID，并在同一事务中写入操作终态事件。定时或手动盘点会将备份纳入备份快照。出现歧义可由审批人发起只读续查。回退前排空 `cmp.database-backup.huawei.v1`。

## 阿里云 RDS 手动全量备份

执行 `cloud-manager migrate` 后升级 API 和 Worker。阿里云 MySQL、PostgreSQL、SQL Server 和 MariaDB 主实例使用同一项目 API、CLI、控制台及独立审批流程，复用默认关闭的 `allow_database_backup`。账号需启用写入，适用的发布规则须允许 `create-database-backup`。最小授权覆盖 `rds:DescribeDBInstanceAttribute`、`rds:CreateBackup`、`rds:DescribeBackupTasks` 与 `rds:DescribeBackups`。 [查询实例](https://www.alibabacloud.com/help/en/rds/developer-reference/api-rds-2014-08-15-describedbinstanceattribute) · [创建备份](https://help.aliyun.com/zh/rds/apsaradb-rds-for-mysql/api-rds-2014-08-15-createbackup-mysql)

Worker 按读取到的存储类型为 MySQL、PostgreSQL 和 SQL Server 选择本地 SSD 物理备份或云盘快照。SQL Server 物理备份显式提交 `BackupStrategy=instance` 和 `BackupType=FullBackup`。MariaDB 请求按厂商协议传 `BackupMethod=Physical`，账本和只读对账使用实际的 `Snapshot` 方式。 [SQL Server 备份方式](https://www.alibabacloud.com/help/en/rds/apsaradb-rds-for-sql-server/back-up-an-apsaradb-rds-for-sql-server-instance) · [MariaDB 备份方式](https://www.alibabacloud.com/help/en/rds/apsaradb-rds-for-mariadb/back-up-an-apsaradb-rds-for-mariadb-instance)

账本分别记录厂商请求 ID、备份任务 ID 和已确认的备份集 ID。Worker 先按源实例和任务 ID 查询完成状态，再按备份集 ID 核对源实例、引擎、手动全量类型、备份方式、时间及可用状态。持久化任务 ID 后，审批人可在关闭写入开关的情况下只读续查。回执完全丢失会转待复核，由审批人核实厂商结果并记录证据。回退前排空 `cmp.database-backup.alibaba.v1`。 [查询备份任务](https://www.alibabacloud.com/help/en/rds/api-query-backup-tasks) · [查询备份集](https://www.alibabacloud.com/help/en/rds/developer-reference/api-rds-2014-08-15-describebackups)

阿里云 SQL Server、MariaDB 和华为云 SQL Server 需要迁移 `0286_rds_database_backup_engines`。这三种能力使用独立队列 `cmp.database-backup.rds.v2`，首次轮询预算约 150 分钟。升级时先迁移，再部署 API 和处理长任务的 Worker。回退时暂停新申请并排空该队列。

## 腾讯云数据库手动全量备份

执行 `cloud-manager migrate` 应用 `0285_tencent_database_backup_creation` 后，再升级 API 和 Worker。项目 API、CLI、控制台和独立审批复用统一备份流程。账号须启用写入，Worker 私有配置须启用默认关闭的 `allow_database_backup`，生效的写入发布规则须允许 `create-database-backup`。

| 产品 | 派发前检查和备份方式 | 读取证据所需权限 |
|---|---|---|
| MySQL | 核对主实例、运行状态及规格。通用型、独享型、经济型使用整实例逻辑备份，基础版及已识别的云盘规格使用快照。 | `cdb:DescribeDBInstances`、`cdb:CreateBackup`、`cdb:DescribeBackups`。 [创建备份](https://cloud.tencent.com/document/api/236/15844) · [备份列表](https://cloud.tencent.com/document/product/236/15842) |
| PostgreSQL | 核对运行中的 PostgreSQL 主实例，创建实例物理备份。 | `postgres:DescribeDBInstances`、`postgres:CreateBaseBackup`、`postgres:DescribeBaseBackups`。 [创建备份](https://cloud.tencent.com/document/api/409/89028) · [备份列表](https://cloud.tencent.com/document/api/409/89022) |
| SQL Server | 核对运行中的主实例及打包备份配置。提交整实例打包备份，沿用实例的自动备份保留策略。 | `sqlserver:DescribeDBInstances`、`sqlserver:CreateBackup`、`sqlserver:DescribeBackupByFlowId`。 [创建备份](https://cloud.tencent.com/document/product/238/19946) · [查询流程备份](https://www.tencentcloud.com/document/product/238/72780) |

MySQL 保存厂商返回的任务 ID，按实例、地域、时间范围和平台生成的别名核对唯一的手动全量备份，单独记录备份文件 ID。PostgreSQL 保存原生备份集 ID，按该 ID 和源实例只读查询，并核验手动、物理及完成状态。SQL Server 按流程 ID 和源实例查询，再校验平台生成的名称、整实例策略、手动方式及终态。对于厂商无时区的时间字段，默认按 UTC+08 解释，也可按实例配置 `database_backup_time_zones`。

Worker 默认每 15 秒复查一次，首次轮询预算覆盖约 150 分钟。派发回执完整时，审批人可以在写入冻结期间发起只读续查。回执缺失时，操作进入待复核，审批人可在厂商侧核对并登记证据。回退前应暂停新申请并排空 `cmp.database-backup.tencent.v1`。真实沙箱应验证目标地域的 CAM 权限、备份类型和时间字段、对账结果及实际数据恢复。

三云手动全量备份成功后，可用 `verify-database-backup` 独立只读核对账本确认的同一份备份，供操作放量签验。操作详情的 `database_backup_intent` 提供受理时的资产归属和凭据代次。 [备份发布验收](../acceptance/database-backup.md)

## 托管数据库可恢复时间

应用迁移 `0168_database_restore_windows`。运维对已盘点实例单独刷新可恢复时间，采集前后均点查同一实例并核对产品与引擎。凭据轮换会使旧快照不可见。限流、结果不完整或迟到采集均不会覆盖最近一次完整结果。

```sh
cloud-manager refresh-tencent-database-restore-windows TENANT ACCOUNT REGION ASSET_ID
cloud-manager refresh-alibaba-database-restore-windows TENANT ACCOUNT REGION ASSET_ID
cloud-manager refresh-huawei-database-restore-windows TENANT ACCOUNT REGION ASSET_ID
cloud-manager assets database-restore-windows TENANT PROJECT ASSET_ID --account ACCOUNT --region REGION
```

| 产品 | 厂商接口与时间解释 |
|---|---|
| 腾讯云 MySQL | 使用 `DescribeRollbackRangeTime`。未带偏移的时间默认按北京时间解析，可通过 `database_backup_time_zones` 指定实例时区。 [接口](https://cloud.tencent.com/document/product/236/18726) |
| 腾讯云 PostgreSQL | 使用 `DescribeAvailableRecoveryTime`，其时间固定为 UTC+8。 [接口](https://cloud.tencent.com/document/api/409/68070) |
| 腾讯云 SQL Server | 使用 `DescribeRestoreTimeRange` 查询源实例窗口，响应范围为 `source_instance`。未带偏移的时间使用上述腾讯云实例时区配置。恢复到已有实例时，Worker 会另行核对所选目标和该时点的可恢复库清单。 [接口](https://cloud.tencent.cn/document/api/238/105136) |
| 阿里云 RDS | MySQL、PostgreSQL 和 MariaDB 使用 `rds:DescribeLocalAvailableRecoveryTime`。阿里云 RDS SQL Server 保留备份元数据查询，当前无此恢复窗口入口。 [接口](https://help.aliyun.com/zh/rds/developer-reference/api-rds-2014-08-15-describelocalavailablerecoverytime) |
| 华为云 RDS | MySQL、PostgreSQL 和 SQL Server 使用 `rds:instance:getRestoreTime`。厂商返回的 UTC 毫秒时间戳保持原有精度。 [接口](https://support.huaweicloud.com/api-rds/rds_09_0011.html) |

项目成员可点击「查看可恢复时间」，或调用 `GET /v1/tenants/{tenant}/projects/{project}/assets/databases/{asset}/restore-windows?account=ACCOUNT&region=REGION`。返回快照时间、厂商报告范围和按起始时间排序的 UTC 时间窗，最多 512 段。厂商报告的间隔原样保留。无有效快照或不可见返回 404，明确报告无可恢复时间时返回 200 和空数组。该入口用于恢复规划，实际恢复需在目标云环境核验产品、目标与授权。

## 项目数据库恢复保障报表

应用 `0171_database_protection` 后，项目成员可从「治理 → 数据库恢复保障」查看三家优先云的数据库备份与恢复窗口。API 路径为 `GET /v1/tenants/{tenant}/projects/{project}/governance/database-protection`。报表分别判断观测是否超过 `window_seconds`，以及最近可用备份的起始时间、最近可恢复时间是否超过 `max_age_seconds`，两项默认均为 86400 秒。缺失、过期、证据过旧和厂商产品不支持分别统计。恢复窗口可能标记为仅能回档到源实例。

汇总和明细使用同一 PostgreSQL 快照。厂商、账号和地域影响汇总与明细，关注项和游标只影响明细。项目可查看有权读取的数据库，计划运行状态只向账号归属项目展示。凭据轮换后旧观测退出报表。迁移回填最近备份与窗口时间，旧版采集器写入时也会同步更新时间。

```sh
cloud-manager governance database-protection TENANT PROJECT \
  --provider tencent-cvm --region ap-guangzhou --finding recovery_attention \
  --window-seconds 86400 --max-age-seconds 86400
```

## 数据库恢复保障告警

先运行 `migrate` 应用 `0172_database_protection_alerts`，再升级 API 和 `alert-controller`。评估器按数据库归属项目处理已启用的备份和恢复窗口采集计划。两项规则各自要求当前凭据的观测在 24 小时内，并检查最新可用备份的起始时间或恢复窗口末端是否在过去 24 小时内。确定无证据或证据过旧时触发，过期观测、待确认资产和凭据轮换期间保留已有告警。取得新鲜的健康证据、计划停用或资产离开当前项目后，评估器会关闭相应告警。

告警主体为 `账号/地域/实例 ID`。同一规则对同一主体最多保留一条未恢复告警。控制台可按规则筛选，并从详情打开对应账号和地域的恢复保障报表。告警事件沿用项目 Webhook 的 `include_alerts` 订阅。

## 华为云 RDS MySQL 时间点恢复到新实例

应用迁移 `0169_database_recovery`。项目操作员从可恢复时间详情发起申请，或调用 `POST /v1/tenants/{tenant}/projects/{project}/databases/recover`。申请固定源实例归属版本、观测快照、UTC 恢复点、目标名称和放置参数。恢复点必须落在一个连续时间段内。独立审批和适用的变更工单通过后，Worker 重新向厂商核对恢复点和可用区中的单机规格。

Worker 在华为云私有配置中通过 `huawei_database_recovery_placements` 按地域设置允许的目标，未配置的地域关闭恢复派发。每项包含 `vpc_id`、`subnet_id`、`security_group_id`、`zone`、`flavor`、`storage_type` 和 `storage_gib`。目标 VPC 须与源实例不同，子网字段使用网络 ID。VPC、子网和安全组必须在同一项目和账号下有效盘点，提交与派发均核对归属。运维在启用前需验收目标子网和安全组的隔离。当前支持同地域的按需单机和 `CLOUDSSD`，申请参数须和 Worker 配置一致。

```bash
cloud-manager operations recover-database-instance TENANT PROJECT \
  --idempotency-key recovery-001 --if-match 1 < request.json
```

```json
{
  "account": "huawei-rds-lab",
  "region": "cn-north-4",
  "source_id": "97000000000040008000000000000001in01",
  "observed_at": "2026-11-28T02:00:00.123456Z",
  "restore_time": "2026-11-28T01:50:02.125Z",
  "name": "isolated-restore-test",
  "vpc_id": "70000000-0000-4000-8000-000000000012",
  "subnet_id": "70000000-0000-4000-8000-000000000013",
  "security_group_id": "70000000-0000-4000-8000-000000000014",
  "zone": "cn-north-4a",
  "flavor": "rds.mysql.s1.large",
  "storage_type": "CLOUDSSD",
  "storage_gib": 40
}
```

派发只执行一次，保持源实例的磁盘加密密钥配置。Worker 保存厂商任务和目标实例 ID，对账验证任务终态、目标网络、规格、容量、加密与无公网地址，再同事务登记项目归属、操作审计和终态发件箱。响应丢失时进入待复核。已保存完整回执的操作可由独立审批人只读续查。权限和响应字段见 [CreateRestoreInstance](https://support.huaweicloud.com/api-rds/rds_09_0008.html)、[ListFlavors](https://support.huaweicloud.com/api-rds/rds_06_0002.html) 和 [ListInstances](https://support.huaweicloud.com/api-rds/rds_01_0004.html)。

## 阿里云 RDS MySQL 时间点恢复到新实例

阿里云使用相同的项目 API、CLI 和审批流程。当前覆盖同地域的 MySQL 基础版主实例与 ESSD PL1，目标使用按量付费和释放保护。通过 Worker 私有配置 `alibaba_database_recovery_placements` 按地域启用，配置字段包括 `vpc_id`、`subnet_id`、`zone`、`flavor`、`storage_type` 和 `storage_gib`。提交中 `storage_type` 为 `cloud_essd`，`security_group_id` 省略。目标 VPC 与源实例不同，vSwitch 必须属于目标 VPC 和申请的可用区。目标保留源规格，容量不得小于源实例。恢复点使用精确到秒的 UTC 时间。 [CloneDBInstance](https://help.aliyun.com/zh/rds/developer-reference/api-rds-2014-08-15-clonedbinstance)

阿里云会继承源实例的白名单。派发前核对源连接地址均为私网、无附加 ECS 安全组、白名单仅含私网或回环地址，并核对 TDE 关闭及云盘加密状态明确。启用 RDS 服务密钥加密的 ESSD 克隆会校验目标使用同一服务密钥。当前受理范围不含客户密钥和 TDE。 [MySQL 整实例恢复](https://help.aliyun.com/en/rds/apsaradb-rds-for-mysql/restore-full-data-of-an-apsaradb-rds-for-mysql-instance) · [云盘加密](https://help.aliyun.com/zh/rds/apsaradb-rds-for-mysql/configure-the-disk-encryption-feature-for-an-apsaradb-rds-for-mysql-instance/)

派发使用持久操作 ID 作为 `ClientToken`。对账按厂商返回的新实例 ID 精确查询，核对地域、实例状态、计费、放置、规格、容量、释放保护、私网端点、白名单和磁盘加密。回执不完整时进入待复核，完整回执可由独立审批人只读续查。启用前须在实际地域核验 IAM 权限、VPC 隔离、计费及恢复的数据。 [实例详情](https://help.aliyun.com/en/rds/developer-reference/api-rds-2014-08-15-describedbinstanceattribute) · [连接地址](https://help.aliyun.com/zh/rds/developer-reference/api-rds-2014-08-15-describedbinstancenetinfo)

## 阿里云 RDS PostgreSQL 恢复到新实例

应用 `0290_alibaba_postgres_recovery` 后升级 API 和 Worker。基础版和高可用版主实例可从同地域可用的全量快照恢复。高可用版启用日志备份后，可在厂商返回的窗口内按 UTC 时间点恢复，精确到秒。申请填写 `engine: postgresql`，沿用项目恢复 API、CLI 和独立审批。选择备份集前需刷新备份快照。 [PostgreSQL 恢复说明](https://www.alibabacloud.com/help/en/rds/apsaradb-rds-for-postgresql/restore-data-of-an-apsaradb-rds-for-postgresql-instance)

Worker 私有配置 `alibaba_postgres_recovery_placements` 按地域固定 `vpc_id`、`subnet_id`、`zone`、`flavor`、`storage_type` 和 `storage_gib`。目标为同账号、同地域且不同于源 VPC 的按量付费实例。保留源系列、规格和盘型，容量至少与源实例相同，并按 5 GiB 递增。支持 `cloud_essd`、`cloud_essd2`、`cloud_essd3` 和 `general_essd`。高可用版的主备节点均配置在同一目标可用区和交换机。 [克隆接口](https://www.alibabacloud.com/help/en/rds/developer-reference/api-rds-2014-08-15-clonedbinstance) · [备份说明](https://www.alibabacloud.com/help/en/rds/apsaradb-rds-for-postgresql/back-up-an-apsaradb-rds-for-postgresql-instance)

Worker 在派发前实时核对恢复来源、交换机归属和源加密状态。当前支持关闭 TDE 的实例，云盘若使用服务密钥则核对目标使用同一密钥。对账检查厂商回执、版本、私网访问、白名单、释放保护和主备放置，再登记资产归属和终态事件。回执丢失转人工处理，完整回执支持只读续查。回退前暂停新申请，由支持 `cmp.database-recovery.alibaba-postgresql.v1` 的 Worker 处理剩余任务。 [实例属性](https://www.alibabacloud.com/help/en/rds/developer-reference/api-rds-2014-08-15-describedbinstanceattribute) · [云盘加密](https://www.alibabacloud.com/help/en/rds/apsaradb-rds-for-postgresql/configure-disk-encryption-for-an-apsaradb-rds-for-postgresql-instance)

## 阿里云 RDS SQL Server 恢复到新实例

应用迁移 `0291_alibaba_sqlserver_recovery` 后升级 API 和 Worker。基础版和同可用区高可用版主实例可按已刷新备份快照中的原始 `backup_id` 恢复。申请填写 `engine: sqlserver`，沿用项目 API、CLI、控制台及独立审批。只接受源实例成功且可用的全量快照，或明确标记为整实例的全量物理备份。现有厂商恢复窗口接口缺少 SQL Server 的可验证证据，当前入口仅接受备份集。 [克隆接口](https://www.alibabacloud.com/help/en/rds/apsaradb-rds-for-sql-server/api-rds-2014-08-15-clonedbinstance-sqlserver) · [备份恢复](https://www.alibabacloud.com/help/en/rds/apsaradb-rds-for-sql-server/restore-the-data-of-an-apsaradb-rds-for-sql-server-instance) · [恢复窗口接口](https://www.alibabacloud.com/help/en/rds/apsaradb-rds-for-sql-server/api-rds-2014-08-15-describelocalavailablerecoverytime-sqlserver)

Worker 私有配置 `alibaba_sqlserver_recovery_placements` 按地域固定目标 VPC、交换机、可用区、规格、盘型和容量。同账号、同地域内选择不同于源的私网 VPC，目标按量计费并开启释放保护。保留源系列、规格及盘型，支持 `cloud_essd`、`cloud_essd2`、`cloud_essd3`、`general_essd`，容量至少与源磁盘相同，按 5 GiB 递增。高可用版的主备节点固定在同一目标可用区及交换机。

Worker 在派发前重新核对备份、交换机、私网访问、白名单、TDE 和磁盘加密。分页核对源库清单，任一用户库处于冷归档或其他非运行状态时暂停恢复。凭据需要读取数据库清单及实例保护配置。对账验证目标版本、时区、排序规则、主备位置、私网访问和磁盘密钥，之后才登记资产和终态事件。有效回执支持只读续查，回执缺失进入人工复核。回退前暂停新申请并由支持 `cmp.database-recovery.alibaba-sqlserver.v1` 的 Worker 处理已入队任务。上线前在真实账号核验 IAM、目标地域计费、隔离与数据可读性。 [数据库清单](https://www.alibabacloud.com/help/en/rds/developer-reference/api-rds-2014-08-15-describedatabases) · [冷归档影响](https://www.alibabacloud.com/help/en/rds/apsaradb-rds-for-sql-server/archive-data-to-an-oss-bucket)

## 腾讯云 MySQL 时间点恢复到新实例

腾讯云 MySQL 使用相同的项目 API、CLI 和独立审批。当前覆盖同地域的本地 SSD 通用型或独享型主实例，目标为单可用区的按量计费双节点实例。源实例须关闭公网和实例加密。Worker 按地域配置 `tencent_database_recovery_placements`，每项固定 `vpc_id`、`subnet_id`、`security_group_id`、`zone`、`flavor`、`storage_type`、`storage_gib`、`cpu` 和 `memory_mib`。申请使用相同字段，`flavor` 为 `UNIVERSAL` 或 `EXCLUSIVE`，`storage_type` 为 `local_ssd`。目标 CPU、内存和容量须分别达到源实例配置，目标 VPC 与源实例不同，子网须属于目标 VPC 和可用区。 [CreateCloneInstance](https://cloud.tencent.com/document/api/236/50424)

提交使用精确到秒的 UTC 恢复点。Worker 以源实例配置的 `database_backup_time_zones` 将时间转换为厂商格式，默认北京时间。时钟回拨产生歧义时拒绝申请。实际派发前复核最新恢复窗口、源状态、加密和目标子网，并调用 `CreateCloneInstance` 的 `DryRun`。预检通过后，携带操作专用标签派发一次。 [恢复时间窗口](https://cloud.tencent.com/document/product/236/18726) · [实例加密信息](https://intl.cloud.tencent.com/zh/document/product/236/36100)

对账在已有任务回执时检查异步结果，并要求操作标签唯一对应的新实例出现在源实例的成功克隆记录中，恢复点完全一致。还要核对无公网、未开启加密、目标计费、规格、可用区、网络和安全组。回执丢失后按同一标签和源实例克隆记录只读核验。缺失或矛盾证据可由独立审批人续查，续查过程中云端写入次数保持不变。验证通过后，事务登记新资产归属和终态事件。启用前在目标地域实测 IAM、VPC 隔离、计费及恢复数据。 [异步任务结果](https://cloud.tencent.com/document/api/236/20410) · [实例列表](https://cloud.tencent.com/document/product/236/15872) · [克隆历史](https://cloud.tencent.com/document/api/236/50423) · [实例安全组](https://cloud.tencent.com/document/api/236/15854)

## 腾讯云 PostgreSQL 恢复到新实例

应用 `0289_tencent_postgres_recovery` 后升级 API 和长任务 Worker。控制台可从可恢复时间列表或备份列表发起独立审批。通过 API 或 CLI 申请时，填写 `engine: postgresql`、`observed_at` 和恢复来源。时间点使用精确到秒的 UTC 时间，由 Worker 转换为北京时间。从备份恢复时指定 `backup_id`，只受理同一主实例未过期的全量物理备份。升级前采集的备份快照需刷新。

腾讯云账号的 Worker 私有配置通过 `tencent_postgres_recovery_placements` 按地域固定目标。每项包含 `vpc_id`、`subnet_id`、`security_group_id`、`zone`、`flavor`、`storage_type`、`storage_gib`、`cpu` 和 `memory_mib`。目标为隔离 VPC 中同可用区的按量付费双节点实例，保留源厂商项目。盘型可选 `PHYSICAL_LOCAL_SSD`、`CLOUD_PREMIUM`、`CLOUD_SSD` 和 `CLOUD_HSSD`，实际规格需可售且满足厂商返回的最低 CPU、内存和容量要求。容量按 10 GiB 递增，内存以 MiB 申报并按 1024 MiB 递增。当前受理未启用透明数据加密的主实例。 [克隆接口](https://cloud.tencent.com/document/api/409/68071) · [克隆最低规格](https://cloud.tencent.com/document/api/409/68068) · [在售规格](https://cloud.tencent.com/document/api/409/89019) · [备份列表](https://intl.cloud.tencent.com/document/product/409/54343) · [实例密钥查询](https://cloud.tencent.com/document/api/409/73069)

派发只执行一次，记录厂商订单编号和目标实例 ID。Worker 核对订单归属、操作标签、版本、规格、计费、私网连接、安全组及删除保护，再在同一事务登记目标及终态事件。证据冲突进入待复核，独立审批人可凭完整回执只读续查。回执丢失时需到厂商侧核查，Worker 不自动重发。回退前暂停新申请，并由支持 `cmp.database-recovery.tencent-postgresql.v1` 的 Worker 处理剩余任务。真实云验收还需比对源与目标数据及隔离边界。 [订单查询](https://cloud.tencent.com/document/product/409/18104) · [实例结构](https://cloud.tencent.com/document/api/409/16778) · [安全组查询](https://cloud.tencent.com/document/api/409/84064)

## 从 MySQL 备份恢复到新实例

应用 `0287_database_recovery_backups`，再升级 API 和长任务 Worker。从「查看备份」选择可恢复的备份集，或使用现有的 `recover-database-instance` CLI 命令。请求填写 `backup_id` 和备份列表返回的 `observed_at`，省略 `restore_time`。接口仍使用源实例归属版本作为 `If-Match`，申请沿用独立审批和隔离 VPC 配置。升级前采集的快照需要刷新，列表中的 `recovery_eligible` 由厂商备份证据产生。

| 厂商 | 可选备份 | 派发和对账 |
|---|---|---|
| 腾讯云 | 本地 SSD MySQL 主实例可用的本地域全量物理备份。 | 发送 `SpecifiedBackupId`，并由只读查询核对异步回执、源实例的备份集克隆记录和目标的操作专用标签。标签绑定本次操作和备份 ID。 [创建克隆](https://cloud.tencent.com/document/api/236/50424) · [克隆记录](https://cloud.tencent.com/document/api/236/50423) |
| 阿里云 | MySQL 基础版 ESSD PL1 主实例可用的全量快照。 | 按源实例和备份 ID 查询 `DescribeBackups`，发送 `BackupId`，按回执核对新实例规格、私网和保护状态。 [查询备份](https://www.alibabacloud.com/help/en/rds/developer-reference/api-rds-2014-08-15-describebackups) · [克隆](https://www.alibabacloud.com/help/en/rds/developer-reference/api-rds-2014-08-15-clonedbinstance) |
| 华为云 | 同 IAM 项目中已完成的自动或手动 MySQL 全量备份。 | 按源实例和备份 ID 读取 `ListBackups`，发送 `restore_point.type=backup` 和 `backup_id`，核对厂商任务及目标实例。 [查询备份](https://support.huaweicloud.com/api-rds/rds_09_0005.html) · [恢复到新实例](https://support.huaweicloud.com/api-rds/rds_09_0008.html) |

派发前再次核对最新备份快照和厂商可用性。仅提交一次写入，完成对账后才登记目标实例。三家厂商的备份集恢复都要求保留派发回执，丢失时进入待复核。回退前暂停新申请并排空 `cmp.database-recovery.backup.v1`。目标地域启用前需要实际恢复数据并核对源数据、目标数据和隔离边界。

## 腾讯云 SQL Server 恢复到已有实例

应用 `0292_tencent_sqlserver_recovery` 和 `0293_tencent_sqlserver_point_recovery` 后升级 API 和 Worker。控制台可从合格的整实例打包备份或源实例的可恢复时间窗口发起申请。API 和 CLI 沿用 `recover-database-instance`，申请提交 `account`、`region`、`source_id`、`engine: sqlserver`、`observed_at`、`destination_id` 和 `destination_revision`，并提供 `backup_id` 或精确到秒的 `restore_time`。时间点用带时区的 RFC 3339，`observed_at` 对应选中的备份或窗口快照。`If-Match` 使用源实例的归属版本。已有目标模式省略新实例名和放置字段。源、目标须属同一项目、账号及地域。独立审批前后均保留源、目标，防止并发写入或归属变更。 [同地域回档](https://intl.cloud.tencent.com/zh/document/product/238/55306)

Worker 私有凭据配置的 `tencent_sqlserver_recovery_targets` 以目标实例 ID 为键。每项填写 `region`、`vpc_id`、`subnet_id`、`security_group_id`。源与目标须在不同 VPC，产品架构、引擎版本、磁盘类型相同，目标容量至少与源一致，且目标没有用户数据库。预检实时核对实例、备份、子网、磁盘加密、TDE 和目标安全组。目标仅绑定配置中的安全组，入站规则须全部拒绝。申请阶段的本地盘点无法代替厂商预检。 [实例属性](https://cloud.tencent.com/document/product/238/90299) · [安全组详情](https://cloud.tencent.com/document/product/238/46812)

备份恢复通过 `RestoreInstance`，时间点恢复通过 `RollbackInstance`，两条路径都使用非覆盖模式。时间点派发前用源实例和实际目标实例查询厂商窗口，确认所选时间仍在该目标可用范围内。整库恢复还核对该点可恢复库与源上现有用户库完全一致。库名绑定所选时间和完整清单的摘要，防止对账时用变动过的清单确认旧操作。Worker 用原生流程 ID 核对源、目标、地域、任务类型、所选时间和恢复后的库集合。 [目标时间窗口](https://intl.cloud.tencent.com/zh/document/api/238/66346) · [回档数据库查询](https://cloud.tencent.com/document/product/238/101742) · [按时间点恢复](https://cloud.tencent.com/document/product/238/19949) · [按备份集恢复](https://cloud.tencent.com/document/product/238/19950) · [回档任务列表](https://cloud.tencent.com/document/product/238/101741)

应用 `0294_tencent_sqlserver_selected_recovery` 并升级 API 和 Worker 后，打包备份和时间点都可按库恢复。控制台选择“指定数据库”后每行输入一个源库名称，API 和 CLI 在原请求中增加 `database_names` 数组。填写 1 至 32 个互不重复的精确库名，请求正文上限为 4096 字节。省略字段表示恢复全部库，空数组或 `null` 会被拒绝。选择顺序不影响幂等重放，修改所选库须使用新的幂等键并重新审批。申请保存所填库名，供有权限的项目成员和审批人核对。

按库派发前核对厂商的恢复清单，任一所选库缺失即停止。按时间点向厂商发送所选 `DBs` 和重命名映射，按备份只发送重命名映射。目标库名绑定审批名单和恢复来源，完成后核对目标上的实际库集合。只读续查使用已批准的固定名单，源端恢复清单的变化不会改写预期结果。所填名单外的源库名和厂商生成的目标库名仅用于预检和对账。 [回档数据库查询](https://cloud.tencent.com/document/product/238/101742) · [按备份集恢复](https://cloud.tencent.com/document/product/238/19950)

应用 `0295_tencent_sqlserver_file_recovery` 并升级 API、Worker 和盘点进程，刷新备份快照后可从单库文件恢复。控制台从就绪备份组发起申请，填写腾讯云备份文件明细中的文件 ID 和准确源库名。API 和 CLI 提交快照内的 `group-*` 作为 `backup_id`，数字文件 ID 以字符串 `backup_file_id` 传入，`database_names` 只填所选库。省略 `restore_time`。在厂商端用源实例和原生备份组 ID 查询文件明细，平台只保留申请中的组、文件 ID 和库名。 [查询备份组](https://cloud.tencent.com/document/product/238/19943) · [查询文件明细](https://cloud.tencent.com/document/product/238/61561)

Worker 用源实例、备份组和源库名实时查证。厂商必须返回同地域且唯一匹配的文件，才会把原生组 ID、文件 ID 和单库重命名映射一起交给 `RestoreInstance`。审批名单和文件绑定到目标库名，结算时核对原生流程和实际目标库。文件名和下载地址不进入盘点、操作详情或事件。 [按备份集恢复](https://cloud.tencent.com/document/product/238/19950)

刷新备份快照后，API、CLI 和控制台可查看腾讯云返回的逐备份跨地域复制状态。备份记录的可选 `replicas` 包含地域编码和归一化状态 `pending`、`syncing`、`ready`、`failed`、`unknown`。平台省略来源地域缺失或地域证据有冲突的列表，继续保留该记录的本地备份元数据。跨地域下载地址不采集，复制完成状态仅用于观察异地副本。 [跨地域备份](https://cloud.tencent.com/document/product/238/127815) · [复制状态定义](https://cloud.tencent.com/document/product/238/19976)

完整回执支持独立审批人只读续查，回执丢失转待复核并保留写入互斥。回退前暂停受理，按各自 Worker 版本排空整库备份主题 `cmp.database-recovery.tencent-sqlserver.v1`、整库时间点主题 `cmp.database-recovery.tencent-sqlserver-point.v1`、指定库主题 `cmp.database-recovery.tencent-sqlserver-selected.v1` 和单库文件主题 `cmp.database-recovery.tencent-sqlserver-file.v1`。真实账号启用前需验收最小 IAM、目标隔离和所选库的数据可读性。

### 跨地域打包备份恢复

应用 `0296_tencent_sqlserver_regional_recovery` 后升级 API 和 Worker。控制台从有已完成副本的整实例打包备份进入恢复页，选择目标地域后核验实例。API 和 CLI 用 `region` 指定源地域，增加 `destination_region` 指定不同的目标地域，并沿用 `backup_id`、快照时间及源、目标各自的归属版本。可选 `database_names` 以单独审批需要恢复的库。 [跨地域回档流程](https://cloud.tencent.com/document/product/238/90428)

在 Worker 凭据的 `tencent_sqlserver_recovery_targets` 对应目标项上增加 `cross_region_sources`，明确允许的源地域。源、目标都须在同一凭据的 `regions` 内，归属同项目、账号和租户，盘点使用当前凭据版本。Worker 使用目标地域读取目标实例、子网、入站规则和库清单，使用源地域查询该份复制完成的备份、提交带目标实例 ID 的 `RestoreInstance` 并查询回执。目标库名绑定地域、备份和审批名单。确认时核对回执的目标地域、实例和实际目标库，任一冲突进入人工复核。 [备份回档 API](https://cloud.tencent.com/document/product/238/19950) · [回执地域](https://cloud.tencent.com/document/product/238/101741)

上线前须在真实沙箱确认源地域签名路由、跨地域账单、目标隔离和恢复数据。默认配置下跨地域派发未启用。回退前暂停新申请，并使用新 Worker 排空 `cmp.database-recovery.tencent-sqlserver-regional.v1`。

### 跨地域时间点恢复

应用 `0297_tencent_sqlserver_regional_point_recovery` 后升级 API 和 Worker。控制台从源实例的可恢复窗口进入恢复申请，填写目标地域并核验实例，留空使用源地域。API 和 CLI 以 `destination_region` 指定不同地域，填写带时区、精确到秒的 `restore_time` 和源窗口的 `observed_at`。可恢复全部库或填写 `database_names` 指定库。

沿用上节的目标白名单、项目归属、空实例和隔离要求。派发前从源实例读取厂商备份策略，要求跨地域备份已启用且覆盖目标地域。Worker 查询该源和目标组合的实时可恢复窗口及库清单，整库恢复还要求清单覆盖源实例全部用户数据库。派发只提交一次，回执须匹配时间、目标地域、实例和实际库集合。只读对账仍需取得可核对的库清单。 [跨地域备份](https://cloud.tencent.com/document/product/238/127815) · [目标窗口查询](https://intl.cloud.tencent.com/zh/document/api/238/66346) · [跨地域回档流程](https://cloud.tencent.com/document/product/238/90428)

默认需要显式启用，真实沙箱仍需确认源地域路由和目标库内容。回退前暂停新申请并由支持 `cmp.database-recovery.tencent-sqlserver-regional-point.v1` 的 Worker 排空任务。

### 跨地域单库备份文件恢复

应用 `0298_tencent_sqlserver_regional_file_recovery` 后升级 API 和 Worker。控制台从单库文件备份组进入恢复申请，选择该组已复制完成的目标地域，填写文件 ID 和准确源库名，再核验隔离目标。API 和 CLI 沿用单库文件参数，增加与源不同的 `destination_region`。Worker 仍要求目标白名单中的 `cross_region_sources` 明确包含源地域。

申请和派发前复核使用当前凭据观察的备份组副本。Worker 从源地域查询精确文件，要求文件 ID、源库名和源实例地域一致，而且单文件明细在目标地域有唯一的副本条目和有效格式的 HTTP 或 HTTPS 位置。Worker 在内存中检查位置格式后丢弃地址，通过 `RestoreInstance` 原生接口提交恢复。审批使用的组、文件和目标地域会绑定恢复库名。回执须匹配目标地域和实例，随后读回实际库集合。 [文件明细](https://cloud.tencent.com/document/product/238/61561) · [复制字段定义](https://cloud.tencent.com/document/product/238/19976) · [按备份集回档](https://cloud.tencent.com/document/product/238/19950)

默认需要显式启用。真实沙箱仍需验证签名路由、单文件副本可用性和目标数据。回退前暂停新申请并由支持 `cmp.database-recovery.tencent-sqlserver-regional-file.v1` 的 Worker 排空任务。

## 华为云 RDS PostgreSQL 和 SQL Server 恢复到新实例

应用 `0288_huawei_database_recovery_engines` 后升级 API 和 Worker。沿用项目恢复 API、CLI 和独立审批。请求增加 `engine`，传入 `postgresql` 或 `sqlserver`。控制台从源实例自动带入引擎，支持选择可恢复时间点或可用备份。时间点使用毫秒精度，备份恢复需要升级后刷新备份快照。

Worker 私有配置 `huawei_database_recovery_engine_placements` 的第一层键为引擎，第二层键为地域，值的字段与 `huawei_database_recovery_placements` 相同。目标必须是同地域、同 IAM 项目中的隔离 VPC 按需单机。PostgreSQL 使用 `CLOUDSSD`，容量为 40 至 4000 GiB。SQL Server 使用 `ULTRAHIGH`，容量为 40 至 10000 GiB。容量按 10 GiB 递增。

| 引擎 | 可选备份 | 派发和对账 |
|---|---|---|
| PostgreSQL | 已完成的整实例全量物理备份。备份记录须提供恢复所需的最小容量，返回 0 时使用源磁盘容量。 | 恢复源实例完整版本。时间点恢复容量至少与源磁盘相同。 |
| SQL Server | 已完成的整实例全量备份。 | 恢复源实例的版本、版本类型及数据库时区，容量至少与源磁盘相同。 |

Worker 实时核对源实例、恢复窗口或备份资格，以及目标规格的可用区。只有完整回执且目标通过网络、无公网、计费、磁盘、版本和加密校验后，才在项目内登记。对账出现证据缺口会进入待复核，独立审批人可凭完整回执续查。回退前暂停新申请并排空 `cmp.database-recovery.huawei.v1`。接入真实账号前，在目标地域验收 IAM 权限、数据库内容、隔离边界和实际恢复耗时。 [恢复接口](https://support.huaweicloud.com/api-rds/rds_09_0008.html) · [备份列表](https://support.huaweicloud.com/api-rds/rds_09_0005.html) · [实例详情](https://support.huaweicloud.com/api-rds/rds_01_0004.html)

## 托管数据库实例改名

腾讯云 MySQL、PostgreSQL、SQL Server，阿里云 ApsaraDB RDS 和华为云 RDS v3 共用项目操作账本。改名修改实例显示名。Worker 账号配置的 `allow_database_rename` 默认关闭，沙箱验收后按账号启用。迁移至 `0105_database_rename_events` 后升级 API、Worker 和事件发布器。

| 厂商 | 执行与观测权限 |
|---|---|
| 腾讯云 | 按产品使用 `ModifyDBInstanceName` 和对应的 `DescribeDBInstances`。[MySQL](https://www.tencentcloud.com/document/product/236/15877) · [PostgreSQL](https://www.tencentcloud.com/document/product/409/18101) · [SQL Server](https://www-sg.tencentcloud.com/ind/document/api/238/32104) |
| 阿里云 | 使用 `rds:ModifyDBInstanceDescription` 和 `rds:DescribeDBInstances`。[改名接口](https://www.alibabacloud.com/help/en/rds/developer-reference/api-rds-2014-08-15-modifydbinstancedescription) |
| 华为云 | 使用 IAM 项目内的 `UpdateInstanceName` 和实例列表权限。[改名接口](https://support.huaweicloud.com/api-rds/rds_05_0005.html) |

从资产行选择「申请改名」，或调用 `POST /v1/tenants/{tenant}/projects/{project}/databases/rename`。请求体必填 `account`、`region`、`asset_id`、`current_name` 和 `name`。`If-Match` 使用盘点中的归属版本，`Idempotency-Key` 标识本次申请。新名称采用五种产品的统一平台规则，长 4 至 59 个字符且最多 64 个 UTF-8 字节，以英文字母或汉字开头，其余字符可为英文字母、汉字、数字或下划线。

```bash
cloud-manager operations rename-database-instance tenant-id project-id \
  --if-match 1 --idempotency-key rename-example-1 <<'JSON'
{"account":"prod-db","region":"cn-hangzhou","asset_id":"rm-example","current_name":"Original_db","name":"New_db"}
JSON
```

`202` 表示已登记待审批操作，`Location` 指向项目操作详情。`database_rename_intent` 保留厂商产品、原名称、新名称和归属版本。独立审批及适用的外部工单通过后，Worker 点查同一 ID 并核对当前名称和可操作状态，然后登记发送，至多提交一次。厂商 API 受理、回执丢失和目标返回异常都通过只读点查收敛。观察到同一实例在可操作状态下具有期望名称后，事务同时更新资产、操作终态、审计与发件箱。对账未确认时保留资产变更预约，由独立审批人通过 `operations retry-observation` 恢复观测。

改名成功后可执行 `verify-database-rename` 采集只读报告，绑定项目操作账本、实例及厂商当前显示名。操作详情中 `database_rename_intent.credential_revision` 提供受理时的凭据代次。 [托管数据库改名发布验收](../acceptance/database-rename.md)

## 托管缓存盘点

执行 `cloud-manager migrate` 后，通过已核验的账号按地域扫描 `cache-instance`。定时控制器可以使用同一地域和资源类型。

```bash
cloud-manager scan-tencent tenant-id account-id ap-guangzhou cache-instance
cloud-manager scan-alibaba tenant-id account-id cn-hangzhou cache-instance
cloud-manager scan-huawei tenant-id account-id cn-north-4 cache-instance
```

| 厂商 | 读取权限 |
|---|---|
| 腾讯云 Redis | 使用 TC3 签名调用 `DescribeInstances`，授权 `redis:DescribeInstances`。[API](https://cloud.tencent.com/document/product/239/20018) |
| 阿里云 Tair | 使用 ACS3 签名调用 `DescribeInstances`，授权 `kvstore:DescribeInstances`。[API](https://www.alibabacloud.com/help/zh/redis/developer-reference/api-r-kvstore-2015-01-01-describeinstances-redis) · [接入点](https://www.alibabacloud.com/help/zh/redis/developer-reference/api-r-kvstore-2015-01-01-endpoint-redis) |
| 华为云 DCS | 使用已验证的 IAM 项目令牌调用 DCS v2 `ListInstances`，授权 `dcs:instance:list`。[API](https://support.huaweicloud.com/api-dcs/ListInstances.html) |

控制台可筛选“托管缓存”。项目资产、差异、拓扑与导出接口使用 `kind=cache-instance`。库存的 `cache_instance` 保存产品、引擎、已知版本和以 MiB 表示的容量，拓扑显示项目可见的已纳管 VPC。列表和历史可按产品、引擎或版本搜索，CSV 追加 `product`、`engine`、`engine_version` 和 `capacity_mib`。连接地址、登录账号和连接配置不进入库存。

厂商限流或临时失败后，扫描可以从已提交的检查点续跑。厂商确认未授权或游标失效时，下一次扫描从首页开始。完整盘点后可在扫描命令末尾追加实例 ID，复核待确认缺失的资产。精确点查找到原实例时恢复观测状态。仅在确认服务身份具备同地域账号的完整查询权限，或华为云 IAM 项目内无企业项目裁剪的完整查询权限后，才在私有厂商配置中设置 `"cache_list_scope_wide": true`。此时同作用域的精确空页可移除库存记录。HTTP 404、授权失败和未启用完整权限声明的空页会保留待确认状态。

```bash
cloud-manager scan-alibaba tenant-id account-id cn-hangzhou cache-instance r-example
```

## 托管缓存备份

执行 `cloud-manager migrate` 应用 `0269_cache_backups`，再升级 API 和普通盘点控制器。先盘点 Redis 兼容实例，再在账号采集计划中登记 `cache-backups`，填写实例所在地域和资产 ID。计划使用账号读取预算和租约。回退控制器前停用计划并排空在途采集。

| 厂商 | 备份元数据读取 |
| --- | --- |
| 腾讯云 Redis | `DescribeInstanceBackups` 读取正常和被其他流程占用的备份，核对记录的实例与地域。API 的无偏移时间按 UTC+08 解释。忽略厂商标记为内部字段的备份大小。 [接口](https://cloud.tencent.com/document/product/239/20011) · [数据结构](https://cloud.tencent.com/document/api/239/20022) |
| 阿里云 Tair | `DescribeInstances` 点查计算类型和架构。云原生集群使用 `DescribeClusterBackupList` 读取整组备份，其他已知架构使用 `DescribeBackups` 并区分实例和节点备份。 [实例](https://www.alibabacloud.com/help/en/redis/developer-reference/api-r-kvstore-2015-01-01-describeinstances-redis) · [集群备份](https://www.alibabacloud.com/help/en/redis/developer-reference/api-r-kvstore-2015-01-01-describeclusterbackuplist-redis) · [备份](https://www.alibabacloud.com/help/en/redis/developer-reference/api-r-kvstore-2015-01-01-describebackups-redis) |
| 华为云 DCS | `ListBackupRecords` 使用已核验 IAM 项目和实例，要求 `dcs:instance:getDataBackupLog`。读取厂商提供的恢复标记。HTTP 204 表示窗口没有记录。 [接口及授权](https://support.huaweicloud.com/api-dcs/ListBackupRecords.html) |

```sh
cloud-manager refresh-tencent-cache-backups TENANT ACCOUNT REGION CACHE_ID
cloud-manager refresh-alibaba-cache-backups TENANT ACCOUNT REGION CACHE_ID
cloud-manager refresh-huawei-cache-backups TENANT ACCOUNT REGION CACHE_ID
cloud-manager assets cache-backups TENANT PROJECT CACHE_ID --account ACCOUNT --region REGION
```

通过项目 API `GET /v1/tenants/{tenant}/projects/{project}/assets/caches/{asset}/backups?account=ACCOUNT&region=REGION` 或资产清单的「查看备份」读取快照。查询覆盖采集前 30 天，默认 50 条，最多 100 条。后续页沿用 `observed_at` 并提交 `next_offset`，快照已更新则返回 409。需要重读时从第一页开始。

每次采集前后核对实例身份和产品。只有完整、无重复的结果才替换上一份快照，最多保留 5,000 条。限流、异常分页、实例变化或凭据轮换会阻止对应结果发布。停用账号或轮换凭据后会撤下旧快照。备份名、备注、下载链接、连接信息和原始厂商响应均在适配器中丢弃。恢复资格只反映厂商元数据，实际恢复需另行验证。

手动缓存备份成功后，运行 `verify-cache-backup` 可独立只读核对账本确认的备份或分片文件集合。操作详情返回该备份受理时的凭据和归属代次，签名发布门禁用它们核对批准范围。 [三云缓存备份发布验收](../acceptance/cache-backup.md)

## 缓存备份覆盖和告警

执行 `cloud-manager migrate` 应用 `0270_cache_protection`，再升级 API、盘点控制器和告警进程。控制台「治理 → 缓存备份覆盖」、项目 API `GET /v1/tenants/{tenant}/projects/{project}/governance/cache-protection` 和 CLI 使用同一项目授权及报告。

```sh
cloud-manager governance cache-protection TENANT PROJECT \
  --provider alibaba-ecs --finding backup_attention
cloud-manager alerts list TENANT PROJECT --rule cache_backup_coverage
```

报告分开判定采集新鲜度和备份年龄，两项默认均为 86400 秒。只统计采集窗口内厂商标记为已完成、未明确标记为不可恢复的实例或集群级备份。提供到期时间时，记录须在有效期内。仅有节点记录时显示缺少整实例备份证据。最新备份到期后会回查较早但仍有效的备份。用 `window_seconds` 和 `max_age_seconds` 调整判断窗口。报告区分资产不可确认、产品不适用、无观测、过期观测、缺少符合条件的备份及备份超龄。当前凭据下的采集失败或限流单独计数。

`finding` 支持 `inventory_unavailable`、`backup_attention` 和 `refresh_failed`，只影响明细。汇总涵盖所选厂商、账号和地域的所有可见实例。按账号、地域和资产 ID 分页，续页时保留筛选条件，并把 `next` 传给 `after`。控制台可以跳转到对应实例的资产清单。

具有已启用 `cache-backups` 计划的项目自有实例，在最近 24 小时内的快照确认备份缺失或过旧时，触发一条 `cache_backup_coverage` 告警。过期快照、凭据换代或晚于正向快照的采集失败会保持已有告警。新快照确认覆盖恢复时，按既有告警原因 `aligned` 关闭，控制台显示「备份覆盖恢复」。停用计划、资产移除或移出项目时，按 `monitoring_ended` 关闭。项目管理员可确认告警，事件订阅方可接收触发和关闭通知。

快照写入时同时保存覆盖判断所需的时间戳。旧快照、旧版进程刷新或最新备份到期时，按当前快照重新计算。回退告警进程前先处理已开启的缓存备份告警，旧版进程不会评估该规则。备份覆盖用于治理排查，实际可恢复性须通过厂商沙箱和恢复演练验证。

## 华为云 DCS 手动备份

先执行 `cloud-manager migrate` 应用 `0271_cache_backup_creation`，再升级 API 和操作 Worker。向已核验、可写的华为云账号授予目标实例的 `dcs:instance:backupData`，以及查询实例详情和备份记录的权限。Worker 私有配置项 `"allow_cache_backup": true` 默认关闭。逐账号通过目标地域的沙箱验收后开启。 [备份 API](https://support.huaweicloud.com/api-dcs/CopyInstance.html) · [实例详情 API](https://support.huaweicloud.com/api-dcs/ShowInstance.html) · [备份记录 API](https://support.huaweicloud.com/api-dcs/ListBackupRecords.html)

在华为云缓存资产的操作菜单选择「申请缓存备份」，或调用 `POST /v1/tenants/{tenant}/projects/{project}/caches/backups`。提交当前资产归属版本的 `If-Match` 和 `Idempotency-Key`。请求正文包含 `account`、`region` 和 `asset_id`。

```sh
cloud-manager operations create-cache-backup TENANT PROJECT \
  --idempotency-key cache-backup-001 --if-match 1 < request.json
```

`202` 表示待审批。独立审批及适用的外部工单通过后，Worker 核对 IAM 项目、实例、Redis 引擎及运行状态。主备、Cluster 和 Proxy 集群实例可创建一份手动 RDB 备份。排队和待复核期间，同一实例的改名、新备份及归属转移受同一预约约束。派发前再次检查租约、权限、写入放量和恢复冻结。

Worker 登记派发后只发送一次备份请求。读取备份清单时，在已登记派发时间的窗口内匹配随机关联备注、实例、备份格式和单条备份记录。收到回执时也核对备份 ID。厂商确认备份成功且可恢复时，事务提交备份 ID、操作终态、审计和通知。控制台的操作详情显示确认的备份 ID。收到矛盾证据时进入待复核，独立审批人可发起只读续查。回执丢失及续查均沿原申请对账，申请详情与备份快照不暴露随机关联备注。

备份申请使用独立队列 `cmp.cache-backup.v1`。回退前暂停新申请并保留能够处理该队列的 Worker 直到在途任务排空。已确认的备份会由手动刷新或定时采集纳入完整备份快照。实际数据恢复仍需在目标沙箱单独验收。

## 腾讯云 Redis 手动备份

执行 `cloud-manager migrate` 应用 `0272_tencent_cache_backup_creation`，再升级全部 API 副本及处理新队列的 Worker。申请、独立审批、CLI 和幂等键沿用上述缓存备份接口。给目标实例授予 `redis:ManualBackupInstance`、`redis:DescribeInstances`、`redis:DescribeTaskInfo` 和 `redis:DescribeInstanceBackups` 所需的 CAM 权限。账号须在可写状态，Worker 私有配置项 `"allow_cache_backup": true` 默认关闭。申请沿用实例的自动备份保留策略。[手动备份 API](https://cloud.tencent.com/document/api/239/20010) · [任务查询 API](https://cloud.tencent.com/document/product/239/30601) · [备份列表 API](https://cloud.tencent.com/document/product/239/20011)

Worker 使用 `cmp.cache-backup.tencent.v1`。旧版 Worker 仅领取华为云备份队列，数据库会拒绝腾讯云申请发往华为云队列。回退前停止新申请，保留能够处理腾讯云队列的副本直到在途任务排空。

发送前核对实例为运行中的 Redis。收到的 `TaskId` 作为字符串保留，避免大整数截断。成功结案要求厂商任务属于同一实例且成功，并在已登记派发时间窗内找到唯一的未锁定、未过期且完成的手动 RDB 记录。任务回执丢失时，只按实例、地域和私有关联备注核对完整备份列表。出现矛盾或多条匹配时进入待复核，允许独立审批后只读续查。操作记录单独保存厂商任务 ID 和核实的备份文件 ID。真实地域的权限、备注、备份结果和实际数据恢复仍需沙箱验收。

## 腾讯云 Redis 恢复到新实例

执行 `cloud-manager migrate` 应用 `0275_tencent_cache_recovery`，再升级 API 和 Worker。准备与源实例分离的专用 VPC、子网和安全组，把这些资产归入同一项目。Worker 私有凭据配置中的 `tencent_cache_recovery_targets` 按地域登记 `vpc_id`、`subnet_id`、`security_group_id`、`zone` 和目标 Redis `password`。项目申请只提交放置字段。给目标账号授予 `redis:CloneInstances`、`redis:DescribeInstances`、`redis:DescribeInstanceBackups`、`redis:DescribeInstanceSecurityGroup`、`redis:DescribeSSLStatus` 以及查询子网和可用区的权限。[克隆实例](https://cloud.tencent.com/document/product/239/89391) · [安全组查询](https://cloud.tencent.com/document/api/239/34447) · [SSL 状态](https://cloud.tencent.com/document/product/239/88703)

控制台的腾讯云缓存资产菜单可申请恢复。API 使用 `POST /v1/tenants/{tenant}/projects/{project}/caches/recover`，正文填写 `account`、`region`、`source_id`、`backup_id`、`name` 和上述放置字段，使用源实例归属版本作为 `If-Match`。备份 ID 可以在缓存备份清单中取得。

```sh
cloud-manager operations recover-cache-instance TENANT PROJECT \
  --idempotency-key cache-restore-001 --if-match 1 < request.json
```

独立审批通过后，Worker 复核源归属、网络资产版本和厂商备份记录，再创建一个启用密码及 TLS 的按量计费实例。核实目标标记、地域、网络、安全组及 TLS 状态后，平台登记目标资产和项目归属，同时写入成功事件。回执丢失时，按本次操作的关联标签只读查找目标。出现矛盾时转人工复核，可经独立审批续查。

操作使用 `cmp.cache-recovery.tencent.v1`。回退前暂停新申请，并保留能处理该队列的 Worker 直至任务收敛。生产放量需要在真实沙箱从隔离网络验证数据内容、备份恢复点和耗时。

## 阿里云 Tair 手动备份

执行 `cloud-manager migrate` 应用 `0273_alibaba_cache_backup_creation` 和 `0274_alibaba_cache_backup_checkpoints`，再升级全部 API 副本及操作 Worker。申请入口、CLI 和独立审批沿用上述缓存备份接口。给目标实例授予 `kvstore:CreateBackup`、`kvstore:DescribeInstances`、`kvstore:DescribeBackups`，云原生集群还需要 `kvstore:DescribeClusterBackupList`。配置可写账号并在 Worker 私有凭据配置中设置 `"allow_cache_backup": true`。申请沿用厂商的备份保留策略。[创建备份](https://help.aliyun.com/zh/redis/developer-reference/api-r-kvstore-2015-01-01-createbackup-redis) · [备份文件查询](https://help.aliyun.com/zh/redis/developer-reference/api-r-kvstore-2015-01-01-describebackups-redis) · [云原生集群备份查询](https://help.aliyun.com/zh/redis/developer-reference/api-r-kvstore-2015-01-01-describeclusterbackuplist-redis)

Worker 核对运行中的 Redis 实例并只派发一次。厂商请求 ID、所有任务 ID 和派发时的实例形态与受理状态一起保存。经典集群逐个查询任务对应的手动全量文件并核对分片归属。云原生集群还会将文件集合与可用备份集逐项比对。成功结果显示已核实的文件 ID，存在实例或集群级备份 ID 时也一并显示。请求、任务与文件 ID 均保留原始精度。

已取得的任务回执支持经独立审批只读续查。回执完全丢失时进入待复核，因为时间窗内的备份可能来自其他操作。成功结案须核实本次申请的原始任务回执和厂商文件证据。复核人可根据现场证据关闭未确认的申请。核对任务、文件与备份集时按账号读预算执行。发布前需验证目标实例规模下的对账时长、RAM 权限及实际恢复。

Worker 每核实一个任务就保存文件与分片 ID，检查点绑定原始回执和凭据代次。限流或重启后，从尚未核实的任务和已经失效的证据继续读。检查点在核实后 15 分钟或文件到期时失效，取较早时间。新的任务证据可延续重试，刷新旧证据仍按普通重试预算计数。结案或进入复核时清理检查点，最终操作记录保留核实后的备份 ID。

新申请使用 `cmp.cache-backup.alibaba.v1`，数据库拒绝将它投递到旧队列。回退前暂停新申请，保留可处理该队列的 Worker 直至在途任务收敛。备份文件下载地址和签名留在厂商响应中。

## 阿里云缓存恢复到新实例

执行 `cloud-manager migrate` 应用 `0276_alibaba_cache_recovery`，再升级 API 和 Worker。将与源实例分离的专用 VPC 和交换机归入同一项目。在 Worker 私有凭据的 `alibaba_cache_recovery_targets` 中按地域登记 `vpc_id`、`subnet_id`、`zone` 和目标 Redis `password`。写入需使用启用变更的云账号。目标密码由 Worker 发送，项目申请沿用 `POST /v1/tenants/{tenant}/projects/{project}/caches/recover` 和 `recover-cache-instance`，正文省略 `security_group_id`，`If-Match` 使用当前源实例归属版本。

标准 Redis 可提交全实例全量备份的数字 ID，云原生 Redis 或内存型 Tair 集群可提交 `cb-…` 备份集 ID。Worker 在厂商端核实完成、未过期及容量证据，集群还须覆盖全部分片。适配器按源版本和形态选择 `CreateInstance` 或 `CreateTairInstance`。支持单地域 VPC 内的标准实例及带完整备份集的云原生集群。经典 Redis 集群可使用下述备份操作引用。读写分离、盘型 Tair 和跨地域恢复需要独立适配。[创建 Redis](https://www.alibabacloud.com/help/en/redis/developer-reference/api-r-kvstore-2015-01-01-createinstance-redis) · [创建云原生 Tair](https://www.alibabacloud.com/help/en/redis/developer-reference/api-r-kvstore-2015-01-01-createtairinstance-redis) · [集群备份集](https://www.alibabacloud.com/help/en/redis/developer-reference/api-r-kvstore-2015-01-01-describeclusterbackuplist-redis)

独立审批通过后，Worker 申请一台按量实例，保留源库，目标保持默认封闭白名单。RAM 权限包括所需创建动作、`kvstore:DescribeInstances`、`kvstore:DescribeBackups` 或 `kvstore:DescribeClusterBackupList`，以及 `vpc:DescribeVSwitches`。读回还需要 `kvstore:DescribeInstanceAttribute`、`kvstore:DescribeDBInstanceNetInfo`、`kvstore:DescribeSecurityIps`、`kvstore:DescribeSecurityGroupConfiguration`、`kvstore:DescribeGlobalSecurityIPGroupRelation`。确认目标标签、规格、私网端点、密码认证、默认白名单及无附加白名单后，才登记资产并发布成功事件。[实例网络信息](https://www.alibabacloud.com/help/id/redis/developer-reference/api-r-kvstore-2015-01-01-describedbinstancenetinfo-redis) · [默认白名单行为](https://www.alibabacloud.com/help/en/redis/user-guide/configure-whitelists)

回执丢失后，Worker 按本次关联标签只读对账，遇到网络或权限配置漂移则进入待复核。新任务使用 `cmp.cache-recovery.alibaba.v1`，回退前暂停新申请并保留能处理该队列的 Worker，直到在途任务收敛。接入应用前，在真实沙箱核对恢复数据及耗时，按项目要求单独配置 TLS 和客户端访问范围。

### 阿里云经典 Redis 集群

执行 `cloud-manager migrate` 应用 `0278_alibaba_classic_cache_recovery`，再升级 API 和 Worker。先通过云管平台创建手动全量备份并等待成功。恢复申请填写该备份的 `backup_operation_id`，省略 `backup_id`。已完成的备份操作须匹配当前项目、云账号、地域、源实例、归属版本和凭据代次。控制台可在恢复侧栏选择备份操作 ID，CLI 继续使用 `recover-cache-instance`。

升级 `0279_cache_recovery_sources` 后，控制台可分页选择当前资产的经典集群备份操作。调用 `GET /v1/tenants/{tenant}/projects/{project}/assets/caches/{asset}/recovery-sources?account={account}&region={region}`，或运行 `cloud-manager assets cache-recovery-sources TENANT PROJECT ASSET --account ACCOUNT --region REGION`。资产与账号须归当前项目，申请人需要执行权限。响应包含操作 ID、完成时间、分片文件数及本地有效期上界。CLI 使用响应的 `next` 作为 `--cursor` 续页。凭据或资产归属版本变化后从第一页重读。

新备份记录厂商回读确认的最早文件失效时间，与经典备份七天保留窗口取较早值。升级前完成的备份沿用七天上界。提交及派发前检查本地有效期，已派发操作仍可继续只读对账。腾讯云、阿里云和华为云的缓存备份快照页面均可用选中的实例级或集群级备份打开恢复申请。使用备份候选发起申请后，仍需审批和实时厂商检查。

独立审批后，Worker 核对当前主分片清单和原始备份任务回执。每个主分片须对应本次备份的唯一全量文件，且文件时间和大小符合要求。Worker 检查厂商返回的失效时间，并按经典备份的七天保留窗口限制申请。随后按逻辑分片顺序形成厂商需要的逗号分隔文件 ID，单次发送 `CreateInstance`。需要额外授予 `kvstore:DescribeLogicInstanceTopology`。[恢复经典集群](https://www.alibabacloud.com/help/en/redis/user-guide/restore-data-from-a-backup-set-to-a-new-instance) · [分片拓扑查询](https://www.alibabacloud.com/help/en/redis/developer-reference/api-r-kvstore-2015-01-01-describelogicinstancetopology-redis) · [经典备份保留](https://www.alibabacloud.com/help/en/redis/user-guide/automatic-or-manual-backup)

核实新实例的主分片数、分片容量和隔离网络以后登记资产。回执丢失时仍按操作关联标签只读对账。经典集群使用 `cmp.cache-recovery.alibaba-classic.v1`。回退前停止新申请，保留能处理该队列的 Worker 直至在途任务收敛。投产前用真实账号核对支持的规格、已恢复内容、数据隔离和实际耗时。

## 华为云 DCS 从备份导入隔离实例

执行 `cloud-manager migrate` 应用 `0277_huawei_cache_recovery`，再升级 API 和 Worker。先在同一 IAM 项目和地域准备一个空白的基础版 Redis 主备实例，归入源实例所属的云管项目。目标使用独立 VPC、子网和单个可用区。目标容量和数据库数量须覆盖源实例，Redis 主版本与源实例相同或更高。配置标签 `plumego-cmp-cache-import=isolated`，启用密码认证和仅允许指定私网 IPv4 地址的白名单。目标须禁止公网 IP 和公网域名解析，在导入前保持 SSL 关闭。只把白名单地址用于隔离恢复操作，业务流量在验收后单独接入。[实例查询](https://support.huaweicloud.com/intl/en-us/api-dcs/ShowInstance.html) · [备份导入约束](https://support.huaweicloud.com/intl/en-us/usermanual-dcs/dcs-migration-0312004.html) · [白名单查询](https://support.huaweicloud.com/intl/en-us/api-dcs/ShowIpWhitelist.html)

在 Worker 私有凭据中设置 `allow_huawei_cache_recovery: true`，在 `huawei_cache_recovery_targets` 以目标实例 ID 为键登记 `vpc_id`、`subnet_id`、`zone`、`allowed_ip` 和目标 `password`。授予 `dcs:instance:get`、`dcs:instance:getDataBackupLog`、`dcs:whitelist:list`、相应版本的 `dcs:ssl:get`、`dcs:migrationTask:create`、`dcs:migrationTask:get`、`dcs:migrationTask:list`，以及 Cloud Eye 指标读取权限。调度前确认目标创建未满 24 小时，Cloud Eye 在最近三分钟内至少两次报告零键，且最近一次不超过两分钟。监控点是近期证据，隔离网络和受控白名单须覆盖整个导入窗口。[备份导入任务](https://support.huaweicloud.com/api-dcs/CreateMigrationTask.html) · [监控数据查询](https://support.huaweicloud.com/intl/en-us/api-ces/ces_03_0033.html) · [DCS 键数量指标](https://support.huaweicloud.com/intl/en-us/usermanual-dcs/dcs-ug-0713011.html)

控制台先核对目标实例和归属版本。API 与 CLI 沿用现有缓存恢复入口，正文提供 `destination_id`、`destination_revision` 和目标名称、VPC、子网及可用区，省略 `security_group_id`。请求头 `If-Match` 使用源实例归属版本。只受理厂商报告完成且可恢复的同源 RDB 备份。申请生效后同时保留源和目标的资源预留。出站授权事务把目标记为已使用，之后即使回执丢失也不会再次导入到该目标。派发前取消或校验失败可释放资源预留。

回执丢失时按操作专属任务名只读对账。成功需核对任务终态、备份记录、目标实例及隔离条件，原有资产归属继续有效。停用 `allow_huawei_cache_recovery` 并移除目标密码可保留只读续查，目标放置及白名单配置须保留。回退前暂停新申请，保留能处理 `cmp.cache-recovery.huawei.v1` 的 Worker 直至任务收敛。真实沙箱还需核对地域的导入接口支持、数据内容、隔离及恢复耗时。

### 华为云 Redis Cluster 与 Proxy Cluster 恢复

执行 `cloud-manager migrate` 应用 `0280_huawei_cluster_cache_recovery`，再升级 API 与 Worker。继续沿用独立审批、目标实例的归属版本、单次使用和隔离网络要求。控制台选择源与目标实例形态，API 和 CLI 使用 `destination_mode=cluster` 或 `destination_mode=proxy`。在目标实例对应的 `huawei_cache_recovery_targets` 配置条目里登记相同的 `mode`。主备实例申请和配置省略该字段。

源与目标需要相同的实例形态及分片数，目标容量和每分片副本数至少达到源实例规格。Redis Cluster 使用 DB0。Proxy Cluster 的两端须同时采用单 DB 或同时采用 256 个 DB。多 DB 申请提交 `proxy_multi_db: true`，Worker 通过 `dcs:instance:getConfiguration` 查询两端的 `multi-db` 配置，并要求备份开始时间晚于或等于源实例最近成功配置的时间。厂商任务详情也须确认相同设置和完整 DB 范围。[配置查询](https://support.huaweicloud.com/api-dcs/ListConfigurations.html) · [备份导入参数](https://support.huaweicloud.com/intl/en-us/api-dcs/CreateMigrationTask.html)

集群使用 `ShowNodesInformation` 核对当前目标分片、每分片主节点和所有副本，再通过 `ces:metricData:list` 批量读取每个数据节点的 `keys`。每个节点都需要两条时间分离的近期零键样本。缺失、重复、错误归属或非零序列阻止派发。读数后再次读取节点清单以发现换代。导入成功后重新核对目标拓扑和访问边界。新集群任务使用 `cmp.cache-recovery.huawei-cluster.v1`。暂停新申请后保留相应 Worker 处理在途任务。投产前仍须在目标地域核对备份数据内容、Proxy 多 DB 映射、实际隔离及恢复耗时。[分片节点查询](https://support.huaweicloud.com/api-dcs/ShowNodesInformation.html) · [Cloud Eye 批量指标](https://support.huaweicloud.com/intl/en-us/api-ces/ces_03_0034.html) · [分片副本定义](https://support.huaweicloud.com/eu/dcs_faq/dcs-faq-221026.html)

## 托管缓存改名

腾讯云 Redis、阿里云 Tair 和华为云 DCS 的 Redis 兼容实例支持单资源显示名变更。执行 `cloud-manager migrate` 后部署 API、Worker 和事件发布器。Worker 的私有账号配置项 `"allow_cache_rename": true` 默认关闭，按账号完成沙箱验收后启用。

| 厂商 | 改名调用 |
| --- | --- |
| 腾讯云 Redis | `redis:ModifyInstance`，`Operation=rename`，固定发送单实例 ID 与名称。[API](https://cloud.tencent.com/document/api/239/31785) |
| 阿里云 Tair | `kvstore:ModifyInstanceAttribute`，发送 `InstanceId` 与 `InstanceName`。[API](https://help.aliyun.com/zh/redis/developer-reference/api-r-kvstore-2015-01-01-modifyinstanceattribute-redis) |
| 华为云 DCS | 在已绑定 IAM 项目内调用 `UpdateInstance`，请求体仅含 `name`。[API](https://support.huaweicloud.com/api-dcs/UpdateInstance.html) |

在资产清单选择“申请改名”，或调用 `POST /v1/tenants/{tenant}/projects/{project}/caches/rename`。请求使用 `If-Match` 的资产归属版本和 `Idempotency-Key`。新名称以英文字母开头，长度 4–60 位，可包含字母、数字、下划线和连字符。以下示例中的账号、地域、实例 ID、当前名称和归属版本取自项目资产。

```bash
cloud-manager operations rename-cache-instance tenant-id project-id \
  --idempotency-key cache-rename-2026-01 --if-match 1 < request.json
```

```json
{"account":"account-id","region":"cn-hangzhou","asset_id":"r-example","current_name":"old-cache","name":"new-cache"}
```

`202` 返回待审批操作，`Location` 指向操作详情，详情的 `cache_rename_intent` 保存变更范围和预期。独立审批及适用的外部工单通过后，Worker 核对同一实例的当前名称和可操作状态，再登记发送。发送后只读对账。回执不明时，独立审批人可以恢复观测。确认期望名称后，事务写入本地库存、操作终态、审计和 `cache-instance.operation.succeeded`，并使已启动的旧盘点领取失效。

改名成功后可执行 `verify-cache-rename` 采集独立只读报告。操作详情的 `cache_rename_intent.credential_revision` 提供受理时的凭据代次。发布成功用例需绑定同一实例的厂商读回、审批链和候选版本。 [托管缓存改名发布验收](../acceptance/cache-rename.md)
