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

应用迁移 `0410_local_certificate_preflights`，更新 API、控制台、站点连接器和告警控制器。在「本地资源 → 应用交付 → 站点证书绑定」选择域名和证书版本，再点「检查证书绑定」。目录由连接器上报，项目管理员可以查看。连接器只读核对 Caddy 配置、当前证书和后端探针。管理员可以预览域名、网关版本、新旧叶证书指纹和到期时间，再提交给另一位具备项目审批权限的用户。提交、审批和写入授权均核对目录代次。目录、代次或制品不一致时需要重新检查。上游地址、私钥和站点文件路径均留在连接器。

也可在站点生成计划并通过「提交交付计划」导入 JSON。

```sh
site-delivery certificate-binding-plan -certificate-profile /etc/plumego/tls/bind.json \
  -id site-example-bind-tls-2026-12 > certificate-plan.json
```

## 执行验证与恢复

执行器取得租约和写入授权后，使用 Caddy 的 `ETag` 和 `If-Match` 替换指定的证书条目。随后核对读回配置、证书链、域名和站点 HTTPS 健康状态。 [Caddy 配置并发控制](https://caddyserver.com/docs/api#concurrent-config-changes)

验证失败时，执行器核对当前配置仍是本次写入结果、回退证书文件仍匹配计划基线，再恢复原有配置。确认原有证书状态后，回执显示「已恢复原证书配置」。若期间发生外部配置变更或无法确认回退结果，平台显示待核对。处理前先核对 Caddy 实际配置与站点状态。执行端丢失成功回执时，可只读核验当前证书和 HTTPS。主动切回仍有效的旧版本时，使用旧制品重新生成计划并审批。

站点证书监控继续检查运行时状态。通过公网 ACME 自动签发与续期的站点使用 [Caddy 自动 HTTPS](https://caddyserver.com/docs/automatic-https) 配置。

```sh
cd reference/with-cloud-manager
CMP_TEST_DELIVERY_CADDY=/path/to/caddy go test ./app/localruntime -run '^TestLiveSiteCertificateBinding$' -v
CLOUD_MANAGER_TEST_DATABASE_URL="$test_dsn" go test ./app/integration/api -run '^TestSiteCertificateBindingApprovalAndReceipts$' -v
CLOUD_MANAGER_TEST_DATABASE_URL="$test_dsn" go test ./app/integration/api -run '^TestCertificateCatalogPreflightRequiresCurrentTarget$' -v
```
