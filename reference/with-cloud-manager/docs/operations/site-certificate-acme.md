# Caddy 站点的 ACME 签发与续期

站点可通过审批为一个已登记的域名启用 Caddy 原生 ACME 自动签发和续期。默认使用 HTTP-01，也可为站点配置 DNS-01。Caddy 在站点侧创建或复用 ACME 账号，并以现有存储保存账号和证书私钥。[Caddy 自动 HTTPS](https://caddyserver.com/docs/automatic-https)

## 准备站点

将目标域名登记到站点网关 profile 并应用路由，确认应用健康检查通过。使用 HTTP-01 时，为域名配置 DNS，让公共 CA 从公网 80 端口访问该 Caddy 实例的 HTTP 监听器。站点内转发到其他端口时，在 Caddy 的 `apps.http.http_port` 声明实际监听端口。[HTTP-01 验证](https://letsencrypt.org/docs/challenge-types/#http-01-challenge)

由 Caddy 直接终止 TLS 时，目标 HTTPS server 需要明确启用 TLS，并在其 `automatic_https` 下通过 `skip_certificates` 为该域名预留独立的签发策略。例如为 `site.example.net` 设置 `{"skip_certificates":["site.example.net"]}`，然后使用默认 TLS 证书选择或无证书标签限制的 SNI 策略。直连模式的预检要求目标尚未启用其他签发策略，且没有可用的已绑定证书。保留既有 PEM 证书和流量期间启用 ACME，可选用下述独立 TLS 入口。

在连接器所在站点创建权限为 `0600` 的 profile。`directory` 使用站点管理员确认的 HTTPS 目录，`email` 用于 CA 账号。确认接受该 CA 的服务条款后设置 `accept_terms`。

```json
{
  "gateway_profile": "/etc/plumego/sites/gateway.json",
  "domain": "site.example.net",
  "version": "acme-v1",
  "directory": "https://acme-v02.api.letsencrypt.org/directory",
  "email": "certificates@example.net",
  "accept_terms": true
}
```

私有 CA 可在签发 profile 的 `authority_ca` 填写 ACME HTTPS 服务的信任 CA 文件，网关 profile 的 `root_ca` 则用于验证最终签发的站点证书。两个文件留在站点，并使用 `0600` 权限。

### 使用 DNS-01

在支持全局 DNS 提供商的 Caddy 2.10 或更高版本中安装站点实际使用的 DNS 插件，并配置 `apps.tls.dns`。插件凭据由 Caddy 的站点配置或环境变量提供，授权范围应覆盖目标域名挑战 TXT 的写入和删除。使用公共 CA 时，确保 CA 能从公开 DNS 查询挑战记录。[Caddy 全局 DNS 提供商](https://caddyserver.com/docs/caddyfile/options#dns) · [DNS-01 验证](https://letsencrypt.org/docs/challenge-types/#dns-01-challenge)

在上述签发 profile 增加以下字段。将插件名替换成站点实际配置的模块名。

```json
{
  "challenge": "dns-01",
  "dns_provider": "alidns",
  "dns_propagation_seconds": 120
}
```

`dns_propagation_seconds` 的默认值为 120 秒，可设为 10 至 300 秒。可选的 `dns_resolvers` 最多包含 4 个 IP 地址或带端口的 IP 地址。连接器核对签发 profile 与活动 Caddy 配置的插件名，并将插件名写入审批计划。此模式直接通过 DNS 验证，无需专用 HTTP 监听器。每张计划对应一个已登记的确切站点域名。

### 使用独立 TLS 入口

先按[独立 TLS 入口部署说明](site-certificate-binding.md#使用独立-tls-入口切换证书)运行流量 Caddy 和 `site-delivery gateway-serve-tls`。在同一站点启动专用签发 Caddy，使用独立的配置及数据目录。为连接器及签发进程准备权限为 `0700` 的专用存储根目录。签发进程的管理套接字放在单独的 `0700` 目录，由原站点连接器访问。

以下为 HTTP-01 专用实例的初始配置。公网的 80 端口应能到达此实例的验证监听器。

```json
{
  "admin": {"listen": "unix//run/plumego-acme/admin.sock"},
  "apps": {
    "http": {
      "http_port": 80,
      "servers": {
        "challenge": {"listen": [":80"], "automatic_https": {"disable": true}, "routes": []}
      }
    },
    "tls": {}
  }
}
```

使用 DNS-01 时可省略 `http` 应用，把 DNS 插件配置放在专用实例的 `apps.tls.dns`。生产进程重启时应从 Caddy 持久化的已审批配置恢复。保持签发存储、ACME 账号和挑战入口可用。

在该域名的签发 profile 增加以下字段。

```json
{
  "tls_ingress": {
    "issuer_socket": "/run/plumego-acme/admin.sock",
    "state_directory": "/var/lib/plumego-acme"
  }
}
```

签发进程只处理 ACME 验证和续期。连接器从每项审批独立的 Caddy 存储读取证书，在站点验证私钥匹配、确切域名和信任链，再把新版本原子交付给 TLS 入口。等待首次签发期间，入口继续提供原证书。后续证书到期时间晚于当前版本时，连接器在确认已批准签发策略和健康探针后自动切换。切换失败会尝试恢复上一版本。流量 Caddy 在整个过程中继续使用既有路由。[Caddy 文件存储配置](https://caddyserver.com/docs/json/apps/tls/automation/policies/storage/file_system/)

手工绑定其他证书后，连接器停止为该域名自动切换。签发实例可能继续续期，站点管理员可单独停用原签发策略。证书版本和私钥保留在站点保护目录中，禁止删除当前入口引用的版本。

### 轮换独立 TLS 入口的 ACME 账号

复制当前正在供证的签发 profile，指定新版本，并设置 `rotate_from_profile` 为当前 profile 的绝对路径。两个文件都使用 `0600` 权限。保留同一站点、网关、CA、挑战方式、DNS 插件、签发套接字和存储根目录。把新 profile 加入连接器目录，完成一次新的预检与独立审批。网页会显示当前和后继账号版本，站点端核对当前 TLS 入口登记和签发策略。

```json
{
  "version": "acme-v2",
  "rotate_from_profile": "/etc/plumego/sites/acme-v1.json"
}
```

连接器先在专用签发 Caddy 上解除该域名，再加载使用独立存储的后继策略。TLS 入口继续提供当前证书。后继账号签发的新证书通过站点健康和 HTTPS 验证后，入口才切换。签发或验证失败时，执行器按 Caddy 配置版本恢复前序策略。遇到并发修改则保留当前配置，并等待对账。后续定期续签由后继策略负责。站点管理员按 CA 流程处置旧账号与密钥；同一账号的密钥交接属于 CA 的独立操作。[Caddy 策略存储](https://caddyserver.com/docs/json/apps/tls/automation/policies/) · [ACME 账号密钥交接](https://datatracker.ietf.org/doc/html/rfc8555#section-7.3.5)

轮换前保存签发 Caddy 的已知可用配置。若执行器进程在切换中被强制终止，在操作单核对当前活动证书。入口已使用后继证书时，先执行只读对账。入口仍使用前序证书时，由站点管理员检查配置是否有并发改动，再恢复前序签发策略并重新预检。保留入口当前引用的证书目录以及轮换涉及的两个 profile。

## 提交计划和查看证据

将 profile 的绝对路径加入站点连接器的 `certificate_automation_profiles`，启用 `operation_workers` 和持久化的 `operation_journal`。应用数据库迁移 `0411_local_certificate_acme_preflights`，再升级 API、控制台、站点连接器和告警控制器。

项目管理员在「本地资源 → 应用交付 → 启用 ACME 签发」选择已登记站点和版本，点击「检查签发条件」。连接器只读核对网关和应用状态。预检通过后可查看域名、网关版本、签发机构来源、验证方式、适用的 DNS 插件和独立 TLS 入口启用状态，再提交独立审批。配置或登记代次变化后，系统会要求重新预检。签发账号邮箱、完整 CA 目录、DNS 凭据和站点文件路径留在站点。

需要从站点发起时，也可生成计划文件并在「提交交付计划」导入。

```sh
site-delivery certificate-acme-plan -certificate-profile /etc/plumego/sites/acme.json \
  -id site-acme-v1 > certificate-acme-plan.json
```

由另一位审批人员批准。执行端再次核对站点、CA 配置和 Caddy 配置版本，再取得写入授权。

执行器只加入目标域名的签发政策和自动化域名登记。回执包含经过 HTTPS 验证的叶证书 SHA-256 和到期时间。首次验证在执行端有时间上限；如果签发或站点检查失败且 Caddy 配置仍与本次变更一致，则恢复原配置。配置并发变更时保留当前配置供对账。连接器重试时可以只读核对已经启用的策略和站点证书。[Caddy 配置并发控制](https://caddyserver.com/docs/api#concurrent-config-changes)

签发任务支持续租，领取后总执行窗口为 10 分钟。后续续期由 Caddy 执行。通过「站点证书」监控源检查新证书、到期告警和恢复状态，确保 Caddy 账号的证书存储、所选验证入口及相关凭据持续可用。

## 隔离验收

测试使用真实 Caddy、Pebble HTTPS 目录和启用真实 HTTP-01 验证的 Pebble VA。把 `managed-acme.example.test` 指到测试机，配置 Pebble 的阻断域名 `blocked-domain.example`，由测试启动 Caddy HTTP 监听器。分别配置 Pebble 入口 CA 和签发根 CA 的 PEM 文件。可将 Pebble 的默认测试证书有效期设为 90 秒以验证实际续期。

```sh
cd reference/with-cloud-manager
CMP_TEST_DELIVERY_CADDY=/path/to/caddy \
  CMP_TEST_ACME_DIRECTORY=https://localhost:14000/dir \
  CMP_TEST_ACME_AUTHORITY_CA=/path/to/pebble-api-ca.pem \
  CMP_TEST_ACME_SITE_CA=/path/to/pebble-root-ca.pem \
  CMP_TEST_ACME_HTTP_PORT=5002 CMP_TEST_ACME_EXPECT_RENEWAL=1 \
  go test ./app/localruntime -run '^TestLiveSiteCertificateACME$' -timeout 4m -v
```

Pebble 在另一个隔离容器中运行时，可用 `CMP_TEST_ACME_HTTP_LISTEN_IP` 指定同一测试网络上可达的监听地址。

验收 DNS-01 时，使 Pebble 和 Caddy 均可查询隔离权威 DNS 的测试区域。使用带测试 DNS 插件的 Caddy，把 `CMP_TEST_ACME_DNS_PROVIDER_CONFIG` 指向其全局 DNS 插件 JSON 文件，并将 `CMP_TEST_ACME_DNS_RESOLVER` 设为隔离解析器的 IP 和端口，可省略 `CMP_TEST_ACME_HTTP_PORT`。测试检查签发、续期、失败回退和挑战 TXT 清理。测试账号应仅能更新测试域名。

独立 TLS 入口验收使用相同环境变量，将测试名换为 `TestLiveTLSIngressACMEIssuanceAndRenewal`。该用例会等待实际续期，核对新旧证书、同入口的另一个站点、流量和签发 Caddy 配置、拒绝签发后的配置回滚，以及手工绑定后的自动切换状态。

自动续期会先在 TLS 入口状态目录持久化目标域名的新旧证书指纹、材料位置和流量后端版本。连接器在发布后退出时，下次轮询重新验证 HTTPS、业务健康和后端版本。验证失败且原证书仍可核对时，会恢复该域名的原记录。其他域名的新绑定随当前状态保留。若该域名已有更新的人工绑定，旧检查点会被清理。请在确认切换结果前保留两份证书材料与入口状态目录。

用 `TestLiveTLSIngressACMEInterruptedRenewal` 演练连接器进程在候选证书状态落盘后被终止。测试先让目标域名的 HTTPS 健康探针返回 503 验证回退，再在健康恢复后验证另一轮中断可以确认已经发布的候选证书。演练同时核对同入口另一域名的新绑定得以保留。

账号轮换验收使用 `TestLiveTLSIngressACMEAccountRotation`，核对两份独立的 CA 注册、拒绝审批、签发中断时的配置恢复、切换期间的 HTTPS 连续性和后继策略的只读回执。此用例可使用 Pebble 的默认签发有效期。

### 续期失败和告警恢复演练

在隔离网络内让 Pebble 通过 HTTP-01 验证 `managed-acme.example.test`。仅保留一个签发配置，将有效期设为 3650 秒，确保 Caddy 选中的配置符合一小时临期阈值。把该域名解析到运行测试的主机，Pebble 须能访问测试指定的 HTTP 端口。测试通过隔离的 ACME 中继缩短续期等待，并在首次签发后拒绝续期订单。演练每 250 毫秒重新建立受信 HTTPS 连接，在拒绝续期期间核对服务仍返回原证书。待连接器上报旧证书临期、项目告警打开且通知送达后，再恢复签发。测试核对新证书指纹和到期时间、原告警结案及签名恢复通知。 [Pebble 默认配置](https://github.com/letsencrypt/pebble/blob/main/test/config/pebble-config.json)

```sh
cd reference/with-cloud-manager
CMP_TEST_ACME_RENEWAL_DRILL=1 \
  CMP_TEST_DELIVERY_CADDY=/path/to/caddy \
  CMP_TEST_ACME_DIRECTORY=https://pebble:14000/dir \
  CMP_TEST_ACME_DRILL_ROOT_ENDPOINT=https://pebble:15000/roots/0 \
  CMP_TEST_ACME_AUTHORITY_CA=/path/to/pebble-api-ca.pem \
  CMP_TEST_ACME_AUTHORITY_NAME=localhost \
  CMP_TEST_ACME_HTTP_PORT=5002 \
  CLOUD_MANAGER_TEST_DATABASE_URL='host=drill-db user=cmp_stage dbname=cmp_stage sslmode=disable' \
  go test ./app/integration/api -run '^TestAcceptanceACMERenewalFailureAndRecovery$' -timeout 5m -v
```

`CMP_TEST_ACME_AUTHORITY_NAME` 填写 Pebble HTTPS 证书中的校验名称。证书名称与连接地址相同时可以省略。Pebble 和 Caddy 同机时，可设置 `CMP_TEST_ACME_HTTP_LISTEN_IP=127.0.0.1`，并使 Pebble 的测试解析器把演练域名指向回环地址。示例数据库地址仅用于隔离容器网络，数据库需允许测试创建和清理独立 schema。

### 从控制台核对换证历史

在连接器的网站证书面板中选择监控来源，展开「证书变化历史」。最新记录排在前面。展开网关记录可查看当时的域名、TLS 状态、HTTP 状态、到期时间和证书 SHA-256。点击「指纹已变化」查看前后指纹和到期时间。比对会跳过采集失败及同一域名的 TLS 握手失败。网关变更或域名从完整配置中消失后，重新建立比对基线。

例如，续期被拒绝后，先核对原证书是否临期、HTTPS 是否仍正常。恢复签发后，检查新指纹、到期时间和 HTTP 状态，再确认告警已结案。指纹变化本身不能说明签发方式或续期是否成功。监控来源不可用期间没有新的站点证据，当前面板保留的最后一次成功结果不会写入失败快照。

- 先应用迁移 `0482_local_website_certificate_history`，再升级 API 和控制台。已有来源仅以最后一次上报为起点，不推断更早的变化。
- 每个来源最多保留最近 64 次状态变化。来源可用性、临期阈值、网关、版本或站点观测发生变化时记录。相同状态重复上报、单纯调整站点顺序或过时上报不新增记录。历史随监控来源删除。告警控制器清理超过七天未上报的来源时，同步清除该来源的历史。
- 项目成员可查询 `GET /v1/tenants/{tenant}/projects/{project}/local-connectors/{connector}/website-certificates/history?source=ingress`。必须提供唯一的来源名。没有匹配记录时返回空列表。仅在展开历史时请求，并每 30 秒刷新。历史不包含证书私钥、证书正文、ACME 账号或本地文件路径。
