# 原生 LNMP 站点接入 Caddy

Caddy 和连接器与原生 LNMP 服务运行在同一台 Linux 主机上。先按[原生 LNMP 发布流程](application-delivery.md#从应用交付审批原生-lnmp-发布)激活一个版本，确认站点通过 `/readyz`。连接器需要以 root 读取已安装的 systemd 单元和站点配置。

在网关 profile 的 `sites` 中为域名登记原生站点制品。三个字段沿用原生 LNMP 激活配置中的制品引用。

```json
{
  "domain": "native.example.test",
  "native_lnmp": {
    "site_profile": "/srv/sites/native/private/v1.json",
    "bundle": "/srv/sites/native/private/bundle-v1",
    "receipt_sha256": "<receipt.json 的 SHA-256>"
  }
}
```

每个域名指定一种来源。Compose 站点使用原有的 `bundle` 字段。多个域名可引用同一原生 LNMP 制品。连接器拒绝不同站点共用同一个回环监听端口，包括已登记原生站点的 MySQL 端口。Nginx 的上游地址和探针由制品确定。

在连接器的 `gateway_profiles` 登记网关配置。对已手工配置且路由指向该站点的域名，设置 `"lifecycle": "adopt"`。运行 `site-delivery gateway-plan -gateway "$profile" -id "$operation"`，把计划导入「应用交付」并提交独立审批。接管校验旧路由与目标路由的上游一致。执行前，连接器核对制品、安装的配置、systemd 启动代次和站点就绪状态，并在同一个原生 LNMP 锁内提交路由更新。站点配置如已升级，先更新网关中的制品引用，再预检。

按[证书绑定](site-certificate-binding.md)或 [ACME 配置](site-certificate-acme.md)管理已纳管域名的 HTTPS。启用了 `nginx_reload` 的站点会在就绪响应中提供 Nginx 版本标记，网关通过 HTTPS 验证标记与已登记制品一致。

摘除域名入口时设置 `"lifecycle": "retire"` 和 `retire_domains`，将其他域名保留在 `sites`，再提交审批。该操作只控制 Caddy 域名入口，原生服务和数据仍由站点保留。需要恢复域名时，按当前活动版本生成新的路由计划。

在已准备 systemd、Nginx、PHP-FPM 和 MySQL 的专用测试环境中，设置 `CMP_TEST_NATIVE_LNMP_APPROVAL=1` 及 `CMP_TEST_DELIVERY_CADDY` 指向 Caddy 二进制，运行 `go test ./app/localruntime -run '^TestLiveNativeLNMPReleaseApproval$' -v`。用例会测试原生发布、旧版本拦截、接管、证书切换、原生升级后重做审批及仅摘除选定域名。

在隔离的 root Linux 环境，可用 `CMP_TEST_NATIVE_NGINX=/usr/sbin/nginx go test ./app/delivery -run '^TestLiveNativeNginxReloadDrainsAndRollsBack$' -count=1 -v` 验证 Nginx 平滑重载。用例向真实 Nginx 主进程发送 HUP，核对旧版本的流式请求完整结束、新连接读到新版，以及新版探测返回 503 后恢复前一版配置和校验清单。上面的完整 LNMP 演练用于核验 systemd、PHP-FPM、MySQL 和网关的联动。

在带 systemd 的专用 Linux 环境，以 root 运行 `CMP_TEST_NATIVE_LNMP_RUNTIME_FENCE=1 go test ./app/delivery -run '^TestLiveNativeLNMPDirectApprovalChangesAfterSystemdRestart$' -count=1 -v`，验证同一服务的启动代次可稳定复算，且重启会使直执行摘要失效。完整 LNMP 演练也会在写授权回调期间重启 MySQL，检查连接器重新读取现场状态后拒绝派发。
