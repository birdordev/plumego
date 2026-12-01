# 云盘、快照和镜像

[返回云管文档目录](../../README.md)

## 云盘容量和规格盘点

应用 `0156_volume_inventory_details` 并升级 API 和盘点进程。腾讯云、阿里云和华为云的 `volume` 扫描沿用原有账号、地域、分页和定时计划。重新扫描后，资产列表显示已知容量和规格，搜索支持厂商存储类型以及已知的 `system`、`data` 用途。容量来自厂商查询，单位 GiB。

| 厂商 | 属性来源 |
| --- | --- |
| 腾讯云 | CBS 查询的容量、云盘类型和系统盘／数据盘用途。 [DescribeDisks](https://cloud.tencent.com/document/product/362/16315) · [Disk 数据结构](https://cloud.tencent.com/document/api/362/15669) |
| 阿里云 | ECS 查询的容量、存储类别和系统盘／数据盘用途。 [DescribeDisks](https://www.alibabacloud.com/help/zh/ecs/developer-reference/api-ecs-2014-05-26-describedisks) |
| 华为云 | EVS 查询的容量、云盘类型和启动标记。 [ListVolumes](https://support.huaweicloud.com/api-evs/evs_04_2006.html) |

资产 API 在 `volume` 返回已知的 `size_gib`、`storage_class`、`usage` 和 `bootable`。字段缺失表示尚无证据，华为云明确返回不可启动时保留 `bootable: false`。资产变化记录提供 `previous_volume` 和 `volume`。明确筛选 `kind=volume` 时，CSV 追加四列，未知值留空。

```sh
cloud-manager assets list TENANT PROJECT --kind volume
cloud-manager assets changes TENANT PROJECT --kind volume
cloud-manager assets export TENANT PROJECT --kind volume > volumes.csv
```

## 创建独立数据盘

应用迁移 `0158_volume_creation` 后升级 API 和共享操作队列的 Worker。支持腾讯云 CBS、阿里云 ECS 和华为云 EVS。先在项目自有账号盘点可用区。控制台在可用区资产行提供「申请云盘」，提交后可在操作详情查看规格和审批。API 为 `POST /v1/tenants/{tenant}/projects/{project}/volumes`，使用 `Idempotency-Key`，持久受理返回 `202 Accepted`。

```sh
cloud-manager operations create-volume TENANT PROJECT --idempotency-key REQUEST_KEY < create-volume.json
```

```json
{"account":"prod-cloud","region":"cn-hangzhou","zone":"cn-hangzhou-g","name":"app-data","disk_type":"cloud_essd","size_gib":100,"encrypted":true}
```

支持每次申请一块独占、未挂载的按量数据盘。每个账号 Worker 配置 `volume_create_max_gib` 限制单盘容量，缺省为零并拒绝派发。项目活动操作配额、账号写入模式、放量策略及独立审批均继续生效。平台容量上限为 32768 GiB，阿里云最低 20 GiB，其余两家最低 10 GiB。最终规格和配额以厂商的可用区供应为准。

| 厂商 | 支持类型和核验 |
| --- | --- |
| 腾讯云 CBS | `CLOUD_PREMIUM`、`CLOUD_SSD`、`CLOUD_BSSD`。创建时写入操作标签，按标签和规格找回云盘。 [CreateDisks](https://cloud.tencent.com/document/product/362/16312) |
| 阿里云 ECS | `cloud_essd`、`cloud_ssd`、`cloud_efficiency`。通过实际账单类型、数据盘和独占状态确认，创建时使用厂商默认加密密钥。 [CreateDisk](https://help.aliyun.com/en/ecs/developer-reference/api-ecs-2014-05-26-createdisk) |
| 华为云 EVS | `SAS`、`SSD`、`GPSSD`。以描述中的唯一标记和项目范围确认。要求加密时，在账号配置填写 `huawei_volume_kms_key_id`。 [Creating EVS Disks](https://support.huaweicloud.com/intl/en-us/api-evs/evs_04_2003.html) |

申请可指定必须加密。省略时沿用厂商默认规则。Worker 在发送前复核授权、凭据代次和可用区。持久登记后最多发送一次。回执丢失或规格冲突时只读回查，独立审批人可提交证据后续查。确认时在同一事务登记项目归属、云盘容量和可用区拓扑、操作终态与发件箱，并使早期扫描失效。真实厂商沙箱仍需核对可用区、规格、计费和加密。

## 云盘管理模式

运行 `cloud-manager migrate` 应用 `0245_asset_management_modes`，并更新所有 API 和操作 Worker。腾讯云、阿里云和华为云的实例数据盘和系统盘可在「资源清单 → 云盘管理模式」设置为 `observe`（仅观察）、`platform`（平台管理）或 `external`（外部系统管理）。未配置的云盘显示 `account`，沿用云账号策略。

仅观察和外部管理会阻止挂载、卸载、扩容、释放和原盘快照回滚。实例退役会核对要移除的系统盘。阿里云和华为云的保盘删除在发送前按厂商核实的磁盘清单逐盘检查，受保护的云盘会阻止删除派发。盘点、读取和已派发操作的只读对账继续运行。涉及该云盘的写入尚未结束时，切换模式返回 409。

HTTP 使用 `GET /v1/tenants/{tenant}/projects/{project}/assets/volumes/{asset}/management?account=ACCOUNT&region=REGION` 读取，同路径的 PUT 设置。写入时携带当前 ETag 和 `ownership_revision`，首次 ETag 为 `"0"`。模式变更与审计同事务提交。

```sh
cloud-manager assets volume-management TENANT PROJECT ACCOUNT REGION VOLUME
cloud-manager assets volume-management-set TENANT PROJECT ACCOUNT REGION VOLUME 0 <<'JSON'
{"mode":"external","ownership_revision":"1"}
JSON
```

## 云盘扩容

应用迁移 `0157_volume_resize` 并升级 API 和所有共享操作队列的 Worker。隔离沙箱验收后，在账号凭据配置启用 `"allow_volume_resize": true`，并按既有账号写入模式与动作放量规则开放。凭据开关默认关闭。

操作范围为腾讯云 CBS、阿里云 ECS 和华为云 EVS 的独占未挂载按量数据盘。发出申请前重新盘点云盘。控制台在资产列表提供「申请扩容」，操作详情同时显示原容量、目标容量和审批状态。API 为 `POST /v1/tenants/{tenant}/projects/{project}/volumes/resize`，使用云盘归属版本作为 `If-Match`，携带 `Idempotency-Key`。成功受理返回 `202 Accepted` 和操作地址。

```sh
cloud-manager operations resize-volume TENANT PROJECT --idempotency-key REQUEST_KEY --if-match 7 < resize-volume.json
```

```json
{"account":"prod-cloud","region":"cn-hangzhou","asset_id":"d-example","current_gib":60,"target_gib":120}
```

目标容量必须大于当前容量，厂商按存储规格、配额和地域复核上限。扩容会影响后续账单。挂载后如需使用新增空间，另行扩展操作系统中的分区和文件系统。

| 厂商 | 写入与确认 |
| --- | --- |
| 腾讯云 CBS | `ResizeDisk` 提交弹性云盘扩容。通过 `DescribeDisks` 确认原盘保持未挂载且已达到目标容量。 [扩容云硬盘](https://cloud.tencent.com/document/product/362/16310) |
| 阿里云 ECS | `ResizeDisk` 请求离线扩容。通过同地域的 `DescribeDisks` 确认原盘及容量。 [使用 ResizeDisk 扩容云盘](https://help.aliyun.com/en/ecs/developer-reference/api-ecs-2014-05-26-resizedisk) |
| 华为云 EVS | `os-extend` 扩容。收到任务回执时同时核验成功的 EVS 任务和原盘，回执丢失时读取原盘的稳定状态及精确容量。 [扩容云硬盘](https://support.huaweicloud.com/intl/en-us/api-evs/evs_04_2004_0.html) · [查询任务](https://support.huaweicloud.com/intl/en-us/api-evs/evs_04_0054.html) |

每次扩容须独立审批，并与同盘挂卸载、快照变更及实例退役互斥。Worker 核对厂商的盘标识、付费模式、挂载状态、用途和原容量，持久登记派发后最多发送一次。断连、异常证据和任务恢复均只读回查。待复核保留互斥，独立审批人可提交证据继续回查。确认时同事务更新容量盘点、历史、审计和终态事件，并使早期盘点扫描失效。

## 释放独立数据盘

应用迁移 `0159_volume_release` 后升级 API 和共享操作队列的 Worker。仅支持腾讯云 CBS、阿里云 ECS 和华为云 EVS 的独占未挂载按量数据盘。默认关闭写入，隔离沙箱验收后按账号配置 `"allow_volume_release": true`，并按既有账号写入模式与动作放量规则开放。

控制台的「释放预览」显示本地数据盘资格、挂载或不可释放状态、快照依赖和活动变更。确认数据已按业务要求备份，再输入完整云盘 ID 提交申请。API 预览为 `GET /v1/tenants/{tenant}/projects/{project}/volumes/release-preview`，参数为 `account`、`region`、`asset_id`。提交为同一资源前缀下的 `POST /volumes/release`，携带 `Idempotency-Key` 和云盘当前归属版本 `If-Match`。请求容量使用预览返回的值。

```sh
cloud-manager operations preview-volume-release TENANT PROJECT --account ACCOUNT --region REGION --asset-id ID
cloud-manager operations release-volume TENANT PROJECT --idempotency-key REQUEST_KEY --if-match 7 < release-volume.json
```

```json
{"account":"prod-cloud","region":"cn-hangzhou","asset_id":"d-example","size_gib":60,"confirm_asset_id":"d-example"}
```

| 厂商 | 释放确认 |
| --- | --- |
| 腾讯云 CBS | `TerminateDisks` 显式传入 `DeleteSnapshot=0`。派发前按云盘检查快照，派发后按盘 ID 确认盘点缺失。 [TerminateDisks](https://cloud.tencent.com/document/product/362/16321) |
| 阿里云 ECS | `DeleteDisk` 前检查关联快照和 `DeleteAutoSnapshot=false`。派发后查询同地域的盘 ID。 [DeleteDisk](https://help.aliyun.com/zh/ecs/developer-reference/api-ecs-2014-05-26-deletedisk) |
| 华为云 EVS | `DeleteVolume` 前分别查存量快照与标准快照。存在回执时先核对 EVS 删除任务终态，再检查活动盘点。 [DeleteVolume](https://support.huaweicloud.com/api-evs/evs_04_2008.html) · [回收站说明](https://support.huaweicloud.com/usermanual-evs/evs_01_0100.html) |

释放须独立审批，活动操作与同盘扩容、挂卸盘、快照变更和退役互斥。在云管外也应暂停同一云盘的管理和备份任务，直至操作终结。派发前重新核对云端归属范围、快照、容量、计费与挂载状态。持久登记后最多派发一次，响应丢失时仅查证。连续两次有效精确查询缺失才能更新本地盘点和发件箱。限流、故障或可见资源使缺失证据归零。独立审批人可以提供证据后续查。

成功指活动盘点确认移除，具体留存期和账单由厂商决定。平台保留移除历史，回收站恢复后的盘可被新扫描重新发现。支持范围及权限仍需逐账号完成真实沙箱验收。

## 云盘快照盘点

应用 `0040_snapshot_inventory` 和 `0041_snapshot_schedules` 后，用原账号和地域配置运行以下任一命令，也可登记 `kind=snapshot` 的定时计划。

```sh
cloud-manager scan-tencent TENANT ACCOUNT REGION snapshot
cloud-manager scan-alibaba TENANT ACCOUNT REGION snapshot
cloud-manager scan-huawei TENANT ACCOUNT REGION snapshot
```

| 厂商 | 盘点方式 |
| --- | --- |
| 腾讯云 | CBS 按偏移续页，核对返回的快照为账号拥有的私有快照。 [DescribeSnapshots](https://cloud.tencent.com/document/product/362/15647) |
| 阿里云 | ECS 原样续传 `NextToken`，逐条核对快照地域。 [DescribeSnapshots](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-describesnapshots) |
| 华为云 | 默认按项目使用 V2 存量接口。支持 V5 的地域可在凭据配置设置 `"huawei_snapshot_api": "v5"`，通过按 ID 递增的标记盘点标准及存量快照。V5 完成须看到末页空结果。切换接口时旧游标会失效，重跑时从首段开始。 [V2 存量快照](https://support.huaweicloud.com/api-evs/evs_04_2021.html) · [V5 快照详情](https://support.huaweicloud.com/api-evs/ListSnapshotsDetailsV5.html) |

控制台资产清单支持云盘快照类型和源卷检索。API 返回 `parent_id`、厂商快照类别 `snapshot.class` 和已知逻辑容量 `snapshot.size_gib`。历史接口可返回 `previous_snapshot` 和 `snapshot`。筛选 `kind=snapshot` 的 CSV 追加 `source_volume_id`、`snapshot_class` 和 `size_gib`，拓扑按项目权限展示已纳管的源卷。

快照沿用同账号、同地域源卷的项目归属和版本。跨地域复制或来源未确认的快照先持久保存，等待可验证的源卷归属。源卷已删除且本地保留归属记录时，项目仍可查看快照。盘点证据若试图改换已确认的源卷，保留原记录和检查点。完整扫描中的缺失只标记为待核对。

## 创建云盘快照

应用 `0042_snapshot_creation` 并升级 API 和所有 Worker。账号须允许写入，凭据配置须显式设置 `"allow_snapshot_creation": true`。腾讯云、阿里云和华为云的云盘资产都可从控制台提交。API 使用 `POST /v1/tenants/{tenant}/projects/{project}/snapshots`。请求须带 `Idempotency-Key`，并在 `If-Match` 中传入源卷的当前归属版本。

```sh
cloud-manager operations create-snapshot TENANT PROJECT --idempotency-key KEY --if-match VOLUME_REVISION <<'JSON'
{"account":"account","region":"ap-guangzhou","volume_id":"disk-example","name":"backup-before-update"}
JSON
```

返回的 `Location` 指向统一项目操作记录。操作初始为 `awaiting_approval`，由独立审批人通过 `{Location}/approval` 批准。Worker 在发送前复核权限、源卷归属版本和厂商云盘状态。同一源卷的活动快照申请与挂卷、卸卷操作互斥。云盘已挂载时，申请须显式设置 `"allow_attached": true`，表示接受崩溃一致性。应用一致性依赖事前完成写入同步。平台内的互斥覆盖本系统发起的动作，云管平台外的变更需通过运维权限控制。

腾讯云使用 CBS 创建标签关联的快照。阿里云使用 ECS 创建标签关联的快照并传入持久化的 `ClientToken`。华为云由 `huawei_snapshot_api` 决定创建类型，默认 V2 创建存量快照并通过元数据关联。V5 创建标准快照并通过描述关联。V2 仅在预检确认卷已挂载且申请人已授权时发送 `force: true`。账号须能点查云盘、创建快照和读取本账号快照，并允许创建请求附带关联字段。 [腾讯云 CreateSnapshot](https://cloud.tencent.com/document/product/362/15648) · [阿里云 CreateSnapshot](https://help.aliyun.com/en/ecs/developer-reference/api-ecs-2014-05-26-createsnapshot) · [华为云 V2](https://support.huaweicloud.com/intl/zh-cn/api-evs/evs_04_2016.html) · [华为云 V5](https://support.huaweicloud.com/intl/en-us/api-evs/CreateSnapshotV5.html)

云端受理后，Worker 只读对账。确认账号地域、快照关联标记、源卷及可用状态后，同事务登记资产并发出 `snapshot.operation.succeeded`。回执丢失时仍可使用关联标记寻找唯一快照。证据不足进入 `needs_review`，独立复核人可通过 `{Location}/retry-observation` 恢复只读查询。本轮验收覆盖协议夹具和本地 PostgreSQL，真实厂商沙箱仍待验收。

## 删除云盘快照

应用 `0043_snapshot_deletion`，升级 API 和所有 Worker，并在对应账号的凭据配置显式设置 `"allow_snapshot_deletion": true`。控制台可从云盘快照资产发起删除。API 使用 `POST /v1/tenants/{tenant}/projects/{project}/snapshots/delete`。请求须带 `Idempotency-Key`，`If-Match` 使用该快照继承的源卷归属版本。

```sh
cloud-manager operations delete-snapshot TENANT PROJECT --idempotency-key KEY --if-match VOLUME_REVISION <<'JSON'
{"account":"account","region":"ap-guangzhou","asset_id":"snap-example","volume_id":"disk-example"}
JSON
```

操作初始为 `awaiting_approval`，独立审批后才可能发出删除。Worker 复核快照与源卷的关联、项目归属、快照类别及云端状态。源卷已移除时，只要保留了可校验的源卷归属，仍可处理遗留快照。同一源卷的活动快照创建与删除互斥。

| 厂商 | 适用条件和接口 |
| --- | --- |
| 腾讯云 | 仅删除正常、未锁定、未共享、无镜像引用且无活动自动快照策略引用的私有快照。请求使用 `DeleteBindImages: false`。 [CBS DeleteSnapshots](https://cloud.tencent.com/document/api/362/15645) |
| 阿里云 | 仅删除创建完成且无派生资源引用的手动快照。请求使用 `Force=false`。 [ECS DeleteSnapshot](https://help.aliyun.com/en/ecs/developer-reference/api-ecs-2014-05-26-deletesnapshot) |
| 华为云 | 按已审批的类别选择 V2 存量或 V5 标准删除。要求快照可用，保护备份快照和快照一致性组成员。V5 要求手动创建。 [EVS V2 DeleteSnapshot](https://support.huaweicloud.com/api-evs/evs_04_2017.html) · [EVS V5 DeleteSnapshot](https://support.huaweicloud.com/api-evs/DeleteSnapshotV5.html) |

发送记录落库后只读对账。连续两轮精确查询均返回完整的空结果时，同一事务标记资产删除、终结操作并提交 `snapshot.operation.succeeded`。泛化 404、分页不完整或来源错误都不能作为缺失证据。证据不足时，独立复核人可以恢复只读观测。较旧的盘点结果不会恢复确认删除的资产。已在本机 TLS 夹具和 PostgreSQL 中验收，真实厂商沙箱仍待验收。

## 从快照恢复到新云盘

应用 `0044_snapshot_restore` 并升级 API 和所有 Worker。凭据配置中的 `snapshot_restore_max_gib` 默认为 0。设置为正整数可启用恢复，同时限定单块恢复盘的容量。仅云账号所属项目可申请恢复，源快照须有可验证的源卷归属。控制台的快照资产行可发起恢复，API 使用 `POST /v1/tenants/{tenant}/projects/{project}/snapshots/restore`。

```sh
cloud-manager operations restore-snapshot TENANT PROJECT --idempotency-key KEY --if-match VOLUME_REVISION <<'JSON'
{"account":"account","region":"ap-guangzhou","asset_id":"snap-example","volume_id":"disk-example","name":"restored-volume","zone":"ap-guangzhou-2","disk_type":"CLOUD_SSD","size_gib":40,"encrypted":false}
JSON
```

`If-Match` 使用源卷归属版本。审批记录固定源快照、源卷、磁盘名称、可用区、盘型、容量和加密状态。恢复会创建一块未挂载的按需数据盘，源快照的加密状态必须与申请一致，容量须覆盖快照数据。源卷上的活动快照创建、删除和恢复互斥。

| 厂商 | 恢复与对账 |
| --- | --- |
| 腾讯云 | CBS 创建单块后付费数据盘，验证私有数据盘快照、关联标签及磁盘规格。目标盘型支持 `CLOUD_PREMIUM`、`CLOUD_SSD`、`CLOUD_BSSD`。 [CreateDisks](https://cloud.tencent.com/document/api/362/16312) |
| 阿里云 | ECS 创建后付费数据盘，以关联标签和 `SourceSnapshotId` 验证来源。目标盘型支持 `cloud_essd`、`cloud_ssd`、`cloud_efficiency`。归档快照须先恢复为可用类别。 [CreateDisk](https://help.aliyun.com/en/ecs/developer-reference/api-ecs-2014-05-26-createdisk) |
| 华为云 | 按类别核验 V2 存量或 V5 标准快照，再由 EVS 创建一块按需云硬盘。可用区和盘型须符合 EVS 的源快照约束。对账核对项目、描述标记与 `snapshot_id`，以原快照的加密属性创建。 [CreateVolume](https://support.huaweicloud.com/api-evs/evs_04_2003.html) |

放行发送后只读对账。Worker 通过厂商返回的资源 ID 或恢复专用标记核对唯一云盘，确认可用状态、目标规格与加密后，同事务写入项目归属、`restored_from` 拓扑关联及 `volume.operation.succeeded` 事件。回执丢失、证据不一致和独立复核的续查均沿用同一操作。真实厂商沙箱仍待验收。

## 将快照回滚到原云盘

应用 `0045_snapshot_rollback` 并升级 API 和 Worker。在对应账号的凭据配置中显式设置 `allow_snapshot_rollback` 为 `true`。控制台可从快照资产发起，API 入口为 `POST /v1/tenants/{tenant}/projects/{project}/snapshots/rollback`。`If-Match` 使用源卷归属版本。回滚会覆盖原卷上快照之后的写入。申请须确认覆盖，并经独立审批。

```bash
cloud-manager operations rollback-snapshot TENANT PROJECT --idempotency-key KEY --if-match VOLUME_REVISION <<'JSON'
{"account":"account","region":"ap-guangzhou","asset_id":"snap-example","volume_id":"disk-example","confirm_overwrite":true}
JSON
```

Worker 点查源快照和原卷，只受理厂商确认当前未挂载的原数据盘。同一源卷的快照创建、删除、恢复、回滚以及挂卸载与活动回滚互斥。发送记录先于云端请求落库，回执丢失时保留操作和互斥状态，等待证据。

| 厂商 | 回滚和完成证据 |
| --- | --- |
| 腾讯云 | `ApplySnapshot` 返回请求 ID。独立复核人将厂商证据引用与原请求 ID 一同记录。 [腾讯云 ApplySnapshot](https://cloud.tencent.com/document/api/362/15643) |
| 阿里云 | `ResetDisk` 返回请求 ID。独立复核人根据账号、地域、源快照和原卷核对厂商证据。可回滚标准及极速快照。 [阿里云 ResetDisk](https://help.aliyun.com/zh/ecs/developer-reference/api-ecs-2014-05-26-resetdisk) |
| 华为云 | V2 存量快照回执确认目标卷，由独立复核人记录完成证据。V5 标准快照按原回执的 Job ID 在相同项目和地域内查询，终态须匹配原卷，支持独立复核人恢复只读查询。 [华为云 V2](https://support.huaweicloud.com/api-evs/evs_04_2020.html) · [华为云 V5](https://support.huaweicloud.com/api-evs/RollbackSnapshotV5.html) · [华为云 ShowJob](https://support.huaweicloud.com/api-evs/evs_04_0054.html) |

结果待复核时，审批人可通过控制台或 `/operations/{operation}/resolution` 记录独立核验的结果，引用工单或厂商审计记录。厂商请求 ID 已保存时须提供同一 ID。Job ID 仍可用的华为云 V5 操作也可调用 `/operations/{operation}/retry-observation`。终态与发件箱事件同事务记录。真实厂商沙箱仍待验收。

## 从已关机实例制作系统盘镜像

运行 `cloud-manager migrate` 应用 `0048_instance_image_reservations` 和 `0049_image_creation` 后升级 API 和 Worker。在账号凭据中设置 `allow_image_creation=true` 启用制作。控制台的已关机实例行提供申请入口。API 使用 `POST /v1/tenants/{tenant}/projects/{project}/images`，提交 `account`、`region`、`instance_id` 和 `name`，并携带 `Idempotency-Key` 与源实例归属版本 `If-Match`。名称为 2 至 60 个字符，以英文字母开头，可包含数字、下划线和连字符。

申请需独立审批。同一实例的电源、挂卸盘、删除、显式归属转移和其他镜像制作与活动申请互斥。Worker 在发送前点查厂商状态，确认实例已关机。腾讯云发送 `ForcePoweroff=false`，华为云调用新版 IMS 系统盘镜像接口。阿里云按实例创建镜像会对所有挂载云盘创建快照，因此只受理厂商完整点查确认仅挂载系统云盘的实例。源实例在制作完成前须保持关机和磁盘配置稳定。[腾讯云 CreateImage](https://cloud.tencent.com/document/product/213/16726) · [阿里云 CreateImage](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-createimage) · [华为云 CreateImageInSafeMode](https://support.huaweicloud.com/api-ims/ims_03_0603_1.html)

发送记录先于写请求落库。Worker 在原账号与地域核对唯一的关联标记和镜像状态，已收到镜像 ID 时还须匹配原回执。华为云收到任务回执时，先读取同一 IMS 任务并核对类型和目标镜像。常规观测约 30 分钟。证据冲突或超出观测次数时进入待复核，保留源实例预约，可由独立复核人恢复只读查询。镜像可用后，同事务登记项目归属、源实例关系及 `image.operation.succeeded`，并释放源实例预约。真实厂商沙箱仍待验收。[华为云 ShowJobProgress](https://support.huaweicloud.com/api-ims/ims_03_0911.html)

## 跨地域复制自有镜像

运行 `cloud-manager migrate` 应用 `0050_image_copy_reservations` 和 `0051_image_copy` 后升级 API 和 Worker。在源云账号凭据中设置 `allow_image_copy=true` 启用复制。控制台从自有镜像资产发起，API 使用 `POST /v1/tenants/{tenant}/projects/{project}/images/copy`。请求提交源 `account`、`region`、`asset_id`，以及 `destination_region`、`destination_account`、`name`，并携带 `Idempotency-Key` 和源镜像归属版本 `If-Match`。目标镜像名称为 2 至 60 个字符，以英文字母开头，可包含数字、下划线和连字符。两端账号须归当前平台项目且启用写入。

| 厂商 | 目标配置和恢复依据 |
| --- | --- |
| 腾讯云 | 源和目标使用同一账号，目标地域须在凭据配置中。使用 `SyncImages` 返回的目标地域和镜像 ID 对账。回执缺少可验证目标 ID 时保留待复核，禁止仅凭同名镜像认领。 [SyncImages](https://cloud.tencent.com/document/api/213/15711) |
| 阿里云 | 源和目标使用同一账号，目标地域须在凭据配置中。传入持久 `ClientToken` 和关联标记。省略加密选项，由厂商保留源加密状态或按目标账号的默认加密策略加强。 [CopyImage](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-copyimage) |
| 华为云 | 指定同一企业账号下另一个已登记、已验证的目标 IAM 项目。源凭据配置 `huawei_image_copy_agency`，并为该委托配置目标地域所需权限。Worker 从目标令牌响应获取项目名称。当前只提交可用的未加密私有系统盘镜像。使用任务和目标项目回执确认，回执丢失时按目标项目、名称和关联描述分页确认唯一结果。 [CopyImageCrossRegion](https://support.huaweicloud.com/api-ims/ims_03_0628.html) · [ShowJobProgress](https://support.huaweicloud.com/api-ims/ims_03_0911.html) |

独立审批前后均校验两端权限、源镜像归属版本和凭据代次。活动复制与源镜像删除、显式归属转移及其他复制互斥。写请求只发送一次。已保存目标 ID 时，观测结果须匹配原回执。证据不符时进入待复核并保留源镜像预约。独立复核可授权轮换后的凭据继续只读核查，源归属和标签映射仍须匹配冻结记录。确认目标镜像可用后，同事务登记目标资产、记录终态事件并释放预约。跨地域来源保存在同一项目的操作详情。真实厂商沙箱仍待验收。

## 删除自有镜像

运行 `cloud-manager migrate` 应用 `0046_image_deletion` 和 `0047_image_deletion_outbox` 后升级 API 和 Worker。账号凭据中的 `allow_image_deletion` 默认为关闭。控制台可从自有镜像资产发起申请，也可调用 `POST /v1/tenants/{tenant}/projects/{project}/images/delete`，提交 `account`、`region`、`asset_id`，并携带 `Idempotency-Key` 和当前镜像归属版本 `If-Match`。

已纳管的实例、待执行的实例申请或启用的服务目录模板引用镜像时，删除申请返回 409。镜像删除待审批、执行或复核时，对同一镜像的新实例和目录发布申请也会被拦截。活动删除操作期间也禁止显式转移镜像的项目归属。返回的 `Location` 指向统一项目操作详情。独立审批后，Worker 再核对授权、依赖和厂商镜像状态。

| 厂商 | 点查与删除策略 |
| --- | --- |
| 腾讯云 | 点查 `PRIVATE_IMAGE` 且处于 `NORMAL` 的镜像。删除传 `DeleteBindedSnap=false`，共享限制由厂商执行。 [DescribeImages](https://cloud.tencent.com/document/api/213/15715) · [DeleteImages](https://cloud.tencent.com/document/api/213/15716) |
| 阿里云 | 点查本地域的自有、可用、未共享、未被实例使用的镜像，发送 `Force=false`。 [DescribeImages](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-describeimages) · [DeleteImage](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-deleteimage) |
| 华为云 | 按镜像 ID 查询并复核 IAM 项目，要求可用、未保护的私有镜像，发送 `delete_backup=false`。 [ListImages](https://support.huaweicloud.com/api-ims/ims_03_0602.html) · [GlanceDeleteImage](https://support.huaweicloud.com/api-ims/ims_03_0706.html) |

发送记录先于外部请求落库。Worker 连续两次按原镜像 ID 确认缺失后，在同一事务写入删除标记、审计终态及 `image.operation.succeeded` 事件。异常结果转入 `needs_review`。独立审批人可通过控制台或 `/operations/{operation}/retry-observation` 恢复只读核查。删除请求只发一次，关联快照与备份保留。真实厂商沙箱仍待验收。
