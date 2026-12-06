# 公网 DNS、负载均衡和弹性公网 IP

[返回云管文档目录](../../README.md)

## 公网 DNS 托管区与解析记录

执行 `cloud-manager migrate` 应用 `0067_dns_zone_records` 和 `0068_dns_zone_schedules`。使用已核验的只读云账号扫描 `global` 范围，定时盘点可使用相同的 `region=global`、`kind=dns-zone`。

```bash
cloud-manager scan-tencent tenant-id account-id global dns-zone
cloud-manager scan-alibaba tenant-id account-id global dns-zone
cloud-manager scan-huawei tenant-id account-id global dns-zone
```

| 厂商 | 范围 | 读取权限 |
|---|---|---|
| 腾讯云 DNSPod | 当前账号自有公网托管区 | `dnspod:DescribeDomainList`、`dnspod:DescribeRecordList` |
| 阿里云云解析 DNS | 当前账号可读的公网托管区 | `alidns:DescribeDomains`、`alidns:DescribeDomainInfo`、`alidns:DescribeDomainRecords` |
| 华为云 DNS | 中国站公网托管区，通过华北-北京四 `cn-north-4` 访问，只接受已核验 IAM 项目的结果 | `dns:zone:list`、`dns:recordset:list` |

资产列表、历史和 CSV 支持 `kind=dns-zone`。托管区名称使用 ASCII 或厂商提供的 Punycode。完整盘点中未出现的托管区标为待确认缺失，控制台隐藏其记录快照。厂商列表和记录集在多个 API 调用间可发生变更，采集会拒绝可检测的分页总数变化和记录 ID 重复。

扫描发现托管区后，以资产 ID 刷新单区记录。阿里云按域名查询记录，会在采集前后分别核对域名和 ID。

```bash
cloud-manager refresh-tencent-dns-zone tenant-id account-id zone-id
cloud-manager refresh-alibaba-dns-zone tenant-id account-id zone-id
cloud-manager refresh-huawei-dns-zone tenant-id account-id zone-id
```

在资产详情中选择“查看解析记录”，或调用 `GET /v1/tenants/{tenant}/projects/{project}/assets/dns-zones/{asset}/records?account={account}`。结果按记录名、类型及 ID 排序，`limit` 默认 50、最大 100，后续读取使用 `next_offset`。如果 `observed_at` 变化，从第一页重新读取。

快照最多包含 5,000 条记录和 4 MiB 投影。记录包括名称、类型、TTL、厂商状态和可用的解析线路。A、AAAA、CNAME、NS、PTR、MX 和受支持的 CAA 返回通过类型校验的值。TXT、SRV、SOA 及含有无法识别属性的 CAA 记录只显示值数量。权限失败、分页错误和重叠刷新均保留上一份有效快照。读取受项目资产可见性及当前云凭据版本约束。该查询提供公网 DNS 盘点与记录快照。

管理 CNAME 前应用 `0259_dns_cname_operations` 并升级 API 和长操作 Worker。CNAME 创建、修改、启停和删除使用独立队列。回退到旧 Worker 前，停止受理并排空该队列。

创建、修改或启用指向同一托管区的 CNAME 时，API 使用完整的记录快照检查目标链，发现环路返回 `409 Conflict`。Worker 在派发前复核当前快照和厂商记录列表，观察到写入结果后再次检查。检查会考虑托管区内的通配符、记录线路和默认线路回落，在子区委派、DNAME 重定向或托管区边界处停止。Worker 凭据需要同时具备该区域的完整记录列表读取权限。可通过停用或删除已有记录解除环路。通配符匹配及别名链规则参见 [RFC 4592](https://www.rfc-editor.org/rfc/rfc4592.html#section-3.3.1) 和 [RFC 1034](https://www.rfc-editor.org/rfc/rfc1034.html#section-3.6.2)。

创建、修改或启用 CNAME 时还会检查其名称是否会成为现有 MX 或 NS 的别名目标，包括通配符命中。即使 CNAME 指向区外，这项检查仍适用。校验按快照中的线路和默认线路回落判断，子区委派以下的记录由其权威区负责。派发前复核若发现冲突，Worker 拒绝写入。写入后若观察到冲突，操作转待复核，可在修复记录后恢复只读观测。滚动部署期间冻结相关 DNS 写入，升级全部 API 和操作 Worker 后再恢复。 [RFC 2181](https://www.rfc-editor.org/rfc/rfc2181.html#section-10.3)

## 管理 MX 记录

应用 `0260_dns_mx_operations` 并升级 API 和长操作 Worker。MX 的创建、修改、启停和删除进入 `cmp.dns.mx.v1` 队列，继续使用独立审批、同区互斥和现有的四个 DNS 写入开关。回退到旧 Worker 前，停止受理并排空 MX 队列。

在控制台选择 `MX`，或使用下文的同一组 API 和 CLI 命令。创建时在 `value` 中填写例如 `10 mail.example.net`，修改时用 `values` 传递同格式的字符串列表。审批、历史和精确读回均包含优先级及域名。域名以小写、不带尾点的形式保存，厂商适配器按协议转换。

| 厂商 | 创建与修改 | 协议 |
|---|---|---|
| 腾讯云 DNSPod | 优先级 0–65535，逐条管理邮箱服务器。默认线路同名同服务器的记录不能重复创建。 | [创建记录](https://cloud.tencent.com/document/api/1427/56180) · [修改可选字段](https://cloud.tencent.com/document/api/1427/83364) |
| 阿里云 DNS | 优先级 1–50，逐条管理邮箱服务器。默认线路同名同服务器的记录不能重复创建。 | [创建记录](https://help.aliyun.com/en/dns/api-alidns-2015-01-09-adddomainrecord) · [修改记录](https://help.aliyun.com/en/dns/api-alidns-2015-01-09-updatedomainrecord) |
| 华为云 DNS | 从一个邮箱服务器创建默认线路记录集。修改同一记录集可以填写最多 50 个值。Worker 复核默认线路及健康检查、别名关联。 | [记录值规则](https://support.huaweicloud.com/usermanual-dns/dns_usermanual_0601.html) · [修改记录集](https://support.huaweicloud.com/api-dns/UpdateRecordSets.html) |

普通 MX 写入要求填写邮件服务器域名。已启用的 Null MX `0 .` 可以改为普通邮件服务器，也可以先停用再删除。应配置直接拥有 A 或 AAAA 记录的邮件服务器域名。变更成功表示厂商控制面已确认记录，邮件投递与递归解析器缓存需在实际域名上验证。 [MX 目标规则](https://www.rfc-editor.org/rfc/rfc2181.html#section-10.3) · [Null MX](https://www.rfc-editor.org/rfc/rfc7505.html#section-3)

创建、修改或启用 MX 时，同区且由该区负责的邮件服务器不能命中 CNAME，也不能位于 DNAME 重定向下。API 对快照中的冲突返回 `409 Conflict`，Worker 在派发前和结果读回时复核。同区检查以盘点和厂商记录列表为依据，区外邮件服务器及最终投递由目标环境验收。 [DNAME 重定向](https://www.rfc-editor.org/rfc/rfc6672.html#section-3.1)

## 管理 TXT 记录

应用 `0266_dns_txt_operations`，升级 API 和长操作 Worker，并重新采集托管区。支持的记录返回 `txt_manageable: true`。TXT 创建、修改、启停和删除进入独立的 `cmp.dns.txt.v1` 队列，沿用四个 DNS 写入开关、独立审批和同区互斥。回退到旧 Worker 前，先停止受理 TXT 变更并排空该队列。

在控制台选择 TXT，或使用下文的 API 和 CLI。创建时设置 `"type": "TXT"`，在 `value` 填写一个无引号的值。修改时显式设置 `"type": "TXT"`，在 `values` 提供完整目标值集合，同时填写 TTL。每个值为 1–255 个可打印 ASCII 字节，首尾不含空格，文本中不含双引号或反斜杠。大小写、内部空格和尾点均按提交值保留。腾讯云和阿里云每条记录一个值。华为云默认线路的记录集修改可提交最多 50 个不重复的值，每个值对应一个单段文本记录。含多段文本或其他格式的已有记录继续显示条数，无法通过此接口变更。[腾讯云 DNSPod TXT 接口](https://cloud.tencent.com/document/api/1427/112178) · [阿里云公网权威解析](https://help.aliyun.com/zh/dns/pubz-add-parsing-record) · [华为云记录集配置规则](https://support.huaweicloud.com/intl/zh-cn/ally-visitor-1-usermanual-dns/dns_usermanual_0601.html)

查询快照与审批详情只显示条数，避免返回可能包含域名验证令牌的文本及内部比对依据。申请人应通过受控渠道向审批人确认变更值。Worker 将腾讯云请求映射到 TXT 专用接口，在华为云适配器内处理协议要求的双引号。派发前检查名称、线路及内容，发现重复、CNAME 冲突、DNAME 重定向或子区委派则拒绝写入。回执丢失后只读核对结果。删除须在记录停用后申请，并通过两次完整列表确认。实际权威解析及缓存传播需在获批沙箱验证。[腾讯云修改 TXT](https://cloud.tencent.com/document/api/1427/112177) · [华为云创建记录集](https://support.huaweicloud.com/intl/zh-cn/api-dns/CreateRecordSet.html)

## 管理 CAA 记录

应用 `0361_dns_caa_operations`，统一升级 API、盘点进程和长操作 Worker，再刷新托管区快照。CAA 创建、修改、启停及删除使用独立的 `cmp.dns.caa.v1` 队列，继续沿用 DNS 写入开关、独立审批和同区互斥。回退前先冻结 CAA 写入并排空队列，随后用回退版本重新采集涉及的托管区。

在控制台选择 CAA，或使用下文的 API 和 CLI。创建时设置 `"type": "CAA"`，在 `value` 提供一条记录，例如 `0 issue "ca.example.com"`。修改时显式设置 `"type": "CAA"`，在 `values` 提供完整目标值集合以及 `ttl`。支持标志 `0` 和 `128`，以及属性标签 `issue`、`issuewild` 和 `iodef`。授权域名使用 ASCII 或 Punycode，大小写与尾点统一归一化。禁止签发使用 `0 issue ";"`。属性值上限为 255 个 ASCII 字节。报告地址支持无认证信息、查询或片段的 `mailto:`、`http:` 和 `https:`，平台仅校验并存储地址。快照和审批详情显示受支持的公开 CAA 值。含未识别属性的记录集保留类型和条数，写入入口仅处理字段完整的记录。 [RFC 8659](https://www.rfc-editor.org/rfc/rfc8659.html#section-4)

| 厂商 | 记录管理 |
|---|---|
| 腾讯云 DNSPod | 默认线路创建。同名同线路允许不同的 CAA 值，每条记录一个值。修改保留原线路。 [腾讯云文档](https://cloud.tencent.com/document/practice/302/71971) |
| 阿里云 DNS | 默认线路创建。同名同线路允许不同的 CAA 值，每条记录一个值。修改保留原线路。 [阿里云文档](https://help.aliyun.com/zh/dns/pubz-add-parsing-record) |
| 华为云 DNS | 默认线路按记录集管理。首次创建一个值，可通过修改提交最多 50 个不同的值。Worker 复核记录集与健康检查、厂商别名的关联。 [华为云文档](https://support.huaweicloud.com/intl/zh-cn/api-dns/CreateRecordSet.html) |

创建、修改及启用时会检查重复值、同名 CNAME、子域委派和 DNAME 重定向。派发前读取完整厂商记录列表，写入后按厂商记录 ID、值集合及 TTL 对账。回执丢失时沿用只读复核，删除要求记录先停用并通过两次完整列表确认。权威 DNS 缓存传播及 CA 签发策略应在批准的真实沙箱验收。

## 创建公网 DNS 记录

运行 `cloud-manager migrate` 后，从已刷新的托管区快照选择“申请添加记录”。入口在默认解析线路创建单地址 A、AAAA 记录、单目标 CNAME、MX、TXT 或 CAA。CNAME 使用完整 ASCII 域名或 Punycode，大小写及尾点会归一化。托管区顶点、指向自身及同名已有记录的 CNAME 创建会被拒绝。同名同类型地址记录、CNAME 冲突及子域委派会阻止提交或云端写入。TTL 接受 1 至 604800 秒，厂商套餐可能进一步限制取值。

```bash
cloud-manager operations create-dns-record tenant-id project-id \
  --idempotency-key dns-create-example --if-match 3 < request.json
```

```json
{
  "account": "account-id",
  "asset_id": "zone-id",
  "observed_at": "2026-11-26T00:00:00Z",
  "name": "www.example.test",
  "type": "A",
  "value": "192.0.2.42",
  "ttl": 600
}
```

API 为 `POST /v1/tenants/{tenant}/projects/{project}/dns-zones/records`，使用 `Idempotency-Key` 和带托管区归属版本的 `If-Match`。须由独立审批人批准。账号必须启用写入，且 Worker 私有凭据配置需要显式设置 `"allow_dns_record_creation": true`。

| 厂商 | 创建权限 | 回执丢失后的证据 |
|---|---|---|
| 腾讯云 DNSPod | `dnspod:CreateRecord` | 从记录列表核实内部对账标记与记录属性 |
| 阿里云云解析 DNS | `alidns:AddDomainRecord` | 独立审批人查阅厂商审计后提交证据引用和准确的厂商记录 ID |
| 华为云 DNS 中国站 | `dns:recordset:create` | 从记录集列表核实内部对账标记与记录属性 |

回执丢失后 Worker 只进行读取，不会重复创建。阿里云审批人使用 `operations retry-observation TENANT PROJECT OPERATION --evidence-ref REF --provider-resource-id RECORD_ID` 或相应 API 提交 `evidence_ref` 和 `provider_resource_id`，Worker 会在同一托管区复核 ID 和完整属性。创建确认后原快照失效。刷新托管区后可查看新增记录。

## 启用或停用公网 DNS 解析

执行 `cloud-manager migrate` 后，项目操作者可从 DNS 快照选择一条稳定状态的 A、AAAA、CNAME、MX、TXT 或 CAA 记录，提交启用或停用申请。请求固定托管区归属版本、快照时间及记录内容。申请必须经另一位项目成员审批，且同一托管区一次只允许一条进行中的变更。控制台在记录旁显示申请入口。

```bash
cloud-manager operations set-dns-record-status tenant-id project-id \
  --idempotency-key dns-status-example --if-match 3 < request.json
```

```json
{
  "account": "account-id",
  "asset_id": "zone-id",
  "record_id": "record-id",
  "observed_at": "2026-11-26T00:00:00Z",
  "enabled": false
}
```

API 为 `POST /v1/tenants/{tenant}/projects/{project}/dns-zones/record-status`，使用 `Idempotency-Key` 和携带托管区归属版本的 `If-Match`。操作的 `202` 响应提供详情地址。云端写入默认关闭，执行需要账号开启写入，且 Worker 私有凭据配置 `"allow_dns_record_status": true`。

| 厂商 | 精确复核权限 | 状态变更权限 |
|---|---|---|
| 腾讯云 DNSPod | `dnspod:DescribeRecord` | `dnspod:ModifyRecordStatus` |
| 阿里云云解析 DNS | `alidns:DescribeDomainRecordInfo` | `alidns:SetDomainRecordStatus` |
| 华为云 DNS 中国站 | `dns:recordset:get` | `dns:recordset:setStatus` |

Worker 在发送前核对厂商记录 ID、托管区归属、名称、类型、已投影线路、TTL、记录值和原状态。三家均使用专用状态接口。发送后仅用精确读取确认目标状态和其余字段。审批人可为待复核操作提交证据引用并恢复只读观测。确认成功会使写入前的快照失效，刷新后才能据新快照继续申请。DNS 客户端的缓存按各自 TTL 到期。

## 修改公网 DNS 记录值和 TTL

应用迁移 `0165_dns_record_update` 并升级 API 和 Worker。控制台从「查看解析记录」进入「申请修改记录值或 TTL」。可以修改已启用的 A、AAAA、CNAME、MX、TXT 或 CAA 记录。TXT 申请须填写完整目标值集合与 TTL。CNAME 只接受一个目标域名。腾讯云和阿里云保留原线路。华为云管理默认线路中没有健康检查或厂商别名关联的普通记录集，A、AAAA 可提交多个地址。TTL 使用秒，申请范围为 1 到 604800，并受各厂商及套餐限制。

`POST /v1/tenants/{tenant}/projects/{project}/dns-zones/record-update` 接收 `account`、托管区 `asset_id`、`record_id`、`observed_at`、`values` 和 `ttl`。请求携带 `Idempotency-Key` 和托管区归属版本的 `If-Match`。修改其中一项时，另一项填写当前值。目标值须匹配记录类型，地址规范化排序并拒绝重复值。提交的原记录与目标值均可在审批详情中核对。

```sh
cloud-manager operations update-dns-record TENANT PROJECT \
  --idempotency-key dns-update-example --if-match REVISION < request.json
```

派发要求云账号启用写入、Worker 私有配置启用 `allow_dns_record_update`，并完成独立审批。已配置动作发布规则的账号须允许 `global` 范围的 `update-dns-record`。厂商凭据还需能够精确读取托管区及记录，并分别拥有 `dnspod:ModifyRecordFields`、`alidns:UpdateDomainRecord` 或 `dns:recordset:update`。 [腾讯云 DNSPod](https://cloud.tencent.com/document/api/1427/83364) · [阿里云 DNS](https://help.aliyun.com/en/dns/api-alidns-2015-01-09-updatedomainrecord) · [华为云 DNS](https://support.huaweicloud.com/api-dns/UpdateRecordSets.html)

同一托管区的创建、启停、修改和删除共享操作互斥。Worker 先核对快照中固定的记录属性，再读取远端记录及托管区，最多派发一次。厂商接口未提供原记录内容的条件更新，实施时须协调其他写入者。回执缺失时只读续查，确认记录 ID、名称、类型、线路、地址、TTL 和稳定状态后，同事务废弃原快照、关闭操作并登记事件。重新刷新后可从资产查看新值。成功表示厂商控制面已收敛，递归解析器的缓存仍按原 TTL 到期。

## 删除停用的公网 DNS 记录

执行 `cloud-manager migrate` 应用 `0075_dns_record_deletion`。项目操作者可从托管区快照中为一条已停用的 A、AAAA、CNAME、MX、TXT 或 CAA 记录申请删除，审批人可查看该记录的厂商 ID、类型、TTL 和已归档线路。TXT 的值只显示条数。必须经独立审批，同区创建、启停、修改及删除共用一份活动操作预约。执行要求云账号已启用写入，且 Worker 私有凭据配置显式设置 `"allow_dns_record_deletion": true`。

```bash
cloud-manager operations delete-dns-record tenant-id project-id \
  --idempotency-key dns-delete-example --if-match 3 < request.json
```

```json
{
  "account": "account-id",
  "asset_id": "zone-id",
  "record_id": "record-id",
  "observed_at": "2026-11-26T00:00:00Z"
}
```

API 为 `POST /v1/tenants/{tenant}/projects/{project}/dns-zones/record-deletion`，要求 `Idempotency-Key` 和托管区归属版本 `If-Match`。除了盘点所需读权限，Worker 需要精确读取记录及删除权限。腾讯云还需通过自有域名列表确认托管区，华为云还需查询公网托管区详情并通过 v2.1 读取记录关联。

| 厂商 | 删除 API | 删除权限 |
|---|---|---|
| 腾讯云 DNSPod | [DeleteRecord](https://cloud.tencent.com/document/product/1427/56176) | `dnspod:DeleteRecord` |
| 阿里云云解析 DNS | [DeleteDomainRecord](https://www.alibabacloud.com/help/en/dns/api-alidns-2015-01-09-deletedomainrecord) | `alidns:DeleteDomainRecord` |
| 华为云 DNS 中国站 | [DeleteRecordSet](https://support.huaweicloud.com/api-dns/DeleteRecordSet.html) | `dns:recordset:delete` |

Worker 发送前核对托管区身份、目标记录 ID、停用状态、名称、类型、已投影线路、TTL 和记录值。华为云仅接受默认线路的非系统记录，并拦截别名及关联了健康检查的记录集。删除只发送一次。Worker 在两轮连续的完整分页读取中确认原记录 ID 已消失后才将操作标记成功。同名的新记录有独立 ID，保留在托管区中。404、分页中断及仍存在的原记录会清空连续缺失计数。

证据不足时，审批人可使用 `operations retry-observation TENANT PROJECT OPERATION --evidence-ref REF` 恢复只读核查。成功确认、旧快照失效及终态事件在同一事务内提交，刷新托管区可读取新快照。上线前需在对应厂商沙箱验证账号角色及记录类型。

## 负载均衡盘点

执行 `cloud-manager migrate` 应用 `0056_load_balancer_inventory` 与 `0057_load_balancer_schedules`。使用 `scan-tencent`、`scan-alibaba` 或 `scan-huawei`，在租户、账号和地域之后传入 `load-balancer`。定时盘点使用同一种类。

| 厂商 | 资源与分页 |
| --- | --- |
| 腾讯云 | CLB 通用型与传统型使用 TC3 签名和偏移分页。记录 VPC、子网、可用区及安全组等可验证关系。 [DescribeLoadBalancers](https://cloud.tencent.com/document/product/214/30685) |
| 阿里云 | 同一地域盘点 ALB、NLB 与传统型 CLB。先后使用 ALB 和 NLB 的厂商令牌及 CLB 的页号。检查点保存当前产品，三个产品都取得完整结果时才结束该轮。部署地域及凭据需支持这三个读取 API。 [ALB](https://www.alibabacloud.com/help/en/slb/application-load-balancer/developer-reference/api-alb-2020-06-16-listloadbalancers) · [NLB](https://www.alibabacloud.com/help/en/slb/network-load-balancer/developer-reference/api-nlb-2022-04-30-listloadbalancers) · [传统型 CLB](https://www.alibabacloud.com/help/en/slb/classic-load-balancer/developer-reference/api-slb-2014-05-15-describeloadbalancers) |
| 华为云 | ELB 通过原 IAM 项目读取，核对每条资源的项目 ID，使用 V3 标记续页。通过 VPC、虚拟子网、可用区和弹性公网 IP 的稳定标识建立关系。 [ListLoadBalancers](https://support.huaweicloud.com/intl/en-us/api-elb/ListLoadBalancers.html) |

项目可按名称、ID、域名或已采集地址查询 `kind=load-balancer`。响应中的 `load_balancer` 包含产品、地址类型、已知域名和私网地址，`public_addresses` 返回已知公网地址。地址类型 `dual` 表示前端同时涉及公网与私网。阿里云 ALB 列表提供 DNS 名称，地址和可用区按厂商列表实际提供的字段登记。资产历史保留变更前后的属性。筛选同一种类的 CSV 追加公网地址、产品、地址类型、域名和私网地址。拓扑只解析同账号、地域且项目可见的目标。

完整盘点后未出现的资产先进入 `missing_candidate`。在三家扫描命令的 `load-balancer` 之后追加该资产 ID，可重新点查缺失候选。完整的精确空结果才确认移除。404、限流、权限错误和不完整分页仍保留候选。真实厂商沙箱验收仍待完成。

## 监听器和后端组

应用 `0058_load_balancer_configuration` 后，用已核验账号的读取凭据刷新单个已盘点实例。参数依次为租户、云账号、地域和负载均衡 ID。

```bash
cloud-manager refresh-tencent-load-balancer TENANT ACCOUNT REGION ASSET_ID
cloud-manager refresh-alibaba-load-balancer TENANT ACCOUNT REGION ASSET_ID
cloud-manager refresh-huawei-load-balancer TENANT ACCOUNT REGION ASSET_ID
```

| 厂商 | 快照内容与只读权限 |
| --- | --- |
| 腾讯云 | 通用 CLB 需要 `DescribeLoadBalancers`、`DescribeListeners`、`DescribeTargetGroups`，读取监听器和直接或经转发规则绑定的目标组。传统 CLB 使用 `DescribeClassicalLBListeners` 读取监听器。 [通用监听器](https://cloud.tencent.com/document/api/214/30686) · [目标组](https://cloud.tencent.com/document/api/214/40554) · [传统监听器](https://cloud.tencent.com/document/api/214/31791) |
| 阿里云 | ALB 需要 `ListLoadBalancers`、`ListListeners`、`ListRules`、`ListServerGroups`，读取监听器及默认动作、转发和镜像引用的服务器组。NLB 使用 `ListLoadBalancers`、`ListListeners`、`ListServerGroups`。CLB 使用 `DescribeLoadBalancers`、`DescribeLoadBalancerAttribute`、`DescribeVServerGroups`，读取监听器和虚拟服务器组，监听器标识由实例 ID、协议和端口组成。 [ALB 转发规则](https://www.alibabacloud.com/help/en/slb/application-load-balancer/developer-reference/api-alb-2020-06-16-listrules) · [NLB 服务器组](https://www.alibabacloud.com/help/en/slb/network-load-balancer/developer-reference/api-nlb-2022-04-30-listservergroups) · [CLB 虚拟服务器组](https://www.alibabacloud.com/help/en/slb/classic-load-balancer/developer-reference/api-slb-2014-05-15-describevservergroups) |
| 华为云 | ELB V3 需要 `elb:loadbalancers:list`、`elb:listeners:list` 和 `elb:pools:list`，按父实例查询监听器和后端服务器组。 [监听器](https://support.huaweicloud.com/intl/en-us/api-elb/ListListeners.html) · [后端服务器组](https://support.huaweicloud.com/intl/en-us/api-elb/ListPools.html) |

刷新读取成功后一次提交。单个分页序列最多 20 页，单个实例最多保存 1,000 个监听器和后端组。超限、跨父实例响应、分页失败和结构错误保留上一份完整快照。凭据版本变更、账号停用或父实例待确认缺失时，查询隐藏已保存的快照。并发刷新中，较早启动的请求无法覆盖更新的快照。

有父实例查看权限的项目可以使用控制台的“查看配置”，或调用 `GET /v1/tenants/{tenant}/projects/{project}/assets/load-balancers/{asset}/configuration?account=ACCOUNT&region=REGION`。返回采集时间、监听器及后端组，以及厂商提供的监听器到组的关联。快照没有可访问结果时返回 404，共享组的其他实例引用不进入响应。此入口使用数据库保存的快照。

### 监听器 TLS 配置盘点

使用相同的刷新命令采集 `listeners[].tls`，控制台在对应监听器下显示观测到的字段。已有快照可继续读取，刷新后才会出现新增字段。字段缺失表示厂商列表未提供可确认的值。显式的 `false` 表示厂商报告该项未配置或未启用。快照只保存策略标识与布尔值。证书内容、证书标识、密钥和域名均不进入快照。双向认证字段表示厂商配置，握手验证和证书有效期需另行核对。

| 厂商 | 当前可观测范围 |
| --- | --- |
| 腾讯云 CLB | 应用型和传统型可观测服务端证书、客户端 CA 和监听器认证模式。应用型支持汇总监听器及 SNI 转发规则的证书存在性。启用 SNI 或厂商未报告开关时，省略统一的认证模式。 [监听器与证书结构](https://cloud.tencent.com/document/api/214/30694) |
| 阿里云 | ALB 的 HTTPS 监听器返回安全策略。NLB 的 TCPSSL 监听器返回安全策略、服务端证书与客户端 CA 的配置状态，以及双向认证开关。传统 CLB 的现有列表快照不含 TLS 字段。 [ALB](https://www.alibabacloud.com/help/en/slb/application-load-balancer/developer-reference/api-alb-2020-06-16-listlisteners) · [NLB](https://www.alibabacloud.com/help/en/slb/network-load-balancer/developer-reference/api-nlb-2022-04-30-listlisteners) |
| 华为云 ELB V3 | 返回安全策略和服务端证书或 SNI 证书、客户端 CA 的存在性。厂商同时报告自定义和预设策略时，采用自定义策略。 [监听器列表](https://support.huaweicloud.com/api-elb/ListListeners.html) |

### 审批变更阿里云监听器 TLS 策略

执行迁移 `0369_load_balancer_tls_policy`，升级 API 与操作 Worker。可申请修改 ALB 的 HTTPS 监听器和 NLB 的 TCPSSL 监听器。每笔操作需要当前配置快照、父实例归属版本、幂等键和独立审批。同一父实例的操作互斥。Worker 默认关闭该写入，启用时使用 `"allow_load_balancer_tls_policy": true`，并遵守账号的写入与放量设置。

控制台从相应监听器发起申请。API 使用 `POST /v1/tenants/{tenant}/projects/{project}/load-balancers/tls-policy`，请求体包含 `account`、`region`、父实例 `asset_id`、`listener_id`、`current_policy` 和目标 `policy`。`If-Match` 使用父实例归属版本。CLI 使用相同的请求体。

```bash
cloud-manager operations set-load-balancer-tls-policy TENANT PROJECT --idempotency-key REQUEST_KEY --if-match 7 < listener-tls.json
```

Worker 先用 `GetListenerAttribute` 点查所属实例、监听协议和旧策略，再用 `UpdateListenerAttribute` 发送单次变更。收到任务回执时，ALB 用 `ListAsynJobs`，NLB 用 `GetJobStatus` 核对结果。即使回执丢失也只做只读观测。成功时将新策略和终态同事务入库，保留快照中的证书状态和后端组。厂商 API 的点查和写入之间仍存在外部修改窗口。回退到旧 Worker 前，停用写入并排空 `cmp.load-balancer.tls-policy.v1` 队列。真实云沙箱仍需验收。 [ALB 更新](https://www.alibabacloud.com/help/en/slb/application-load-balancer/developer-reference/api-alb-2020-06-16-updatelistenerattribute) · [NLB 更新](https://www.alibabacloud.com/help/en/slb/network-load-balancer/developer-reference/api-nlb-2022-04-30-updatelistenerattribute)

### 审批变更华为云监听器 TLS 策略

执行 `0370_huawei_load_balancer_tls_policy`，升级 API 与操作 Worker，再刷新目标实例的配置。华为云 ELB V3 独享型实例的 HTTPS 监听器在观测到当前策略后开放申请入口，配置响应以 `security_policy_editable` 表示该能力。使用同一 API、CLI、独立审批和默认关闭的 `allow_load_balancer_tls_policy` 开关。

目标可填华为云预置策略标识或自定义策略 UUID。Worker 每次先核对独享型实例、IAM 项目、所属监听器与当前策略。写入自定义策略前执行 `ShowSecurityPolicy`，核对策略 UUID 和 IAM 项目。切回预置策略时，在同一个请求里选择预置策略并显式清空 `security_policy_id`。写入后的确认需要父实例处于 `ACTIVE` 且监听器点查返回确切目标策略。回执丢失时只读观测，厂商点查与写入之间仍有外部修改窗口。 [父实例点查](https://support.huaweicloud.com/api-elb/ShowLoadBalancer.html) · [监听器更新](https://support.huaweicloud.com/api-elb/UpdateListener.html) · [厂商 Terraform 实现](https://github.com/huaweicloud/terraform-provider-huaweicloud/blob/master/huaweicloud/services/elb/resource_huaweicloud_elb_listener.go#L798)

执行凭据需要 `elb:loadbalancers:show`、`elb:listeners:show`、`elb:listeners:update`。选择自定义策略时还需要 `elb:security-policies:show`。相关操作进入 `cmp.load-balancer.huawei-tls-policy.v1`，回退前先关闭写入并排空此队列。实际华为云沙箱验收仍待完成。

### 审批绑定腾讯云 CLB 实例 TLS 配置

执行 `0371_tencent_load_balancer_tls_binding` 后刷新目标实例的配置。应用型 CLB 有 HTTPS 监听器，且厂商明确返回无绑定或一个配置 ID 时，控制台显示实例级申请入口。沿用 TLS 策略 API、CLI、独立审批及默认关闭的 `allow_load_balancer_tls_policy` 开关。此操作作用于父实例，目标是账号内已有的 `pz-` 配置。厂商另有域名和转发规则级配置，遵循各自生效范围。 [腾讯云七层个性化配置](https://cloud.tencent.com/document/product/214/15171)

请求省略 `listener_id`。绑定时 `current_policy` 为空，`policy` 为目标配置 ID。解绑时 `current_policy` 为当前配置 ID，`policy` 为空。两种请求都需填写 `tencent_tls`，分别用 `protocols` 和 `ciphers` 声明模板中的 `ssl_protocols` 和 `ssl_ciphers`。协议顺序会规范化，密码套件表达式按原顺序比较。模板含两项时需全部填写。带有其他指令、重复指令或无法识别内容的配置会在派发前拒绝。更换配置需要两次独立审批，依次解绑与绑定，两次之间可能使用实例默认设置。

Worker 需要 `DescribeLoadBalancers`、`DescribeListeners`、`DescribeCustomizedConfigList` 和 `SetCustomizedConfigForLoadBalancer`。它只向腾讯云发送绑定或解绑单个实例的请求。回读要求 `DescribeLoadBalancers` 返回同一实例、可用状态和目标绑定。绑定成功前还会重新检查模板的 TLS 声明。回执丢失时只读确认，点查与写入之间仍有外部修改窗口。回退前关闭写入并排空 `cmp.load-balancer.tencent-tls-binding.v1` 队列。实际腾讯云沙箱验收仍待完成。 [读取配置](https://cloud.tencent.com/document/api/214/60009) · [绑定和解绑](https://cloud.tencent.com/document/product/214/60008)

## 后端成员和健康检查

在刷新命令末尾添加 `--include-backends`，同时采集关联组的成员和厂商报告的健康结果。常规刷新保存基础配置快照，带该参数的刷新保存同一采集批次的配置和后端状态。对应的附加读取权限如下。

| 厂商 | 成员和健康检查来源 |
| --- | --- |
| 腾讯云 | 通用 CLB 使用 `DescribeTargetGroupInstances` 枚举目标组成员，按需使用 `DescribeTargets` 读取监听器及转发规则的直接绑定，用 `DescribeTargetHealth` 读取健康结果。传统 CLB 使用 `DescribeClassicalLBTargets` 枚举实例级默认成员，用 `DescribeClassicalLBHealthStatus` 读取监听器健康结果。 [目标组成员](https://cloud.tencent.com/document/product/214/40556) · [直接绑定](https://cloud.tencent.com/document/product/214/30684) · [传统 CLB 成员](https://cloud.tencent.com/document/api/214/31790) |
| 阿里云 | ALB 和 NLB 使用 `ListServerGroupServers` 和 `GetListenerHealthStatus`。健康结果保留厂商报告的异常、初始化等状态，缺少报告的成员健康状态未知。传统 CLB 从 `DescribeLoadBalancerAttribute` 读取默认组成员，从 `DescribeVServerGroupAttribute` 读取虚拟服务器组成员，用 `DescribeMasterSlaveServerGroups` 和 `DescribeMasterSlaveServerGroupAttribute` 查询主备组，用 `DescribeHealthStatus` 读取监听器健康结果。 [传统 CLB 实例属性](https://www.alibabacloud.com/help/zh/slb/classic-load-balancer/developer-reference/api-slb-2014-05-15-describeloadbalancerattribute) · [主备组列表](https://www.alibabacloud.com/help/zh/slb/classic-load-balancer/developer-reference/api-slb-2014-05-15-describemasterslaveservergroups) · [传统 CLB 健康检查](https://www.alibabacloud.com/help/en/slb/classic-load-balancer/developer-reference/api-slb-2014-05-15-describehealthstatus) |
| 华为云 | 使用 `elb:members:list` 逐组查询成员，只保留当前实例的监听器健康结果。厂商只提供组级状态时，在确认组与单一当前监听器关联的条件下采用。 [ELB 后端成员](https://support.huaweicloud.com/intl/en-us/api-elb/ListMembers.html) |

扩展快照包含 `backends.members` 与 `backends.checks`。成员包含组、端口和厂商提供的权重。检查包含监听器、已知组和规则、端口及状态。两类记录用匿名标识 `key` 关联。应用保留每个父实例的独立随机密钥，同一父实例中，云端端点标识和端口相同时刷新可复用标识。旧快照在迁移后首次扩展刷新时生成新标识。后端地址、厂商实例 ID 和共享组的其他监听器不会落库或进入响应。

`target_groups[].kind` 标识默认组 `default`、主备组 `primary-secondary`、传统虚拟组 `virtual` 和直接绑定 `direct`。传统默认成员由实例登记，`port` 为 `0` 表示后端端口按监听器配置。阿里云默认组的监听器绑定需云端证据，快照继续保留实例级成员。主备成员的 `role` 分为 `primary` 和 `secondary`。腾讯云通用 CLB 的直接成员只纳入未绑定目标组的监听器或转发规则，厂商在关联目标组下重复报告的成员仍归原组。

每个实例的扩展读取最多额外发出 128 次厂商请求，保存至多 4,000 条成员和检查记录。超限、越界响应、限流或不完整分页均保留上一份完整快照。阿里云 NLB 健康接口若返回续页令牌，会将该轮判定为不完整，因为公开的请求合同没有续页参数。未绑定至实例的通用目标组和腾讯云后端云函数仍待纳管。

## 负载均衡改名

执行迁移 `0059_load_balancer_rename` 和 `0060_load_balancer_rename_outbox` 后，项目操作者可在控制台选中已观测负载均衡并申请改名，或通过 CLI 提交同一申请。请求发送前须由另一位有权限的成员审批。默认关闭云端写入，启用时需将 Worker 对应的私有凭据配置设为 `"allow_load_balancer_rename": true`，并启用账号写入模式。

```sh
cloud-manager operations rename-load-balancer TENANT PROJECT --idempotency-key REQUEST_KEY --if-match 7 < rename.json
```

请求体示例以 `account` 表示本平台登记的云账号 ID。`current_name` 填写资产最近盘点的名称，原名称为空时传空字符串。`If-Match` 是归属版本。新名称由 2 至 60 个 ASCII 字母、数字、下划线或短划线组成，以字母开头。

```json
{"account":"prod-cloud","region":"ap-guangzhou","asset_id":"lb-example","current_name":"edge-old","name":"edge-new"}
```

API 使用 `POST /v1/tenants/{tenant}/projects/{project}/load-balancers/rename`，持久受理后返回 `202` 和操作地址。Worker 在发送前复核审批、账号代次和云端旧名称。发送后仅进行观测。腾讯云 CLB 和阿里云 NLB 在有回执时还核对异步任务状态。观察到同一实例以新名称处于可用状态后，同一事务更新资产名称、拦截此前启动的盘点页并写入成功事件。结果不明时可由独立审批人恢复只读观测。厂商原生控制台等外部入口在点查与写入之间仍有并发修改窗口。

| 厂商 | 写入与回执 |
| --- | --- |
| 腾讯云 CLB | `ModifyLoadBalancerAttributes` 与 `DescribeTaskStatus`。 [改名](https://cloud.tencent.com/document/api/214/30680) · [任务状态](https://cloud.tencent.com/document/product/214/30683) |
| 阿里云 | ALB 和 NLB 使用 `UpdateLoadBalancerAttribute`，NLB 使用 `GetJobStatus`。传统 CLB 使用 `SetLoadBalancerName`。 [ALB](https://www.alibabacloud.com/help/zh/slb/application-load-balancer/developer-reference/api-alb-2020-06-16-updateloadbalancerattribute) · [NLB](https://www.alibabacloud.com/help/zh/slb/network-load-balancer/developer-reference/api-nlb-2022-04-30-updateloadbalancerattribute) |
| 华为云 ELB V3 | `UpdateLoadBalancer` 的请求只提交名称，并核对响应的项目及资源标识。 [改名](https://support.huaweicloud.com/api-elb/UpdateLoadBalancer.html) |

真实厂商沙箱验收仍待完成。

## 负载均衡监听器改名

执行迁移 `0061_load_balancer_listener_rename` 后，项目操作者可在负载均衡配置详情中选择监听器并申请改名。API 为 `POST /v1/tenants/{tenant}/projects/{project}/load-balancers/rename-listener`，持久受理后返回 `202` 和操作地址。写入默认关闭。启用时需要账号处于写入模式，且 Worker 私有凭据配置为 `"allow_load_balancer_listener_rename": true`。

```sh
cloud-manager operations rename-load-balancer-listener TENANT PROJECT --idempotency-key REQUEST_KEY --if-match 7 < rename-listener.json
```

```json
{"account":"prod-cloud","region":"cn-hangzhou","asset_id":"nlb-example","listener_id":"lsn-example@443","current_name":"edge-old","name":"edge-new"}
```

`asset_id` 与 `If-Match` 分别绑定父负载均衡的标识及归属版本。`listener_id` 与 `current_name` 来自当前凭据版本的配置快照，未命名时传空字符串。名称限制和独立审批与实例改名相同。同一父实例同时只能有一条进行中的操作申请。

| 产品 | 点查、更新与回执 |
| --- | --- |
| 腾讯云通用 CLB | `DescribeLoadBalancers`、`DescribeListeners`、`ModifyListener`、`DescribeTaskStatus`。 [监听器点查](https://cloud.tencent.com/document/api/214/30686) · [监听器改名](https://cloud.tencent.com/document/product/214/30681) |
| 阿里云 ALB | `GetListenerAttribute`、`UpdateListenerAttribute`、`ListAsynJobs`。 [监听器改名](https://www.alibabacloud.com/help/zh/slb/application-load-balancer/developer-reference/api-alb-2020-06-16-updatelistenerattribute) · [任务状态](https://www.alibabacloud.com/help/en/slb/application-load-balancer/developer-reference/api-alb-2020-06-16-listasynjobs) |
| 阿里云 NLB | `GetListenerAttribute`、`UpdateListenerAttribute`、`GetJobStatus`。 [监听器改名](https://www.alibabacloud.com/help/en/slb/network-load-balancer/developer-reference/api-nlb-2022-04-30-updatelistenerattribute) |
| 阿里云传统 CLB | 按 TCP、UDP、HTTP、HTTPS 分别调用 `DescribeLoadBalancer*ListenerAttribute` 和 `SetLoadBalancer*ListenerAttribute`。更新使用父实例 ID、前端端口与新 `Description`。 [接口清单](https://www.alibabacloud.com/help/en/slb/classic-load-balancer/developer-reference/api-slb-2014-05-15-overview) |
| 华为云 ELB V3 | `ListLoadBalancers`、`ShowListener`、`UpdateListener`。 [监听器点查](https://support.huaweicloud.com/api-elb/ShowListener.html) · [监听器改名](https://support.huaweicloud.com/api-elb/UpdateListener.html) |

Worker 在写入前校验批准记录、账号代次、父实例归属和云端旧名称。结果不明时走只读对账。云端名称确认后，平台在同一事务更新指定监听器的快照字段并写入成功事件。此前启动的刷新无法覆盖新名称。腾讯云传统型 CLB 继续按厂商接口能力仅提供监听器盘点。[腾讯云 ModifyListener 合同](https://cloud.tencent.com/document/api/214/30681)

阿里云传统 CLB 改名前，先应用 `0254_alibaba_classic_listener_rename` 并升级 API 与长操作 Worker。监听器沿用盘点中的 `父实例ID.协议.端口` 标识，例如 `lb-example.https.443`。Worker 复核父实例、端口和只读状态后派发一次描述更新，收到请求 ID 后继续点查实际名称。该操作使用独立队列主题，旧 Worker 不会领取。回退到旧 Worker 前，先停止受理并排空这类任务。真实厂商沙箱仍须核对各协议的 RAM 权限、名称回读及监听配置保持。

## 负载均衡后端组改名

迁移 `0062_load_balancer_target_group_rename` 后重新刷新目标负载均衡的配置快照。控制台为快照中带有 `exclusive: true` 的通用型后端组提供改名入口。应用传统 CLB 专用迁移后，阿里云 `kind: virtual` 的虚拟服务器组也可提交。API 为 `POST /v1/tenants/{tenant}/projects/{project}/load-balancers/rename-target-group`，受理后返回 `202` 和操作地址。需要账号写入模式、Worker 私有凭据配置 `"allow_load_balancer_target_group_rename": true` 及独立审批。

```sh
cloud-manager operations rename-load-balancer-target-group TENANT PROJECT --idempotency-key REQUEST_KEY --if-match 7 < rename-target-group.json
```

```json
{"account":"prod-cloud","region":"cn-hangzhou","asset_id":"nlb-example","target_group_id":"sgp-example","current_name":"group-old","name":"group-new"}
```

`If-Match` 使用父负载均衡归属版本。`current_name` 使用最近一次有效配置快照中的组名，名称规则与实例改名相同。通用型产品须有独占关联证据。传统型产品仅支持阿里云虚拟服务器组的名称变更，默认组和主备组不可提交。同一账号和地域下，同一个后端组只允许一条活动改名申请。

| 产品 | 点查、修改及任务证据 |
| --- | --- |
| 腾讯云通用 CLB | `DescribeLoadBalancers`、`DescribeTargetGroups`、`ModifyTargetGroupAttribute`。以组名、完整关联及父实例状态核对结果。 [目标组属性](https://cloud.tencent.com/document/product/214/40552) |
| 阿里云 ALB | `ListServerGroups`、`UpdateServerGroupAttribute`、`ListAsynJobs`。点查关联清单和组状态，核对任务关联的后端组。 [更新后端组](https://www.alibabacloud.com/help/en/slb/application-load-balancer/developer-reference/api-alb-2020-06-16-updateservergroupattribute) |
| 阿里云 NLB | `ListServerGroups`、`UpdateServerGroupAttribute`、`GetJobStatus`。点查关联清单和组状态，核对回执及任务状态。 [更新后端组](https://www.alibabacloud.com/help/en/slb/network-load-balancer/developer-reference/api-nlb-2022-04-30-updateservergroupattribute) |
| 阿里云传统 CLB | `DescribeVServerGroupAttribute` 返回的父实例 ID 和虚拟服务器组 ID 须与申请一致。`SetVServerGroupAttribute` 只传地域、组 ID 和新名称。 [查询虚拟服务器组](https://www.alibabacloud.com/help/en/slb/classic-load-balancer/developer-reference/api-slb-2014-05-15-describevservergroupattribute) · [更新虚拟服务器组](https://www.alibabacloud.com/help/en/slb/classic-load-balancer/developer-reference/api-slb-2014-05-15-setvservergroupattribute) |
| 华为云 ELB V3 | `ListLoadBalancers`、`ShowPool`、`UpdatePool`。核对所用云项目、后端组和父实例。 [查询后端组](https://support.huaweicloud.com/api-elb/ShowPool.html) · [更新后端组](https://support.huaweicloud.com/api-elb/UpdatePool.html) |

Worker 在发送前复核审批、归属版本及云端关联。只发送名称更新，回执丢失后进行只读对账。只有同一后端组仍独占关联且名称已确认时，平台才原子更新快照和成功事件，并阻止此前开始的刷新覆盖变更。厂商接口没有按父实例做条件更新，平台外创建关联仍可能发生在点查和发送之间。真实厂商沙箱仍待验收。

启用传统 CLB 虚拟组改名时，先应用 `0255_alibaba_classic_target_group_rename`，再升级 API 和长操作 Worker。该操作沿用后端组改名开关，使用独立队列主题。回退到旧 Worker 前，停止受理并排空虚拟组改名任务。

## 调整后端成员权重

执行迁移 `0063_load_balancer_backend_keys` 和 `0064_load_balancer_backend_weight` 后，使用 `--include-backends` 刷新父负载均衡。通用产品的独占后端组和阿里云传统 CLB 的虚拟组中，具有固定端口、已知权重及可唯一定位的成员可提交申请。控制台显示“申请修改权重”，CLI 和 REST API 使用相同审批流程。云端写入默认关闭，启用需要账号处于写入模式，且 Worker 私有凭据配置为 `"allow_load_balancer_backend_weight": true`。

```sh
cloud-manager operations set-load-balancer-backend-weight TENANT PROJECT --idempotency-key REQUEST_KEY --if-match 7 < backend-weight.json
```

```json
{"account":"prod-cloud","region":"cn-hangzhou","asset_id":"nlb-example","target_group_id":"sgp-example","member_key":"19273a49ad02a19123e8f38429acbd80","current_weight":20,"weight":0}
```

API 为 `POST /v1/tenants/{tenant}/projects/{project}/load-balancers/backend-weight`。使用父负载均衡归属版本作为 `If-Match`。原权重和新权重都须填写，范围为 0 至 100 的整数。权重设为 0 可停止向该成员分发新的请求，存量连接由厂商负载均衡策略决定。共享组、传统默认或主备组、直接绑定成员和全端口绑定不走此入口。

| 产品 | 读取成员与执行 |
| --- | --- |
| 腾讯云通用 CLB | `DescribeTargetGroupInstances`、`ModifyTargetGroupInstancesWeight`、`DescribeTaskStatus`。在组内用地址和端口核对唯一目标。 [更新权重](https://cloud.tencent.com/document/api/214/40550) |
| 阿里云 ALB 与 NLB | `ListServerGroupServers`、`UpdateServerGroupServersAttribute`，ALB 使用 `ListAsynJobs`，NLB 使用 `GetJobStatus`。支持固定端口的 ECS、ENI、ECI 或 IP 成员。 [ALB 更新](https://www.alibabacloud.com/help/en/slb/application-load-balancer/developer-reference/api-alb-2020-06-16-updateservergroupserversattribute) · [NLB 更新](https://www.alibabacloud.com/help/en/slb/network-load-balancer/developer-reference/api-nlb-2022-04-30-updateservergroupserversattribute) |
| 阿里云传统 CLB | `DescribeVServerGroupAttribute` 核对父实例和组内成员，`SetVServerGroupAttribute` 提交单个成员的权重。ECS 以实例 ID 和端口寻址，ENI 与 ECI 还要核对明确的 IP。 [更新虚拟组成员权重](https://www.alibabacloud.com/help/en/slb/classic-load-balancer/developer-reference/api-slb-2014-05-15-setvservergroupattribute) |
| 华为云 ELB V3 | `ListMembers`、`UpdateMember`。目前为轮询和最少连接算法的独占组开放。 [更新成员](https://support.huaweicloud.com/api-elb/UpdateMember.html) |

Worker 根据组内点查结果用匿名标识确认成员，平台无需保存云端成员地址或原始 ID。发送前复核审批、归属代次、组的独占关联和当前权重。发送后用厂商状态和同一成员的实际权重确认结果。回执丢失后只读对账。确认成功与发件箱事件同事务保存，晚到的旧快照无法覆盖该权重。厂商的并发外部变更仍可能发生在预检与发送之间。真实厂商沙箱仍待验收。

应用 `0256_alibaba_classic_backend_weight` 并升级 API、盘点控制器和长操作 Worker 后，重新采集传统 CLB 的后端成员快照。控制台仅为具备唯一云端定位证据的虚拟组成员显示权重入口。该动作使用独立队列主题，回退到旧 Worker 前先停止受理并排空这类操作。

## 添加实例到后端组

执行 `cloud-manager migrate` 后，使用 `--include-backends` 刷新父负载均衡的配置快照。通用型产品的独占组及阿里云传统 CLB 的虚拟组支持从同项目、同账号和同地域选择一台已盘点实例。当前入口要求实例运行中、仅有一个可定位的私网 IPv4 地址，且与负载均衡使用同一个 VPC。厂商单独返回组 VPC 时也会核对。新成员初始权重固定为 0，可在验证后通过权重调整流程引流。写入默认关闭，启用需要账号写入模式、Worker 私有凭据中的 `"allow_load_balancer_backend_attach": true` 以及独立审批。

```sh
cloud-manager operations attach-load-balancer-backend TENANT PROJECT --idempotency-key REQUEST_KEY --if-match 7 < attach-backend.json
```

```json
{"account":"prod-cloud","region":"cn-hangzhou","asset_id":"nlb-example","target_group_id":"sgp-example","instance_id":"i-example","instance_revision":4,"port":8080}
```

API 为 `POST /v1/tenants/{tenant}/projects/{project}/load-balancers/attach-backend`。提交时绑定负载均衡的 `If-Match` 和源实例的 `instance_revision`。端口取 1–65535。控制台按项目、账号和地域核对实例后提交版本。活动绑定申请会阻止同组并行变更以及源实例删除或归属转移。升级时，`0069_load_balancer_change_reservations` 和 `0070_load_balancer_change_backfill` 保留进行中操作的资源预约，操作终结后释放预约。确认后，操作详情提供用于后续改权重或解绑的匿名成员标识。

| 产品 | 实例查证及绑定 |
| --- | --- |
| 腾讯云通用 CLB | CVM `DescribeInstances` 读取私网地址，CLB `RegisterTargetGroupInstances` 添加固定端口成员，`DescribeTaskStatus` 检查异步任务。 [注册目标组服务器](https://cloud.tencent.com/document/api/214/40549) |
| 阿里云 ALB/NLB | ECS `DescribeInstances` 核对实例 VPC 和私网地址，`AddServersToServerGroup` 添加 ECS 成员。ALB 使用 `ListAsynJobs`，NLB 使用 `GetJobStatus`。 [ALB 添加](https://www.alibabacloud.com/help/en/slb/application-load-balancer/developer-reference/api-alb-2020-06-16-addserverstoservergroup) · [NLB 添加](https://www.alibabacloud.com/help/en/slb/network-load-balancer/developer-reference/api-nlb-2022-04-30-addserverstoservergroup) |
| 阿里云传统 CLB | `DescribeLoadBalancers` 核对父实例状态和 VPC，`DescribeVServerGroupAttribute` 核对归属和组成员。通过 `AddVServerGroupBackendServers` 绑定单台 ECS 的固定端口。 [绑定虚拟组成员](https://www.alibabacloud.com/help/en/slb/classic-load-balancer/developer-reference/api-slb-2014-05-15-addvservergroupbackendservers) |
| 华为云 ELB V3 | 点查 ECS 及网卡固定 IPv4 地址和子网，使用 `CreateMember` 添加成员。支持轮询或最少连接的同 VPC 后端组。 [创建后端服务器](https://support.huaweicloud.com/api-elb/CreateMember.html) |

Worker 复核独占关系、实例归属、VPC、私网地址和候选绑定是否已存在。发送前保存源端点摘要，平台无需持久化私网 IP 或原始成员 ID。一次发送后只读核查实际出现的单一目标及零权重，地址变化等不匹配情况转入复核。确认终态、快照及事件在同一事务提交，晚到的旧快照结果无法覆盖确认结果。真实厂商沙箱仍待验收。

应用 `0258_alibaba_classic_backend_attach` 并升级 API 和长操作 Worker 后，可从控制台、CLI 或 API 为传统 CLB 虚拟组申请挂载 ECS。父实例须报告可用的 VPC 归属。源端点摘要同时绑定 VPC 与私网地址，任一发生变化时转待复核。挂载使用独立队列，回退到旧 Worker 前先停止受理并排空。

## 解绑已排空的后端成员

迁移 `0065_load_balancer_backend_detach` 后，可通过控制台、CLI 或 API 申请解绑单个成员。当前入口适用于腾讯云通用 CLB、阿里云 ALB/NLB 和华为云 ELB V3 的独占组，以及阿里云传统 CLB 的虚拟组，要求成员有固定端口且云端权重已为 0。请确认存量连接已按业务要求排空。解绑移除负载均衡成员的绑定，云服务器仍归所属项目管理。云端写入默认关闭，启用需要账号处于写入模式、Worker 配置 `"allow_load_balancer_backend_detach": true`，每个申请仍须独立审批。

```sh
cloud-manager operations detach-load-balancer-backend TENANT PROJECT --idempotency-key REQUEST_KEY --if-match 7 < detach-backend.json
```

```json
{"account":"prod-cloud","region":"cn-hangzhou","asset_id":"nlb-example","target_group_id":"sgp-example","member_key":"19273a49ad02a19123e8f38429acbd80","confirm_detach":true}
```

API 为 `POST /v1/tenants/{tenant}/projects/{project}/load-balancers/detach-backend`，持久受理返回 `202`。使用父负载均衡归属版本作为 `If-Match`，并使用带后端数据的配置快照中的成员标识。同一组的改名、改权重及解绑申请互斥。

| 产品 | 解绑及任务确认 |
| --- | --- |
| 腾讯云通用 CLB | `DeregisterTargetGroupInstances`，异步任务用 `DescribeTaskStatus` 查询。 [解绑目标组服务器](https://cloud.tencent.com/document/product/214/40557) |
| 阿里云 ALB 与 NLB | `RemoveServersFromServerGroup`，ALB 核对 `ListAsynJobs` 返回的任务，NLB 核对 `GetJobStatus`。 [ALB 解绑](https://www.alibabacloud.com/help/en/slb/application-load-balancer/developer-reference/api-alb-2020-06-16-removeserversfromservergroup) · [NLB 解绑](https://www.alibabacloud.com/help/en/slb/network-load-balancer/developer-reference/api-nlb-2022-04-30-removeserversfromservergroup) |
| 阿里云传统 CLB | `RemoveVServerGroupBackendServers` 按组、类型、端口和适用的 IP 摘除一个成员。用 `DescribeVServerGroupAttribute` 核对父实例和完整成员列表。 [解绑虚拟组成员](https://www.alibabacloud.com/help/en/slb/classic-load-balancer/developer-reference/api-slb-2014-05-15-removevservergroupbackendservers) |
| 华为云 ELB V3 | 按 IAM 项目、组和成员调用 `DeleteMember`，通过同组完整成员列表确认解绑。 [删除后端服务器](https://support.huaweicloud.com/api-elb/DeleteMember.html) |

Worker 发送前复核审批、归属、独占关联、成员当前权重和唯一身份，并保存厂商实际绑定标识的摘要。结果未知时只读核对。错误、成员仍存在或异步任务未结束都会中断连续缺失证据。连续两次完整观测确认同一绑定已消失后，平台在同一事务清理该成员及能归属到它的健康记录、拦截此前启动的刷新并写入成功事件。真实厂商沙箱仍待验收。

应用 `0257_alibaba_classic_backend_detach` 并升级 API 和长操作 Worker 后，可申请从传统 CLB 虚拟组摘除已排空的 ECS、ENI 和 ECI 成员。ECS 的绑定摘要使用实例 ID 和端口，成员地址变化时仍追踪原绑定。ENI 和 ECI 的摘要包含具体 IP。该动作使用独立队列，回退到旧 Worker 前先停止受理并排空。

## 弹性公网 IP 盘点

应用 `0035_inventory_public_addresses` 和 `0036_network_asset_schedules` 后，使用 `scan-tencent`、`scan-alibaba` 或 `scan-huawei`，在账号和地域参数后传入 `elastic-ip`。也可用同一资源种类登记定时扫描。腾讯云使用 `DescribeAddresses` 的偏移分页并检查返回的地址类型。阿里云使用 `DescribeEipAddresses` 的页号分页并逐条校验地域。华为云使用原 IAM 项目的 V3 列表和厂商标记。厂商单页超过本地上限时，分批提交并使用内容指纹检测续读期间的变化。[腾讯云 API](https://cloud.tencent.com/document/api/215/16702) · [阿里云 API](https://www.alibabacloud.com/help/en/eip/developer-reference/api-vpc-2016-04-28-describeeipaddresses-eips) · [华为云 API](https://support.huaweicloud.com/api-eip/ListPublicipsV3.html)

项目资产列表与控制台支持按公网地址搜索。已分配的地址以规范化后的 `public_addresses` 返回。双栈资产按 IPv4、IPv6 顺序记录。地址变化会写入资产历史，保留变化前后的地址。筛选 `kind=elastic-ip` 的 CSV 在末尾追加 `public_addresses`，同一资产的多个地址用空格分隔。拓扑只展示可验证的云主机或 VPC 关联，并沿用项目可见范围。

## 申请弹性公网 IP

应用 `0037_elastic_ip_creation` 后，可从控制台资产清单申请，也可向 `POST /v1/tenants/{tenant}/projects/{project}/network-operations` 提交。请求需要 `Idempotency-Key`，正文使用 `kind=elastic-ip`、`account`、`region`、`name` 和整数 `bandwidth_mbps`。带宽范围为 5 至 200 Mbps。华为云还需要 `address_pool`，例如 `5_bgp`。CLI 使用 `cloud-manager operations create-network TENANT PROJECT --idempotency-key KEY < elastic-ip.json` 调用同一入口。

账号须处于可写状态，Worker 凭据须配置 `elastic_ip_bandwidth_limit`。默认值为零，关闭申请。华为云配置中的 `huawei_elastic_ip_pool` 须与申请一致。每笔操作由独立审批人审核账号、地域、名称、带宽及地址池。批准后发送前会复核申请人与审批人的权限和凭据版本。

每笔操作申请一个未绑定的 IPv4 地址，采用按流量后付费。腾讯云申请常规 BGP 地址并使用共享地址池，阿里云申请 BGP 后付费地址，华为云使用已配置的地址池和独享带宽。腾讯云和阿里云携带持久 `ClientToken` 并在申请时打关联标签，华为云在首次请求写入关联描述。[腾讯云 AllocateAddresses](https://cloud.tencent.com/document/product/215/16699) · [阿里云 AllocateEipAddress](https://www.alibabacloud.com/help/en/eip/developer-reference/api-vpc-2016-04-28-allocateeipaddress-eips) · [华为云 CreatePublicIpV3](https://support.huaweicloud.com/api-eip/CreatePublicIpV3.html)

Worker 最多发送一次申请。用回执 ID 或关联标记只读核对，确认资源唯一、尚未绑定，且地址类型、带宽和计费设置与申请相符。结果不明时继续对账，证据冲突进入 `needs_review`。独立审批人可恢复只读观测。确认成功后，将地址、项目归属、终态与 `elastic-ip.operation.succeeded` 在同一事务内保存。

## 绑定与解绑弹性公网 IP

应用 `0039_elastic_ip_binding` 并升级 Worker 后，可在控制台资产行提交申请，或向 `POST /v1/tenants/{tenant}/projects/{project}/network-operations/bind-elastic-ip` 和 `/unbind-elastic-ip` 提交。正文包含 `account`、`region`、`asset_id`、`public_address`、`instance_id` 和整数 `instance_revision`。华为云同时提供实例的 `port_id`。请求使用公网 IP 当前归属版本作为 `If-Match`，并提供 `Idempotency-Key`。控制台按同项目、账号和地域核对实例并填入版本。CLI 调用同一合同。

```sh
cloud-manager operations bind-elastic-ip TENANT PROJECT --idempotency-key KEY --if-match REVISION < bind-eip.json
cloud-manager operations unbind-elastic-ip TENANT PROJECT --idempotency-key OTHER_KEY --if-match REVISION < unbind-eip.json
```

Worker 凭据需显式开启 `allow_elastic_ip_binding`，每笔操作须独立审批。两个资源均须归属当前项目，且位于同一可写账号与地域。公网 IP 的其他活动操作、同实例的其他绑定或解绑，以及实例删除会与本申请冲突。实例删除预览通过 `active_elastic_ip_binding` 显示未结束的绑定操作。

- 腾讯云支持 CVM 实例绑定，拒绝封堵、隔离或配置联动释放的地址，解绑沿用不分配普通公网地址的厂商默认值。 [绑定](https://cloud.tencent.com/document/api/215/16700) · [解绑](https://cloud.tencent.com/document/product/215/16703)
- 阿里云支持同地域 VPC ECS 实例，使用持久的 `ClientToken`，解绑请求同时指定原实例 ID。 [绑定](https://www.alibabacloud.com/help/en/eip/developer-reference/api-vpc-2016-04-28-associateeipaddress-eips) · [解绑](https://www.alibabacloud.com/help/en/eip/developer-reference/api-vpc-2016-04-28-unassociateeipaddress-eips)
- 华为云核对项目、ECS 实例及网卡的 IPv4 地址，并按该网卡端口绑定。绑定前拒绝已有弹性公网 IP 的网卡。 [绑定](https://support.huaweicloud.com/intl/en-us/api-eip/AssociatePublicips.html) · [解绑](https://support.huaweicloud.com/api-eip/DisassociatePublicips.html) · [ECS 网卡查询](https://support.huaweicloud.com/intl/zh-cn/api-ecs/ecs_02_0505.html)

发送前点查原地址和绑定关系，记录发送后只读对账。连续两轮确认目标关系后，在同一事务更新拓扑、资产状态和终态事件，并使旧盘点租约失效。解绑须看到原 IPv4 地址仍存在且已解除关联。发现其他实例、端口或地址变化时进入人工复核，审批人可恢复只读观测。厂商解绑接口按地址执行时，应通过单一写入方避免外部控制台在点查与发送之间改绑。

## 释放弹性公网 IP

应用 `0038_elastic_ip_release` 后，可在资产清单的未绑定弹性公网 IP 行申请释放，或向 `POST /v1/tenants/{tenant}/projects/{project}/network-operations/release-elastic-ip` 提交。正文必填 `account`、`region`、`asset_id` 和 `public_address`。使用该资产的当前归属版本作为 `If-Match`，并提供 `Idempotency-Key`。CLI 调用同一入口。

```sh
cloud-manager operations release-elastic-ip TENANT PROJECT --idempotency-key KEY --if-match REVISION < release-eip.json
```

账号须处于可写状态，Worker 凭据须显式开启 `allow_elastic_ip_release`，每笔申请须独立审批。发送前复核申请、审批及账号凭据代次，并按原账号、地域和资源 ID 核对公网地址、绑定、计费和厂商保护状态。腾讯云支持常规按流量后付费 EIP，拒绝封堵或隔离的地址。阿里云支持无共享带宽的按量 EIP，拒绝删除保护、服务托管或连续地址段。华为云支持独享带宽且未锁定的按需 IPv4 EIP。[腾讯云 ReleaseAddresses](https://cloud.tencent.com/document/product/215/16705) · [阿里云 ReleaseEipAddress](https://www.alibabacloud.com/help/en/eip/developer-reference/api-vpc-2016-04-28-releaseeipaddress-eips) · [华为云 DeletePublicIp](https://support.huaweicloud.com/api-eip/DeletePublicIp.html)

记录发送后只读对账。对原资源 ID 连续两次查询得到完整、无后续页的空结果后，资产移除、操作成功和终态事件一并提交。证据矛盾可由独立审批人恢复只读查询。释放后可能无法取回原地址。
