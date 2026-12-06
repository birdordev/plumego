# 三云负载均衡 TLS 变更发布验收

[返回验收目录](../../acceptance.md)

这项验收覆盖阿里云 ALB HTTPS 和 NLB TCPSSL、华为云独享型 ELB V3 HTTPS，以及腾讯云应用型 CLB 实例的 TLS 配置绑定和解绑。[操作方式和厂商权限](../resources/public-networking.md#监听器-tls-配置盘点)

## 采集厂商读回证据

在批准的隔离项目完成指定操作后，用候选提交的干净构建执行采证。`CLOUD_MANAGER_DATABASE_URL` 或 `CLOUD_MANAGER_DATABASE_URL_FILE` 指向主库，数据库身份只需读取权限。`CLOUD_MANAGER_API_TOKEN` 使用目标项目管理员的服务令牌。`CLOUD_MANAGER_CONTROLLER_PROFILES` 指向私有盘点配置映射，映射与配置文件均需权限 `0600` 或更严格。配置必须声明当前 `credential_revision`，并使用有对应厂商读权限的凭据。

```sh
cloud-manager verify-load-balancer-tls lab compute OPERATION_ID > tls-readback.json
```

命令核对独立批准记录、单次派发、成功终态、账号凭据代次和资产归属版本。每次出站读取前和生成报告前都重新核对授权，撤权、换代或同一目标出现更新的活动 TLS 操作会使采证失败。采证读取确切监听器或实例，由适配器核对厂商报告的状态。腾讯云绑定还会回查模板的 TLS 声明。报告保存观测策略、构建版本、审批和终态事件指纹，以及存在时的回执摘要。

一笔请求的证据须在操作结案后及时采集。在同一目标执行下一笔变更前，将上一笔报告归档。若操作在上一笔之后才采证，已执行解绑或回退的当前状态可能无法证明上一笔结果。

## 采集数据面证据

要同时验收数据面，在现场运行采证命令时将 `CLOUD_MANAGER_TLS_TRAFFIC_PROFILE` 指向权限为 `0600` 或更严格的私有 JSON 文件。配置包含 `tenant`、`project`、`operation_id`、`asset_id` 和监听器级动作的 `listener_id`。审批者应先在厂商控制面核对端口及地址属于批准的负载均衡器或监听器，再将配置中的 `plan` 原样纳入签名发布策略的 `load_balancer_tls_policy.traffic`。可以用 `ca_pem` 指定私有 CA，省略时使用系统信任库。

```json
{
  "endpoint": "192.0.2.10:443",
  "server_name": "sandbox.example.test",
  "leaf_spki_sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "versions": ["TLS1.2", "TLS1.3"],
  "https": {
    "path": "/readyz",
    "status": 200,
    "body_sha256": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
  }
}
```

将示例指纹换成实际叶证书 DER 格式 SubjectPublicKeyInfo 和探测响应正文的 SHA-256 小写十六进制。`endpoint` 使用明确的 IP 与端口，IPv6 使用方括号。采集器按批准顺序为每个版本建立新连接，核对 SNI、证书链和公钥指纹。省略 `https` 时只验收握手，可用于 NLB TCPSSL。配置 `https` 时同一条连接执行一次 HTTP/1.1 GET，核对精确状态和最多 4 KiB 的未压缩正文。采集器直连指定 IP，在每次探测前和写报告前复核权限。报告只保存协商参数和摘要。握手、响应或授权核验失败时命令返回非零。 [Go TLS 验证接口](https://pkg.go.dev/crypto/tls#Config)

## 签名验证

在批准的发布策略中启用 `require_api_revision` 和 `require_worker_revision`。动作填写 `set-load-balancer-tls-policy`，并指定 `target` 和 `load_balancer_tls_policy`。以下为阿里云 ALB 的用例片段，`receipt` 可填写 `native` 或 `absent`，分别要求账本存在或缺少厂商回执。`absent` 证明账本无回执且厂商当前状态符合批准结果。要证明回执在传输途中丢失，仍须留存原始故障注入记录。

```json
{
  "name": "alb-policy-change",
  "provider": "alibaba-ecs",
  "account": "sandbox-alb",
  "region": "cn-hangzhou",
  "action": "set-load-balancer-tls-policy",
  "expected_status": "succeeded",
  "provider_api_version": "2020-06-16",
  "target": {"asset_id": "alb-fixture", "resource_kind": "load-balancer"},
  "load_balancer_tls_policy": {
    "product": "alibaba-alb",
    "listener_id": "lsn-fixture",
    "current_policy": "tls_cipher_policy_1_2",
    "policy": "tls_cipher_policy_1_2_strict",
    "ownership_revision": 5,
    "credential_revision": 2,
    "receipt": "native"
  }
}
```

NLB 使用 `alibaba-nlb` 和 API `2022-04-30`。华为云使用 `huawei-elb` 和 API `v3`。腾讯云使用 `tencent-clb` 和 API `2018-03-17`，省略 `listener_id`，并原样登记批准的 `tencent_tls` 协议版本和密码套件表达式。腾讯云解绑必须观测到明确的空字符串，字段缺失会被拒绝。 [阿里云 ALB](https://www.alibabacloud.com/help/en/slb/application-load-balancer/developer-reference/api-alb-2020-06-16-getlistenerattribute) · [阿里云 NLB](https://www.alibabacloud.com/help/en/slb/network-load-balancer/developer-reference/api-nlb-2022-04-30-getlistenerattribute) · [华为云 ELB](https://support.huaweicloud.com/api-elb/ShowListener.html) · [腾讯云 CLB](https://cloud.tencent.com/document/api/214/30685)

将 `tls-readback.json` 原样登记为对应签名用例的 `raw_result`，按完整字节计算 SHA-256。其余归档字段沿用普通操作验收。`operations verify-release` 通过线上账本核对资源、批准意图、代次、审批和派发证据、回执以及终态，再校验签名报告中的厂商状态、观测时间窗和构建版本。报告错配会按意图、版本、范围、时窗、回执或观测结果给出具体问题码。 [签名验收命令与归档结构](release.md#目标环境操作发布证据)

策略包含 `traffic` 时，验收逐项检查观测所用地址、SNI、叶证书公钥、TLS 版本及其协商密码套件，并按计划核对 HTTPS 状态与响应摘要。缺少任何批准样本或观测错配返回 `load_balancer_tls_traffic_unverified`。
