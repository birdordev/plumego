# 站点证书导入与审批绑定

站点可将已签发的 PEM 证书绑定到已登记的 Caddy 域名。私钥和证书链保存在站点执行端。控制台中的计划只包含域名、有效期、版本和摘要。

## 导入到站点

创建站点执行账号独占的 `0700` 目录，将证书链、对应私钥及导入配置放入该目录，权限设为 `0600`。PEM 证书链以叶证书开头，其后按签发顺序附加中间证书。叶证书必须有效且只含一个与站点完全一致的 DNS SAN，私钥必须与证书匹配。Caddy 与连接器使用同一站点账号访问证书和本地管理套接字。

```json
{
  "domain": "site.example.net",
  "version": "tls-2026-12",
  "certificate": "/etc/plumego/tls/incoming/fullchain.pem",
  "private_key": "/etc/plumego/tls/incoming/privkey.pem"
}
```

```sh
site-delivery certificate-import -certificate-profile /etc/plumego/tls/import.json \
  -destination /etc/plumego/tls/bundles/tls-2026-12
```

每版使用新目录。命令校验证书和密钥后原子写入，并输出版本、到期时间、叶证书和证书链的 SHA-256。保留当前版本和仍需恢复的旧版本。

### 为内网站点生成自签证书

在站点执行端创建权限为 `0600` 的自签配置。域名须与绑定目标一致，有效期可设为 1 至 90 天，省略时使用 30 天。每个版本生成一把独立的 ECDSA P-256 私钥及一个只适用于该 DNS 名称的 TLS 服务端叶证书。

```json
{
  "domain": "internal.example.test",
  "version": "local-v1",
  "valid_days": 30
}
```

```sh
site-delivery certificate-self-sign -certificate-profile /etc/plumego/tls/self-sign.json \
  -destination /etc/plumego/tls/bundles/local-v1
```

命令将生成的证书、私钥和摘要写入新版本目录。登记绑定配置前，将该版本的 `certificate.pem` 加入站点网关 profile 所用的私有信任文件 `root_ca`，并通过受控渠道给需要访问该站点的客户端配置信任。核对叶证书指纹，只分发公开的证书 PEM。已有站点做替换时，先同时信任旧证书与新证书，保留旧信任和版本目录供回退。可以使用 `curl --cacert /path/to/certificate.pem https://internal.example.test` 做单次显式信任验证。[curl 证书验证](https://curl.se/docs/sslcerts.html)

## 配置 Caddy 站点并登记版本

先在网关 profile 登记域名和业务探针，并将站点路由装入指定 Caddy server。在该 server 的 `tls_connection_policies` 中加入精确域名选择策略，确保它先于兜底或通配策略。每个纳管域名使用独占标签 `plumego-cert-<domain>`。在 `apps.tls.certificates` 下建立 `load_files` 数组，首次绑定时可为空。接管已装的 PEM 文件时，为对应条目保留同一个独占标签。 [Caddy TLS 连接策略](https://caddyserver.com/docs/json/apps/http/servers/tls_connection_policies/) · [Caddy 文件证书加载](https://caddyserver.com/docs/json/apps/tls/certificates/load_files)

```json
{
  "match": {"sni": ["site.example.net"]},
  "certificate_selection": {"any_tag": ["plumego-cert-site.example.net"]}
}
```

绑定配置使用绝对路径。网关 profile 设置了私有 CA 时，证书链须受该 CA 信任，否则采用系统根证书。生成计划时也会验证本地后端探针。

```json
{
  "gateway_profile": "/etc/plumego/sites/gateway.json",
  "domain": "site.example.net",
  "version": "tls-2026-12",
  "certificate_bundle": "/etc/plumego/tls/bundles/tls-2026-12"
}
```

将绑定配置的绝对路径加入站点连接器的 `certificate_binding_profiles`，并按[应用交付指引](application-delivery.md)启用目标执行 worker 和持久化执行日志。同一域名可登记多个证书版本，每次绑定只批准一个域名和版本。

## 浏览器预检与审批

应用迁移 `0410_local_certificate_preflights`，更新 API、控制台、站点连接器和告警控制器。在「本地资源 → 应用交付 → 站点证书绑定」选择域名和证书版本，再点「检查证书绑定」。目录由连接器上报，项目管理员可以查看。连接器只读核对 Caddy 配置、当前证书和后端探针。管理员可以预览域名、网关版本、新旧叶证书指纹和到期时间，再提交给另一位具备项目审批权限的用户。新增的自签版本在目录和计划中展示自签标记，计划同时提示客户端信任要求。提交、审批和写入授权均核对目录代次。目录、代次或制品不一致时需要重新检查。上游地址、私钥和站点文件路径均留在连接器。

也可在站点生成计划并通过「提交交付计划」导入 JSON。

```sh
site-delivery certificate-binding-plan -certificate-profile /etc/plumego/tls/bind.json \
  -id site-example-bind-tls-2026-12 > certificate-plan.json
```

## 执行验证与恢复

执行器取得租约和写入授权后，重新读取站点信任配置和制品，然后使用 Caddy 的 `ETag` 和 `If-Match` 替换指定的证书条目。授权期间撤下自签证书的信任时，执行器拒绝写入。写入后核对读回配置、证书链、域名和站点 HTTPS 健康状态。[Caddy 配置并发控制](https://caddyserver.com/docs/api#concurrent-config-changes)

验证失败时，执行器核对当前配置仍是本次写入结果、回退证书文件仍匹配计划基线，再恢复原有配置。确认原有证书状态后，回执显示「已恢复原证书配置」。若期间发生外部配置变更或无法确认回退结果，平台显示待核对。处理前先核对 Caddy 实际配置与站点状态。执行端丢失成功回执时，可只读核验当前证书和 HTTPS。主动切回仍有效的旧版本时，使用旧制品重新生成计划并审批。

站点证书监控继续检查运行时状态。需要自动签发与续期的新站点可通过[站点 ACME 审批流程](site-certificate-acme.md)启用 HTTP-01。

```sh
cd reference/with-cloud-manager
CMP_TEST_DELIVERY_CADDY=/path/to/caddy go test ./app/localruntime -run '^TestLive(Site|SelfSigned)CertificateBinding$' -v
CLOUD_MANAGER_TEST_DATABASE_URL="$test_dsn" go test ./app/integration/api -run '^TestSiteCertificateBindingApprovalAndReceipts$' -v
CLOUD_MANAGER_TEST_DATABASE_URL="$test_dsn" go test ./app/integration/api -run '^TestCertificateCatalogPreflightRequiresCurrentTarget$' -v
```

实时测试并发记录重载期间目标域名和相邻域名的新 HTTPS 请求失败数。设置 `CMP_TEST_CERTIFICATE_CUTOVER_STRICT=1` 时，有失败的采样会使测试失败。隔离测试中，单实例 Caddy 在配置重载期间曾出现相邻站点新连接失败，要求全程可用的站点仍需验证入口流量切换。 [Caddy 新连接送达问题](https://github.com/caddyserver/caddy/issues/8233)

## 使用独立 TLS 入口切换证书

需要在后续证书更新期间保留在途请求时，可以在站点网关 profile 中启用 TLS 入口。它使用独立的 HTTPS 监听，Caddy 通过仅站点执行账号可访问的 Unix socket 处理 HTTP 路由。网关初始化会生成此 Caddy 监听及 Unix 可信代理配置。两个进程使用同一站点账号，状态目录与 Unix socket 的父目录设为 `0700`。 [Caddy Unix 可信代理](https://caddyserver.com/docs/caddyfile/options#trusted_proxies_unix)

```json
{
  "tls_port": 8443,
  "tls_ingress": {
    "listen_ip": "127.0.0.1",
    "backend_socket": "/run/plumego/sites/backend.sock",
    "state_directory": "/var/lib/plumego/sites/tls-state"
  }
}
```

```sh
site-delivery gateway-bootstrap -gateway /etc/plumego/sites/ingress.json
site-delivery gateway-serve-tls -gateway /etc/plumego/sites/ingress.json
```

先用生成的配置启动 Caddy 并按网关审批流程应用路由。将入口作为独立服务运行，再用上文的证书绑定审批激活各域名的初始版本。入口最多登记 24 个证书。生产接入使用显式的 `127.0.0.1` 或 `0.0.0.0` 监听和站点允许的端口。入口校验 HTTP Host 与 TLS SNI 一致，并重新生成转发身份头。

后续按相同的浏览器预检和独立审批替换 PEM 或自签证书。入口采用持久化的生效版本，正常每 250 毫秒检查一次。证书校验后以原子方式切换给新握手使用，已建立的 TLS 连接继续处理请求。执行器核对健康路径、证书指纹和 Caddy 路由配置。失败时恢复前一个证书版本并读回，进程重启时读取上次持久化结果。上报目录和审批计划标注 TLS 入口生效方式。

已有站点首次迁入时，先在另一监听地址或端口预装旧证书和全部站点路由，逐域名验证后再由现有负载均衡入口转入流量并排空旧连接。首次流量切换需要按实际入口单独验收。此模式覆盖版本化 PEM、自签绑定及[独立签发进程处理的 ACME 签发和续期](site-certificate-acme.md#使用独立-tls-入口)。

```sh
cd reference/with-cloud-manager
CMP_TEST_DELIVERY_CADDY=/path/to/caddy \
  go test ./app/localruntime -run '^TestLiveTLSIngressCertificateCutover$' -v
```

## 在控制台签发自签证书

运行 `migrate` 应用 `0438_local_certificate_self_signed_preflights`。在站点连接器的 `certificate_self_signed_profiles` 中登记站点签发配置，并配置现有的 `operation_workers` 和 `operation_journal`。每项签发配置包含 `gateway_profile`、已在网关登记的 `domain`、新 `version`、1–90 的 `valid_days` 和 `certificate_bundle`。配置和证书目标目录由站点管理。目标目录的父目录须为现有私有目录。目标版本必须空出，签发不会覆盖已有版本。

站点签发配置示例

```json
{
  "gateway_profile": "/srv/site/gateway.json",
  "domain": "managed.example.test",
  "version": "self-2026-12",
  "valid_days": 30,
  "certificate_bundle": "/srv/site/certificates/self-2026-12"
}
```

项目管理员在站点交付面板选择「生成自签证书」，从目录选取域名及版本，等待预检并提交操作。独立审批人批准后，连接器重新校验目录代次、签发配置和写授权，在站点生成私钥与证书，原子发布版本并读回校验。控制台显示叶证书指纹和到期时间。私钥留在站点，文件权限为 `0600`。

回执丢失时，后续领取进入只读核对。连接器使用签发操作绑定的证书序列号、域名、版本和有效期核对已有文件。同名的其他证书不能作为本次签发成功的证据。

签发完成后，由站点管理员配置所需信任，并将签发目录登记为证书绑定目标。使用已有的绑定预检和独立审批切换 HTTPS 证书。
