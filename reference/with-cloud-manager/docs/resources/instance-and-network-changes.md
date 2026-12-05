# 实例和网络资源变更

[返回云管文档目录](../../README.md)

## 实例删除

项目操作者可调用 `GET /v1/tenants/{tenant}/projects/{project}/instance-operations/deletion-preview`，传入 `account`、`region`、`asset_id`。响应提供当前归属版本、本地删除保护、盘点已知卷关联数及审批要求。`provider_supported` 表示该厂商有保盘删除路径。凭据开关及实际可删条件由 Worker 在发送前核实。关联数来自最近盘点。

管理员可在数据库按租户、账号、区域和实例登记保护。提交、批准及 Worker 发送前都会检查保护。

```sql
INSERT INTO cmp_protected_instances (scope_id, external_id)
SELECT s.scope_id, o.external_id
FROM cmp_inventory_scopes AS s JOIN cmp_inventory_objects AS o USING (scope_id)
WHERE (s.tenant_id, s.account_id, s.region, s.kind, o.external_id) =
      ('tenant-id', 'account-id', 'region', 'instance', 'instance-id');
```

厂商配置默认禁用删除。已认证的沙箱凭据配置可设置 `"allow_instance_delete": true`，并且云端角色须具备该作用域内的读取和删除权限。删除始终要求独立审批。

- AWS 要求受验证的账号和实例、已识别的 EBS 根卷，以及所有返回的 EBS 映射明确标记保留。Worker 仅根据同账号、同区域、同 ID 的 `terminated` 状态自动确认完成。实例本地存储随实例终止而丢失。[EC2 终止实例](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/terminating-instances.html)
- OpenStack 要求 Nova 2.51 实例详情返回准确的项目、实例和完整挂载卷保留策略。Worker 按厂商请求 ID 关联 `compute_terminate_instance` 完成事件。站点无法提供匹配证据时，操作进入人工复核。实例本地磁盘随删除回收。[Nova 实例详情](https://docs.openstack.org/api-ref/compute/#show-server-details) · [Nova 操作详情](https://docs.openstack.org/api-ref/compute/#show-server-action-details)
- 阿里云仅释放已停止、按量付费且明确无操作锁的 ECS。Worker 交叉核对实例状态，确认完整挂载清单中恰好有一块系统盘及所有云盘的 `DeleteWithInstance=false`，将云盘 ID 和可用区与派发记录一起提交，再以 `Force=false` 单次发送。任一云盘仍挂载、缺失或无法确认时，平台保留待复核或继续只读观测。安全锁可能覆盖云盘保留策略。[阿里云 DeleteInstance](https://www.alibabacloud.com/help/zh/ecs/developer-reference/api-ecs-2014-05-26-deleteinstance) · [阿里云 DescribeDisks](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-describedisks)
- 华为云要求按量付费实例已关机、已在云端卸下云系统盘，且未锁定、无在途任务。Worker 核对实例详情和挂载列表，确认余下数据盘均标记保留，将可用区和原云盘清单与派发记录一同提交。删除请求显式保留数据盘和弹性公网 IP。自动结案要求连续两轮通过原 ECS 任务核对实例删除成功，通过 EVS 逐盘确认同项目、同可用区内的原盘仍在且已从该实例解绑。共享盘可以继续挂载到其他实例。云盘缺失或读回异常时，保留资产并继续只读观测或进入待复核。[华为云卸载云硬盘](https://support.huaweicloud.com/intl/zh-cn/usermanual-evs/evs_01_0003.html) · [华为云 DeleteServers](https://support.huaweicloud.com/api-ecs/ecs_02_0103.html) · [华为云 ShowJob](https://support.huaweicloud.com/api-ecs/ecs_02_0901.html) · [华为云 EVS 云盘详情](https://support.huaweicloud.com/intl/en-us/api-evs/evs_04_2007.html)
- 腾讯云销毁 CVM 时会释放系统盘。当前保盘删除入口返回 `provider_supported=false`，单项和批量受理均拒绝该动作。[腾讯云销毁实例](https://cloud.tencent.com/document/product/213/15723) · [腾讯云实例生命周期](https://cloud.tencent.com/document/product/213/4856)

厂商检查与删除是两个请求。应通过站点权限或变更窗口避免并发修改挂载与销毁策略。厂商断连、404 和本地盘点移除均不足以确认删除。Worker 在写入成功或失败终态前重新核对请求人的授权及账号和资产版本。授权失效时进入待复核，保留原厂商请求 ID。确认成功时，操作结果、资产移除记录和实例配额在同一事务结算，后续扫描忽略该实例的迟到结果。人工处置须由对当前资产及账号仍有访问权的项目独立审批人记录，资产继续由盘点核实。

应用迁移 `0203_instance_deletion_observation`、`0206_instance_deletion_preservation` 和 `0210_huawei_deletion_preservation` 后，先升级 Worker，再部署 API。独立审批人可从操作详情恢复保盘删除的只读观测，或运行 `cloud-manager operations retry-observation TENANT PROJECT OPERATION --evidence-ref REF`。AWS 须读到同账号、同地域、同实例的明确 `terminated` 状态。OpenStack 须核对原 Nova 请求。华为云续查须保留原任务回执和派发前云盘清单，Worker 凭据须能读取 ECS 任务和 EVS 云盘详情。缺少原回执或旧操作缺少清单时进入人工复核。对于已记录派发且队列异常的受支持操作，可附加 `--repair-queue` 沿用原操作 ID 修复队列。旧版 Worker 无法领取新版华为云续查主题。账号冻结后，当前独立审批人仍可在凭据和资产归属可核对的情况下执行只读续查。

阿里云 Worker 凭据须能读取完整挂盘清单，以及使用 `ecs:DescribeInstanceStatus` 查询状态。自动结案要求连续两轮确认原地域的实例明细和状态均为空，且清单中的每块云盘仍在原可用区、按量计费、处于 `Available` 并已解除挂载。派发响应丢失时使用原清单续查，清单内的盘未确认前无法登记成功。缺少派发前清单的旧操作沿用独立人工复核。云盘库存由盘点更新。[阿里云状态查询及 RAM 权限](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-describeinstancestatus)

## 三家优先云单实例退役

退役释放按量付费的腾讯云 CVM、阿里云 ECS 或华为云 ECS 及其系统盘。先备份需保留的数据和快照、停止实例并卸载数据盘。执行 `cloud-manager migrate` 应用 `0205_instance_retirement_evidence` 和 `0207_tencent_retirement_disk_evidence` 后升级 Worker，再部署新版 API。迁移拦截旧版 Worker 缺少新证据时的成功结案，已派发任务由新版 Worker 接续观测。账号须处于可写状态，目标账号的 Worker 凭据配置需单独开启 `allow_instance_retirement`，默认关闭。保盘删除与批量操作各有独立的配置和合同。[腾讯云退还实例](https://cloud.tencent.com/document/api/213/15723) · [阿里云释放实例](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-deleteinstance) · [华为云删除服务器](https://support.huaweicloud.com/api-ecs/ecs_02_0103.html)

控制台在满足本地关机条件的已观测实例行提供「申请退役」。预览读取当前实例版本及唯一已盘点的关联盘，Worker 在发送前确认它是系统盘。阿里云和华为云应先盘点实例和云盘，预览可从云盘的反向挂载关系找到关联盘。申请人填写完整实例 ID 确认影响。HTTP 预览路径为 `GET /v1/tenants/{tenant}/projects/{project}/instance-operations/retirement-preview`，查询参数为 `account`、`region` 和 `asset_id`。提交将末尾的 `retirement-preview` 改为 `retire` 并使用 `POST`，`If-Match` 使用预览中的实例版本。

```bash
cloud-manager operations preview-retire tenant-id project-id \
  --account tencent-account --region ap-guangzhou --asset-id ins-example
cloud-manager operations retire-instance tenant-id project-id \
  --if-match 1 --idempotency-key retire-example <<'JSON'
{"account":"tencent-account","region":"ap-guangzhou","asset_id":"ins-example","system_disk_id":"disk-example","confirm_asset_id":"ins-example"}
JSON
```

受理固定实例、盘点系统盘及各自的归属版本。活动操作及待复核状态预约实例和系统盘，拦截归属转移以及冲突的挂盘和快照写入。单次发送前复核平台保护、当前授权、独立审批及适用的外部工单。各厂商核验和回查证据如下。

| 厂商 | 派发前复核 | 派发后的每轮证据 |
| --- | --- | --- |
| 腾讯云 | 实例关机，按小时计费，销毁保护明确关闭，只挂载确认过的 CBS 系统盘。单次调用 `TerminateInstances`，显式保留包年包月数据盘。 [实例点查](https://cloud.tencent.com/document/api/213/15728) | `DescribeInstances`、`DescribeInstancesStatus` 和按原 `DiskIds` 查询的 `DescribeDisks` 均返回完整空集。旧版观测记录无法抵扣这两轮证据。 [实例状态查询](https://cloud.tencent.com/document/api/213/15738) · [CBS 磁盘点查](https://cloud.tencent.com/document/product/362/16315) |
| 阿里云 | 实例关机，按量付费，无操作锁，释放保护明确关闭。唯一系统盘为非共享云盘，随实例释放，自动快照设置为保留。还须通过 `DescribeInstanceStatus` 点查同一实例的关机状态。该 RAM 操作的资源范围为 `*`。单次调用 `DeleteInstance`，使用常规关机模式并保留订阅释放限制。 [实例点查](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-describeinstances) · [云盘点查](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-describedisks) | 实例明细、独立实例状态及系统盘按原地域和原 ID 查询，三份结果都须为空且完整。旧版观测记录无法抵扣这两轮证据。 [实例状态查询与 RAM 授权](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-describeinstancestatus) |
| 华为云 | 实例关机，按需付费，无锁且无进行中的任务。实例、挂载列表与 EVS 点查一致，唯一非共享启动盘设置为随实例删除。单次调用 `DeleteServers`，显式保留弹性公网 IP。 [实例点查](https://support.huaweicloud.com/api-ecs/ecs_02_0104.html) · [EVS 云盘点查](https://support.huaweicloud.com/api-evs/evs_04_2007.html) | 厂商任务成功且匹配实例 ID，ECS 和 EVS 点查均返回各自明确的资源不存在状态。 [任务状态](https://support.huaweicloud.com/api-ecs/ecs_02_0901.html) |

自动结案要求连续两轮满足对应证据。回收态、资源仍存在、限流和部分结果都会打断连续观测。Worker 在读取前和结案时复核实例、系统盘及当前观测权限。确认事务记录实例移除、实例配额释放、操作终态、审计和发件箱。腾讯云和华为云的系统盘移除也在同一事务提交，并使旧云盘盘点租约失效。阿里云的云盘库存随盘点更新。

腾讯云的已派发操作可在回执丢失后沿原实例和系统盘只读观测。若转为待复核，独立审批人可通过操作详情或 `cloud-manager operations retry-observation` 恢复。阿里云和华为云须持原回执恢复只读观测。真实沙箱须验证实际权限、状态、回执和系统盘释放语义。

## 卷挂载和卸载

通过 `instance-operations` 提交 `attach-volume` 或 `detach-volume`，并提供 `volume_id` 和 `volume_revision`。`volume_revision` 取自卷当前的 `ownership_revision`。实例和卷必须在同一账号、区域和归属项目。每个动作同时占用实例与卷，直到确认完成、失败或经人工处置。挂载可按项目策略要求审批。卸载始终要求独立审批，申请人须在来宾系统完成文件系统卸载，再提交 `guest_unmounted: true`。此字段记录申请人的确认。

厂商凭据配置通过 `"allow_volume_changes": true` 开启卷写入。当前支持单挂载数据卷。AWS 挂载还须提供 `/dev/sdf` 至 `/dev/sdp` 之间的 `device`，并要求实例和卷位于同一可用区。Nova 使用 Compute 2.79 指定保留卷，设备由 Nova 分配。挂载完成及卸载发送前均检查 Nova 的保留策略。Worker 保护根卷和无法确认能安全卸载的卷，卸载请求使用厂商的常规模式。[AWS EBS 挂载](https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_AttachVolume.html) · [AWS EBS 卸载](https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_DetachVolume.html) · [Nova 卷挂载](https://docs.openstack.org/api-ref/compute/#attach-a-volume-to-an-instance)

腾讯云、阿里云和华为云均要求实例和数据卷在同一可用区。Worker 读取云端卷和实例，再复核本地账号、资源及审批人代次。腾讯云使用 CBS 的非共享弹性数据盘，沿用经点查确认的卷保留设置。阿里云只挂载可独立卸载的非共享数据盘，显式提交卷保留和非启动属性。华为云使用项目内的 EVS 与 ECS 接口，挂载可提供 `/dev/sdf` 至 `/dev/sdp` 内的设备名，并从实例侧确认盘符及卷保留设置。卸载使用常规模式。 [腾讯云挂载](https://cloud.tencent.com/document/api/362/16313) · [腾讯云卸载](https://cloud.tencent.com/document/product/362/16316) · [阿里云挂载](https://www.alibabacloud.com/help/zh/ecs/developer-reference/api-ecs-2014-05-26-attachdisk) · [阿里云卸载](https://www.alibabacloud.com/help/zh/ecs/developer-reference/api-ecs-2014-05-26-detachdisk) · [华为云挂载](https://support.huaweicloud.com/api-ecs/ecs_02_0605.html) · [华为云卸载](https://support.huaweicloud.com/api-ecs/ecs_02_0606.html)

挂载和卸载各最多发送一次。恢复时 Worker 只读核对厂商报告的挂载关系。卸载成功要求卷仍存在且处于可用状态。双向关联、卷状态及操作审计在同一事务保存，写入完成时会废止两个作用域正在使用的盘点租约。观测失败的操作保留实例和卷的互斥。

应用 `0204_volume_relationship_observation` 并升级 API 和 Worker 后，独立审批人可从操作详情选择恢复只读观测，或运行 `cloud-manager operations retry-observation TENANT PROJECT OPERATION --evidence-ref REF`。已派发操作出现队列异常时可附加 `--repair-queue`。账本保留原操作 ID、厂商回执和目标实例及云盘。新 Worker 在读厂商前和提交结果时都核对当前复核授权、两项资产的归属版本及账号凭据。写入冻结期间仍可独立续查，凭据换代要求重新评估。挂卸盘的成功结案须以厂商关系回读为依据，人工处置可登记失败证据。

## 创建 EC2 实例

`POST /v1/tenants/{tenant}/projects/{project}/instances` 在项目持有且已启用写入的 AWS 账号中受理单实例创建。请求带 `Idempotency-Key`，正文中 `network_id` 填 AWS 子网 ID。

```json
{
  "account": "account-a",
  "region": "us-east-1",
  "name": "batch-worker",
  "image_id": "ami-0123456789abcdef0",
  "size": "t3.micro",
  "network_id": "subnet-0123456789abcdef0",
  "security_group_id": "sg-0123456789abcdef0"
}
```

AMI、子网和安全组须已在同项目、账号及区域盘点。子网和安全组须属于同一 VPC。API 按账号和区域检查可用规格，Worker 的 AWS 凭据配置使用 `"instance_create_sizes": ["t3.micro"]` 独立限定厂商写权限。空列表禁止创建。提交禁用公网 IPv4 自动分配，要求 IMDSv2，卷保留策略沿用 AMI 配置。通过 `cmp_instance_approval_rules` 为项目配置 `create` 可要求独立批准。

```sql
INSERT INTO cmp_instance_offerings (tenant_id, account_id, region, size)
VALUES ('tenant-id', 'account-a', 'us-east-1', 't3.micro');
```

操作、参数、厂商幂等令牌、配额预留和审计在同一事务保存。`202` 返回操作 `Location`，未核实厂商结果前 `asset_id` 为空。`max_managed_instances` 默认 100，独立于活动操作上限。已创建实例继续占用配额。确认失败或平台核实该实例删除时释放额度。

AWS 受理结果不明时，Worker 按令牌只读查询，匹配账号、区域、AMI、规格、子网和安全组后才接受结果。首次发送后三分钟内，空结果可触发一次同令牌、同参数和同子网的 AWS 幂等重放。其后继续只读观测。观察到 `running` 才原子提交实例、项目归属、操作终态和审计。超出观测预算进入 `needs_review`，额度继续保留。[EC2 `RunInstances` 幂等性](https://docs.aws.amazon.com/ec2/latest/devguide/ec2-api-idempotency.html#run-instances-idempotency)

## 创建 OpenStack 实例

同一个 `/instances` 入口接收 OpenStack 账号下的创建请求。`region` 填 Keystone 目录区域，`image_id`、`network_id` 和 `security_group_id` 分别填 Glance 镜像、Neutron 网络和安全组 UUID。`size` 填 Nova flavor ID。镜像、网络和安全组须已盘点到同一项目。对 OpenStack 账号同样需要登记 `cmp_instance_offerings`，并在 Worker 凭据文件中通过 `instance_create_sizes` 启用允许的 flavor。

Nova 创建需要 Compute 2.52，以一次请求写入专用关联标签。响应中的实例 UUID 会与操作一起保存。响应丢失时，Worker 在原 Keystone 项目和区域按标签查询，要求搜索结果唯一且完整。点查用支持原始 flavor ID 的 Compute 2.46，并核对项目、实例、标签和镜像。实例进入 `ACTIVE` 后，还须通过 Neutron 验证单一端口绑定了请求的网络和安全组。`ERROR`、作用域或属性不符以及观测耗尽均进入人工复核，配额仍保留。[Nova 创建 API](https://docs.openstack.org/api-ref/compute/#create-server) · [Neutron 端口 API](https://docs.openstack.org/api-ref/network/v2/#list-ports)

## 创建腾讯云 CVM 和阿里云 ECS 实例

沿用同一个 `/instances` 入口、`Idempotency-Key`、项目规格表 `cmp_instance_offerings` 和可选的项目独立审批规则。Worker 私有凭据配置须通过 `instance_create_sizes` 明确列出允许创建的机型，空列表关闭创建。镜像、子网或交换机、安全组均须已盘点到当前项目、账号和区域。

| 厂商 | 请求字段与创建行为 |
| --- | --- |
| 腾讯云 CVM | `network_id` 填子网 ID。Worker 点查子网所在 VPC 和可用区，再复核本地授权与适用的审批。创建单台按小时计费 CVM，不分配公网 IP，沿用自有镜像的登录设置。 [腾讯云 RunInstances](https://cloud.tencent.com/document/api/213/15730) · [腾讯云 DescribeSubnets](https://cloud.tencent.com/document/api/215/15784) |
| 阿里云 ECS | `network_id` 填交换机 ID。交换机和安全组须属于同一个 VPC。创建单台按量 ECS，公网带宽为零，禁用镜像预置密码，强制实例元数据使用 IMDSv2。 [阿里云 RunInstances](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-runinstances) |

两家都用持久化的 `ClientToken` 提交单次创建，并在同一请求写入专用关联标签。响应未知时，Worker 在原账号和区域按该标签只读查询。只有结果唯一，标签、名称、镜像、机型、子网和安全组均匹配且实例已运行，才原子确认资产和操作。厂商若返回实例 ID，观测结果还须匹配该 ID。关联标签仅供厂商对账，资产列表和事件均不展示它。证据冲突或观测耗尽转入人工复核，保留配额。[腾讯云 DescribeInstances](https://cloud.tencent.com/document/api/213/15728) · [阿里云 DescribeInstances](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-describeinstances)

## 创建华为云 ECS 实例

在同一个 `/instances` 入口传入当前项目已盘点的自有镜像、VPC 子网 ID 和安全组。名称由英文字母、数字、下划线和连字符组成，须以字母或数字开头。使用 `cmp_instance_offerings` 及 Worker 凭据的 `instance_create_sizes` 启用对应机型。凭据配置还须设置 `huawei_root_volume_type`，支持 `SAS`、`GPSSD`、`SSD` 和 `ESSD`。

Worker 点查子网所属项目、VPC、Neutron 网络和 IPv4 子网，再复核本地授权及适用的审批。在原 IAM 项目中创建单台按需实例，不申请公网 IP，沿用自有镜像登录设置。持久化的创建令牌派生为 UUID 格式的 `X-Client-Token`，并独立派生用于只读恢复的标签。[华为云 CreateServers](https://support.huaweicloud.com/api-ecs/ecs_02_0101.html) · [请求幂等性说明](https://support.huaweicloud.com/api-ecs/zh-cn_topic_0000001105258814.html) · [华为云 ShowSubnet](https://support.huaweicloud.com/api-vpc/vpc_subnet01_0002.html)

收到任务回执时，先核对原任务 ID、创建任务类型和目标实例。响应丢失时，在原 IAM 项目按关联标签查找唯一结果。两条路径均点查运行中的实例和标签，核对镜像、机型、计费方式和安全组，并核对实际网卡的 Neutron 网络及 IPv4 子网。Worker 按同一创建意图只发一次写请求。证据不符时保留配额并进入人工复核。[华为云 ShowJob](https://support.huaweicloud.com/api-ecs/ecs_02_0901.html) · [华为云 ListServersDetails](https://support.huaweicloud.com/api-ecs/zh-cn_topic_0094148850.html) · [华为云 ListServerInterfaces](https://support.huaweicloud.com/api-ecs/ecs_02_0505.html)

腾讯云、阿里云、华为云和 OpenStack 的创建点查确认实例运行后，如果库存仍记录该厂商的创建中状态，会在同一事务写入已核实的名称、运行状态和机型，并保存操作终态及发件箱。已经观测到的停止等其他生命周期状态保留。此前开始的盘点无法在创建确认后提交旧页。

三家优先云的实例创建回读会拦截与私网创建意图冲突的公网地址。腾讯云核对实例公网地址列表，阿里云同时核对实例公网地址和 EIP 绑定，华为云核对浮动 IP 及网卡关联的弹性公网地址。厂商明确报告此类地址时，操作进入待复核并保留原回执和创建额度。独立审批人可在厂商地址解绑后按原意图只读续查。该检查使用厂商返回的地址绑定信息，实际网络可达性由现场验收核实。 [腾讯云实例字段](https://cloud.tencent.com/document/api/213/15753#Instance) · [阿里云实例点查](https://help.aliyun.com/zh/ecs/developer-reference/api-ecs-2014-05-26-describeinstances) · [华为云实例详情](https://support.huaweicloud.com/api-ecs/ecs_02_0104.html)

## 恢复创建观测

AWS、OpenStack、腾讯云、阿里云和华为云的独立审批人均可向 `{Location}/retry-observation` 提交 `{"evidence_ref":"case/123"}`，对原请求继续只读核实。续查使用同一云账号的当前凭据及审批授权，因此可以在凭据轮换或原申请人离开后继续。Worker 会再次检查该审批人和凭据的代次。相同审批人和证据引用可重放同一次决定。确认没有创建实例后可经 `/resolution` 记录失败并释放额度。

## 网络资源管理模式

腾讯云、阿里云和华为云的 VPC、子网、安全组、弹性公网 IP、负载均衡和公网 DNS 托管区可在「资源清单 → 网络资源管理模式」切换为 `observe`（仅观察）、`platform`（平台管理）或 `external`（外部系统管理）。未配置的资源继续沿用账号策略。启用前先更新所有 API 和操作 Worker，存储复用 `0245_asset_management_modes`。

策略在受理、审批及派发前复核。VPC 策略约束直接子网和安全组的创建与删除，安全组策略同时约束规则创建与撤销。弹性公网 IP 策略约束绑定、解绑和释放。负载均衡的策略覆盖实例、监听器和目标组改名，以及后端成员挂载、摘除和权重调整。公网 DNS 按托管区应用策略，覆盖记录新增、更新、启停和删除。涉及目标资源或父资源的相关写入尚未结清时，切换模式返回 409。盘点和已派发操作的结果回读可继续。

三云直接创建实例以及通过项目服务目录发起的创建均受目标子网和安全组策略约束。发布模板、新申请受理和批准时，任一依赖处于仅观察或外部管理即返回 `403`。Worker 派发前复核同一条件。尚未结清的创建会使这两项依赖的模式切换返回 `409`。只读回执查询和已派发创建的结果观测继续可用。

应用 `0250_launch_network_policy` 后，数据库在模板入库、创建意图入库、审批、首次派发登记及模式写入时复核限制。混合部署和应用回退期间保留该迁移，旧版 API 遇到数据库拒绝时返回 `503`。旧版 Worker 被拦截后继续轮询，保留被拦截任务的租约和原操作回执，现版 Worker 在租约到期后结案。切换前排空已登记派发的旧 Worker，已派发操作继续按原流程对账。[实例网络策略回退演练](../acceptance/local-recovery.md#实例网络策略回退演练)

使用 `GET /v1/tenants/{tenant}/projects/{project}/assets/network-resources/{kind}/{asset}/management?account=ACCOUNT&region=REGION` 读取。通过同路径 PUT 设置，携带当前 ETag 和 `ownership_revision`。首次配置使用 `If-Match: "0"`。允许的 `kind` 为 `network`、`subnet`、`security-group`、`elastic-ip`、`load-balancer` 和 `dns-zone`。公网 DNS 托管区使用 `region=global`。

```sh
cloud-manager assets network-management TENANT PROJECT ACCOUNT REGION network VPC_ID
cloud-manager assets network-management TENANT PROJECT ACCOUNT global dns-zone ZONE_ID
cloud-manager assets network-management-set TENANT PROJECT ACCOUNT REGION network VPC_ID 0 <<'JSON'
{"mode":"external","ownership_revision":"1"}
JSON
```

## 托管服务与统一资产管理入口

腾讯云、阿里云和华为云的托管数据库、缓存、对象存储桶和 Kubernetes 集群支持 `observe`、`platform` 和 `external`。策略覆盖数据库改名和从源实例发起的时间点恢复、缓存改名、桶版本控制和默认加密，以及集群中的工作负载副本数调整。按资产复核受理、审批和派发。切换需要项目管理员权限、资产归属版本及管理模式 ETag。挂起审批、排队、派发、观察和待复核的写入会阻止切换。盘点与已派发操作的只读核实可继续。模式变更写入项目审计。

统一接口为 `GET` 或 `PUT /v1/tenants/{tenant}/projects/{project}/assets/{kind}/{asset}/management?account=ACCOUNT&region=REGION`。服务种类使用 `database-instance`、`cache-instance`、`object-bucket` 或 `kubernetes-cluster`。`object-bucket` 和 `dns-zone` 使用 `region=global`。统一接口也接受上述网络种类、`volume`、`snapshot` 和 `image`。原云盘与网络管理 API 和 CLI 仍可使用。资产列表的可选 `management_class` 为 `volume`、`network`、`service` 或 `artifact`，控制台据此显示入口。升级所有 API 和操作 Worker 后再配置托管服务策略。

```sh
cloud-manager assets management TENANT PROJECT ACCOUNT global object-bucket BUCKET_ID
cloud-manager assets management-set TENANT PROJECT ACCOUNT REGION database-instance DB_ID 0 <<'JSON'
{"mode":"observe","ownership_revision":"1"}
JSON
```

## 快照与镜像管理模式

腾讯云、阿里云和华为云的快照与自有镜像通过同一资产接口、CLI 和控制台配置 `observe`、`platform` 或 `external`。快照继承源云盘的项目归属和归属版本，并单独记录自己的管理模式。快照策略覆盖删除、从快照恢复云盘和原盘回滚。创建快照和原盘回滚还须通过源云盘的策略。镜像策略覆盖删除和跨地域复制，实例的生命周期策略覆盖从该实例创建镜像。仅覆盖电源动作的实例策略仍按原规则执行。

模式校验覆盖受理、审批和派发。相关操作尚未结清时，模式切换返回 `409`，其中包括以快照或镜像为源的异步操作。已派发操作可继续只读核实，模式变更写入项目审计。启用新策略前先升级全部 API 和操作 Worker。

```sh
cloud-manager assets management TENANT PROJECT ACCOUNT REGION snapshot SNAPSHOT_ID
cloud-manager assets management TENANT PROJECT ACCOUNT REGION image IMAGE_ID
```

## 独立审批接管

应用 `0246_asset_management_takeover` 并升级全部 API 副本后，通过资产详情恢复平台写权限时，项目管理员提交接管申请，项目审批人独立批准或拒绝。任何恢复原本受限写权限的直接修改，包括缩小实例限制范围，都会使原管理接口返回 `409 management_takeover_required`。管理员可直接设置更严格的策略。申请待定时继续执行原策略。

统一路径为 `/v1/tenants/{tenant}/projects/{project}/assets/{kind}/{asset}/management/takeover?account=ACCOUNT&region=REGION`，实例使用 `kind=instance`。`GET` 返回当前有效的 `pending` 或 `null`。`POST` 携带管理模式 ETag、目标 `mode`、`ownership_revision`，实例可附 `coverage`。`PATCH` 由独立审批人提交申请 `id` 和 `decision`（`approve` 或 `reject`）。批准时复核申请人与审批人角色、管理模式、资产归属和云账号凭据版本，以及未结操作和实例控制台限制。申请 24 小时后过期。已失效的申请可按当前版本重新提出。批准与模式更新同事务提交，同一审批人重放相同决定会返回已记录的结果。

```sh
cloud-manager assets takeover-request TENANT PROJECT ACCOUNT REGION volume VOLUME_ID 2 <<'JSON'
{"mode":"platform","ownership_revision":"1"}
JSON
cloud-manager assets takeover TENANT PROJECT ACCOUNT REGION volume VOLUME_ID
cloud-manager assets takeover-review TENANT PROJECT ACCOUNT REGION volume VOLUME_ID <<'JSON'
{"id":"REQUEST_ID","decision":"approve"}
JSON
```

应用 `0247_pending_takeover_queue` 后，控制台的「操作 → 接管待办」提供项目级列表和详情审批。审批人可查看项目内可审申请，管理员可查看自己提交的有效申请。列表按到期时间升序排列，可按云账号、地域和资源类型筛选。过期、已处理或版本失效的申请会退出列表。快照仍按源云盘的归属校验。实际审批会在事务内复核申请当前是否有效。

`GET /v1/tenants/{tenant}/projects/{project}/management-takeovers` 接受 `account`、`region`、`kind`、`limit` 和 `cursor`。响应中的 `next` 用于同一身份和过滤条件下继续分页。

```sh
cloud-manager assets takeover-list TENANT PROJECT --account ACCOUNT --limit 50
```

应用 `0248_takeover_history` 后，可在「操作 → 接管历史」按申请时间倒序查询已批准、已拒绝、已过期和已失效的接管申请。角色范围与待办一致。历史展示申请时的资产标识、名称、账号、地域和资源类型，已处理记录还包含审批人和审批时间。旧记录从同一项目的原申请审计读取账号、地域和类型，名称缺失时显示资源 ID。过期和失效按查询时刻计算，批准与拒绝沿用已持久化的审批结果。

`GET /v1/tenants/{tenant}/projects/{project}/management-takeovers/history` 接受待办筛选条件和 `status=approved|rejected|expired|stale`。`GET /v1/tenants/{tenant}/projects/{project}/management-takeovers/{request_id}` 可按审计中的申请 ID 读取详情。

```sh
cloud-manager assets takeover-history TENANT PROJECT --status approved --limit 50
cloud-manager assets takeover-get TENANT PROJECT REQUEST_ID
```

应用 `0249_management_takeover_constraint` 后，数据库会拦截旧版 API 直接恢复平台写权限或缩小实例限制范围的写入。现版 API 在审批事务中消耗与资产、目标模式、覆盖范围和原版本绑定的一次性审批凭据。旧审批保持已使用状态，模式更新失败时回滚审批决定。混合版本期间由现版 API 处理接管审批，仍可设置更严格的策略。[资产接管滚动升级与回退](../acceptance/local-recovery.md#资产接管滚动升级与回退)

## 创建网络和 IPv4 子网

`POST /v1/tenants/{tenant}/projects/{project}/network-operations` 接受严格 JSON 正文与单个 `Idempotency-Key`，返回 202 和操作 `Location`。`account`、`region`、`kind`、`name` 必填。网络使用 `kind: network`，子网使用 `kind: subnet`。

| 厂商 | 创建网络 | 创建子网 |
| --- | --- | --- |
| AWS EC2 | 提供规范的 IPv4 `cidr`，前缀长度为 16 至 28 | 提供 `parent_id` 与同一 VPC CIDR 内的 IPv4 `cidr`，前缀长度为 16 至 28。EC2 分配可用区 |
| OpenStack Neutron | 创建项目私有网络 | 提供项目私有网络的 `parent_id` 和规范的 IPv4 `cidr` |
| 腾讯云 VPC | 提供 `10.0.0.0/12`、`172.16.0.0/12` 或 `192.168.0.0/16` 内的 IPv4 `cidr`，前缀最长 28 位 | 提供 `parent_id`、`zone` 及 16 至 28 位前缀的 `cidr` |
| 阿里云 VPC | 提供 RFC 1918 私有 IPv4 `cidr`，前缀长度为 16 至 28 | 提供 `parent_id`、`zone` 及 16 至 29 位前缀的 `cidr` 创建交换机 |
| 华为云 VPC | 提供 RFC 1918 私有 IPv4 `cidr`，前缀最长 24 位 | 提供 `parent_id` 和最长 29 位前缀的 `cidr`，可指定 `zone`。网关取网段第一个可用地址，启用 DHCP |

创建子网时，`If-Match` 必须为父网络当前的 `ownership_revision`，格式如 `"2"`。父网络须已盘点并属于同一项目、账号和区域。提交时对同一父网络下已登记的创建意图检查地址段重叠，失败意图释放预留，待复核意图保留预留。厂商也会校验实际网络中的地址约束。

账号须允许写入，Worker 的厂商配置也须开启 `"allow_network_creation": true`。可在 `cmp_instance_approval_rules` 为项目配置 `create-network`、`create-subnet`，命中时由独立审批人通过 `{Location}/approval` 批准。AWS IAM 需允许相应的创建、创建时打标和只读查询。Neutron 站点须支持 `standard-attr-description` 扩展。[EC2 CreateVpc](https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_CreateVpc.html) · [EC2 CreateSubnet](https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_CreateSubnet.html) · [Neutron 网络 API](https://docs.openstack.org/api-ref/network/v2/#networks)

Worker 最多发送一次写请求。AWS 在创建时写入专用标签，Neutron 在同一请求中写入关联描述。Worker 按厂商返回的 ID 或按关联标记查找唯一结果，核对厂商所有者、名称以及对应的地址段和父网络，再提交资产、项目归属、拓扑关系和终态事件。子网观测期间父网络归属发生变化时，操作进入待复核。通过 `GET {Location}` 与 `GET {Location}/events` 查询。独立审批人可用 `{Location}/retry-observation` 恢复只读核实。

腾讯云、阿里云和华为云的 Worker 配置同样使用 `allow_network_creation`，默认关闭。项目要求审批时，发送前会再次检查审批人的成员代次。腾讯云和阿里云在创建时写入专用标签，阿里云还携带持久化的 `ClientToken`。华为云在创建请求中写入专用描述，在原 IAM 项目按描述查询。三家都要核对归属、名称、CIDR 及关联证据，且查询结果唯一，才确认创建成功。响应丢失后继续只读对账。三家的网络写入已通过本机夹具，真实厂商沙箱仍待验收。[腾讯云 CreateVpc](https://cloud.tencent.com/document/product/215/15774) · [阿里云 CreateVpc](https://www.alibabacloud.com/help/en/vpc/developer-reference/api-vpc-2016-04-28-createvpc) · [华为云 CreateVpc](https://support.huaweicloud.com/api-vpc/vpc_api01_0001.html)

应用 `0033_subnet_zone` 后，新的子网请求将 `zone` 连同父网络、归属版本和 CIDR 写入意图，审批详情可读取这些字段。旧意图保留原参数。创建前，Worker 先点查父 VPC，确认请求 CIDR 完整落在主网段或附加网段内，再复核本地权限和版本。确认成功时记录父 VPC 及明确指定的可用区。腾讯云返回数字可用区 ID 时，Worker 以同地域可用区目录核对。华为云还核对 IPv4 网关及 DHCP。[腾讯云 CreateSubnet](https://cloud.tencent.com/document/api/215/15782) · [阿里云 CreateVSwitch](https://www.alibabacloud.com/help/en/vpc/developer-reference/api-vpc-2016-04-28-createvswitch) · [华为云 CreateSubnet](https://support.huaweicloud.com/api-vpc/vpc_subnet01_0001.html)

## 删除 VPC 和子网

腾讯云、阿里云和华为云可从项目资产列表申请删除单个 VPC 或子网。先执行 `cloud-manager migrate` 应用 `0052_network_deletion`，再升级 API 与 Worker。账号须允许写入，Worker 凭据按需开启 `allow_vpc_deletion` 或 `allow_subnet_deletion`，两项默认关闭。

向 `POST /v1/tenants/{tenant}/projects/{project}/network-operations/delete` 提交 `account`、`region`、`asset_id` 和 `kind`。VPC 使用 `kind=network`，子网使用 `kind=subnet`。提供单个 `Idempotency-Key`，`If-Match` 使用目标资产当前归属版本。返回 202 和操作 `Location` 后，由另一位审批人通过该地址下的 `/approval` 决定。子网的父 VPC 由盘点拓扑确定，父 ID 和归属版本随意图保存，并出现在审批详情中。CLI 使用 `cloud-manager operations delete-network TENANT PROJECT --idempotency-key KEY --if-match REVISION < request.json`。

平台校验资产依赖和活动操作。仍在盘点中的引用以及使用子网的启用目录模板均会阻止删除。删除申请活动期间，目标资源归属转移、新建受影响的实例或子网络会被拦截。Worker 发送前再次核对本地授权、审批及依赖。删除 VPC 还需厂商确认其子网列表完整且为空。腾讯云拒绝默认网络或默认子网，阿里云还拒绝共享交换机并显式关闭强制删除。华为云使用原 IAM 项目中的单资源删除路径，并核对子网所属 VPC。平台预检与厂商写入间存在并发窗口，因此厂商的在用资源约束仍是最后一道保护。[腾讯云 DeleteVpc](https://cloud.tencent.com/document/product/215/15775) · [腾讯云 DeleteSubnet](https://cloud.tencent.com/document/api/215/15783) · [阿里云 DeleteVpc](https://www.alibabacloud.com/help/en/vpc/developer-reference/api-vpc-2016-04-28-deletevpc) · [阿里云 DeleteVSwitch](https://www.alibabacloud.com/help/en/vpc/developer-reference/api-vpc-2016-04-28-deletevswitch) · [华为云删除 VPC](https://support.huaweicloud.com/intl/zh-cn/api-vpc/vpc_api01_0005.html) · [华为云删除子网](https://support.huaweicloud.com/intl/zh-cn/api-vpc/vpc_subnet01_0005.html)

每条申请至多发送一次厂商删除请求。原账号和地域内两次连续、完整的精确查询均返回空列表后，平台原子写入资产删除标记、操作终态及通知事件。确认子网删除后，可以重新申请原 CIDR。404、畸形响应和不完整分页无法作为缺失证据。证据不足时置为 `needs_review`，独立审批人可通过 `/retry-observation` 恢复只读核实。厂商真实沙箱验收仍待完成。

## 创建安全组

在同一个 `network-operations` 入口提交 `kind: security-group`，提供 `account`、`region`、`name` 和 `Idempotency-Key`。AWS 和阿里云需要已盘点到同一项目的 VPC `parent_id`，以及对应的强 `If-Match`。腾讯云按地域创建，华为云按 IAM 项目创建，Neutron 按 Keystone 项目创建。这三类请求省略父网络字段与版本头。项目可通过 `create-security-group` 审批规则要求独立审批。操作详情记录名称、父网络及归属版本，供审批人复核。

Worker 凭据配置使用独立的 `"allow_security_group_creation": true` 启用。AWS 复核 VPC 所属账号，使用创建时标签和安全组 ID 对账。Neutron 使用 `standard-attr-description` 扩展写入关联描述，并核对安全组项目、共享状态和返回的规则列表。两家厂商均要求观测确认无入站规则后才记成功，出站规则由厂商默认策略决定。若站点模板为新安全组加入了入站规则，操作进入待复核。资产和终态事件一并提交，AWS 安全组同时记录所属 VPC 拓扑。[EC2 安全组创建](https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_CreateSecurityGroup.html) · [Neutron 安全组](https://docs.openstack.org/api-ref/network/v2/#security-groups) · [Neutron 默认规则](https://docs.openstack.org/neutron/2026.1/admin/intro-os-networking.html)

| 厂商 | 创建与只读确认 |
| --- | --- |
| 腾讯云 | 创建时写入关联标签。确认安全组唯一匹配、且非默认组，并要求入站、出站规则列表均为空。[CreateSecurityGroup](https://cloud.tencent.com/document/product/215/15806) · [DescribeSecurityGroupPolicies](https://cloud.tencent.com/document/api/215/15804) |
| 阿里云 | 先确认父 VPC 属于账号且可用，再使用持久化 `ClientToken` 和关联标签创建高级安全组。确认类型为 `enterprise`、组内策略为 `Drop` 且无显式入站规则。成功后记录父 VPC 拓扑。[CreateSecurityGroup](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-createsecuritygroup) · [DescribeSecurityGroupAttribute](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-describesecuritygroupattribute) |
| 华为云 | 在 IAM 项目调用 V3 API，创建时写入关联描述。读回安全组详情，验明项目以及所有规则归属，入站仅接受厂商同组互通规则，出站沿用厂商默认策略。[CreateSecurityGroup](https://support.huaweicloud.com/api-vpc/vpc_apiv3_0010.html) · [ShowSecurityGroup](https://support.huaweicloud.com/api-vpc/vpc_apiv3_0012.html) |

三家公有云各自最多收到一次创建写请求。响应丢失后，Worker 按关联标记查询唯一候选。厂商回执包含资源 ID 时，Worker 按原 ID 核对。规则超出上述范围或证据冲突时，操作进入 `needs_review`。独立审批人可通过 `retry-observation` 恢复只读对账。

## 删除安全组

腾讯云、阿里云和华为云可申请删除未被外部资源使用的安全组。先执行 `cloud-manager migrate` 应用 `0053_security_group_deletion` 至 `0055_network_deletion_backfill`，升级 API 与 Worker 后在目标账号的 Worker 凭据中启用 `allow_security_group_deletion`。该开关默认关闭。迁移会回填尚在进行的 VPC 与子网删除预留。

沿用 `POST /v1/tenants/{tenant}/projects/{project}/network-operations/delete`，提交 `account`、`region`、`asset_id`、`kind=security-group` 和 `confirm_rule_removal=true`。提交目标资产归属版本 `If-Match` 和 `Idempotency-Key`。控制台要求勾选同时删除组内规则，CLI 使用同一个 `operations delete-network` 命令。由独立审批人批准。阿里云的审批详情同时显示父 VPC 与归属版本。

使用安全组的已盘点资产、待执行的实例或规则操作、启用的目录模板会阻止删除。申请活动期间拦截该组的规则创建、撤销、归属转移，以及依赖该组的实例申请。云端预检也会检查绑定和其他安全组的引用。腾讯云核对组属性和关联计数。阿里云限定已盘点到同一项目 VPC 的非托管高级安全组，并检查 ECS、弹性网卡与其他组的引用。华为云拒绝默认组，核对原 IAM 项目的端口与规则引用，仅允许目标组自己的自引用随组清理。平台发送单资源删除，厂商继续执行自身的在用、引用和托管保护。[腾讯云删除安全组](https://cloud.tencent.com/document/api/215/15803) · [阿里云删除安全组](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-deletesecuritygroup) · [华为云删除安全组](https://support.huaweicloud.com/api-vpc/vpc_apiv3_0014.html)

厂商回执丢失时继续只读核实。连续两轮完整的精确查询均确认安全组缺失后，平台同事务更新该组、组内规则、操作终态和通知事件。迟到的规则盘点保留其他组的结果，并跳过父组已确认删除的规则。真实厂商沙箱验收仍待完成。

## 创建安全组规则

在 `network-operations` 入口提交 `kind: security-group-rule`、`account`、`region`、父安全组 `parent_id` 和 `rule`。`rule` 包含 `direction`（`ingress` 或 `egress`）、`protocol`（`tcp` 或 `udp`）、`from_port`、`to_port` 及 `remote_cidr`。端口范围为 1 至 65535。腾讯云、阿里云和华为云接受 IPv4 或 IPv6 CIDR，AWS 与 OpenStack 接受 IPv4 CIDR。提交前缀时主机位须为零，IPv6 的展开写法和大小写会归一化，带接口区标识或 IPv4 映射的 IPv6 地址会被拒绝。携带父安全组当前 `ownership_revision` 对应的 `If-Match` 和 `Idempotency-Key`。父安全组须属于同一项目、云账号和区域。相同键重放返回原操作。另一键提交同定义的有效创建意图返回 409，规则经确认撤销后可用新键重新申请。

```json
{
  "account": "aws-account",
  "region": "us-east-1",
  "kind": "security-group-rule",
  "parent_id": "sg-0123456789abcdef0",
  "rule": {"direction": "ingress", "protocol": "tcp", "from_port": 443, "to_port": 443, "remote_cidr": "192.0.2.0/24"}
}
```

CLI 使用 `cloud-manager operations create-network TENANT PROJECT --idempotency-key KEY --if-match REVISION < rule.json` 受理。操作详情的 `network_intent` 保留父安全组、归属版本和准确规则参数，控制台也会在批准前显示这些内容。规则始终需要独立审批。发送前会检查申请人的授权、父安全组归属及审批人的成员代次。默认安全组和 Neutron 共享安全组会被厂商适配器拒绝。

应用 `0031_security_group_rules` 迁移并升级 Worker 和 API 后，在确认可操作的云账号 Worker 凭据中设置 `"allow_security_group_rules": true`。AWS 需要读取组与规则、对应方向的授权操作权限和创建时打标权限。Neutron 需要读取组与规则、创建规则的权限以及 `standard-attr-description` 扩展。Worker 最多发出一次写请求，按远端 ID 或原关联标记查找唯一规则，核对归属、父组和完整参数后提交资产、拓扑和 `security-group-rule.operation.succeeded`。结果未知可由独立审批人恢复只读观测。已确认创建的规则和只读发现的已有规则使用同一父组归属。真实厂商站点和规则撤销分别验收。 [EC2 入站授权](https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_AuthorizeSecurityGroupIngress.html) · [EC2 出站授权](https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_AuthorizeSecurityGroupEgress.html) · [Neutron 安全组规则](https://docs.openstack.org/api-ref/network/v2/#security-group-rules)

腾讯云、阿里云和华为云共用这个默认关闭的创建开关。升级时先运行 `cloud-manager migrate`，应用 `0034_security_rule_outbox`。该迁移使安全组规则终态与项目告警能写入同一发件箱，并保留已有记录。就绪探针会检查迁移版本。三家创建的都是显式允许规则，使用 IPv4 或 IPv6 CIDR、TCP 或 UDP 和连续目的端口。Worker 在写请求中记录派生的关联描述，审批版本变化时拒绝发送。匹配结果须与申请的方向、协议、端口、地址族、CIDR 和允许动作相符，且只能有一条。证据冲突进入 `needs_review`。

| 厂商 | 写入与对账 |
| --- | --- |
| 腾讯云 | 点查非默认父组及策略版本，携带版本在指定方向的末尾追加规则。读取组策略完备核对关联描述，使用与盘点相同的规则 ID。[CreateSecurityGroupPolicies](https://cloud.tencent.com/document/product/215/15807) · [DescribeSecurityGroupPolicies](https://cloud.tencent.com/document/api/215/15804) |
| 阿里云 | 限定在 VPC 高级安全组，显式设置优先级 100 并携带持久 `ClientToken`。厂商对重复规则可能返回成功，Worker 仍须分页找到带本次关联描述的规则才确认。[入站规则](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-authorizesecuritygroup) · [出站规则](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-authorizesecuritygroupegress) |
| 华为云 | 在原 IAM 项目的非默认父组创建启用的 V3 规则，显式设置优先级 100。有规则 ID 时点查规则，响应丢失时读取同一父组的规则集合。[CreateSecurityGroupRule](https://support.huaweicloud.com/api-vpc/vpc_apiv3_0016.html) · [ShowSecurityGroup](https://support.huaweicloud.com/api-vpc/vpc_apiv3_0012.html) |

### 三云 IPv6 创建与发布

应用 `0362_security_rule_ipv6` 迁移，升级 API 和 Worker。在项目安全组资产行选择「申请创建安全组规则」，填写方向、协议、端口范围和远端 CIDR。以下规则允许来自示例 IPv6 网段的 TCP 443 流量。

```json
{
  "account": "account-id",
  "region": "ap-guangzhou",
  "kind": "security-group-rule",
  "parent_id": "sg-example",
  "rule": {"direction": "ingress", "protocol": "tcp", "from_port": 443, "to_port": 443, "remote_cidr": "2001:db8:100::/64"}
}
```

腾讯云使用 `Ipv6CidrBlock`，阿里云按方向使用 `Ipv6SourceCidrIp` 或 `Ipv6DestCidrIp`，华为云使用 `ethertype: IPv6`。厂商返回的同一 IPv6 前缀可按等价表示确认；错误地址族和附带的跨地址族约束会使操作转待复核。发布前，使用已配置 IPv6 的真实网络验收流量方向、允许端口以及范围外拒绝结果。

IPv6 创建使用 `cmp.network.security-rule-ipv6.v1`，旧 Worker 只领取其已知队列。IPv4 创建沿用原队列。回退前暂停受理新的规则，处理已受理的 IPv6 审批、待复核操作和队列任务，再停止新 Worker。已经创建的规则仍可按资产 ID 走现有撤销流程。

## 撤销安全组规则

可从安全组规则资产行申请，也可向 `POST /v1/tenants/{tenant}/projects/{project}/network-operations/revoke-rule` 提交。正文包含 `account`、`region`、`parent_id` 和 `rule_id`。`If-Match` 使用父安全组当前归属版本，`Idempotency-Key` 用于重放同一申请。受理返回 202 和操作地址。申请保留当时的规则内容，审批人可在操作者独立的会话中查看父组、规则 ID 和内容。父组、规则或审批权限在发送前发生变化时，调用被拒绝。

```sh
cloud-manager operations revoke-security-rule TENANT PROJECT --idempotency-key KEY --if-match REVISION < revoke-rule.json
cloud-manager operations get TENANT PROJECT OPERATION_ID
cloud-manager operations approve TENANT PROJECT OPERATION_ID --decision approve
```

执行 `0032_security_rule_revocation` 迁移并升级 Worker 与 API，再在可操作账户的 Worker 凭据配置中启用 `"allow_security_rule_revocation": true`。AWS 工作角色需要读取父组和规则，并允许相应方向的 `RevokeSecurityGroupIngress` 或 `RevokeSecurityGroupEgress`。Neutron 需要读取父组和规则以及按 ID 删除规则。系统禁止撤销默认安全组中的规则和 Neutron 共享组中的规则。 [EC2 入站撤销](https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_RevokeSecurityGroupIngress.html) · [EC2 出站撤销](https://docs.aws.amazon.com/AWSEC2/latest/APIReference/API_RevokeSecurityGroupEgress.html) · [Neutron 删除规则](https://docs.openstack.org/api-ref/network/v2/#delete-security-group-rule)

腾讯云、阿里云和华为云使用同一独立撤销开关，默认关闭。Worker 根据云端预检选定撤销目标，在发送前复核本地父组版本、规则内容与审批人权限。

| 厂商 | 撤销与确认 |
| --- | --- |
| 腾讯云 | 核对非默认父组、规则内容与唯一索引，使用同一次读取返回的策略版本撤销单方向单条规则。重复指纹或不完整策略会阻止自动确认。[DeleteSecurityGroupPolicies](https://cloud.tencent.com/document/product/215/15809) |
| 阿里云 | 在 VPC 高级安全组内按厂商规则 ID 调用对应方向的撤销接口。读取同一 VPC、同一父组的全部规则页后确认目标缺失。[撤销入站](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-revokesecuritygroup) · [撤销出站](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-revokesecuritygroupegress) |
| 华为云 | 核对同一 IAM 项目的非默认父组及目标规则，按 V3 规则 ID 删除。父组列表缺失且目标点查返回 404 才形成一轮缺失证据。[DeleteSecurityGroupRule](https://support.huaweicloud.com/api-vpc/vpc_apiv3_0019.html) |

Worker 对已持久记录的撤销最多发送一次。连续两轮只读观测都确认缺失后，才一并提交资产移除和终态事件。规则仍可见时继续等待，读取范围冲突或证据耗尽时进入待复核。审批人可以恢复只读观测。已确认撤销的本地记录会阻止迟到盘点复活该规则 ID。对在平台外独立删除的规则，普通盘点仍保留待确认缺失状态。
