# 原生 LNMP 站点退役

在同一台 Linux 主机上准备已接管的 Caddy 域名、已激活的原生 LNMP 发布版本和该版本的[联合恢复点](native-lnmp-recovery.md)。保持应用写入暂停，直到退役完成或按现场流程恢复流量。站点连接器需要原生交付所用的 root 权限、受保护的 Caddy 管理套接字、操作日志目录和目标级操作 Worker。

先停止该站点三个 systemd 单元的开机自启，保持服务运行供预检核对。三个单元名分别以 `-nginx.service`、`-php.service` 和 `-mysql.service` 结尾。只有安装文件符合发布制品、无 drop-in、无待重载配置，且开机状态均为 `disabled` 的服务可进入退役。 [systemctl 手册](https://freedesktop.org/software/systemd/man/latest/systemctl.html)

新增网关配置版本，将 `lifecycle` 设为 `retire`。在 `retire_domains` 列出本站全部受管域名，在 `sites` 保留仍应服务的站点。在 `retirement` 中填写 `native_lnmp`、`repository`、`recovery_point`、`recovery_sha256` 和未来的 UTC `protect_until`。`native_lnmp` 和普通域名绑定一样，使用原生发布制品的 `site_profile`、`bundle` 和 `receipt_sha256`。连接器核对三个备份制品、主机身份、发布摘要、安装配置，以及 MySQL 数据目录中记录的 UUID。 [MySQL 实例 UUID](https://dev.mysql.com/doc/refman/8.0/en/replication-options.html)

将网关配置加入连接器的 `gateway_profiles`。网页操作需在 `retirement.console_recovery_points` 列出允许选择的恢复点。项目管理员进入「本地资源 → 连接器详情 → 应用交付 → 站点退役」，选择原生站点版本、恢复点及保护日期，提交预检计划并由另一位审批人审核。也可在站点生成计划后导入控制台审批。

```sh
site-delivery gateway-plan -gateway "$retirement_profile" -id "$operation"
```

连接器先持久化恢复点保护期，通过条件更新摘除 Caddy 路由并验证保留站点的 HTTPS 探针。随后依次核对和停止 Nginx、PHP-FPM 与 MySQL。每个停止动作前核对连接器租约、审批绑定的服务实例和实时路由。三项服务均停止且恢复点仍受保护时，退役操作才能成功。网站文件、配置、安装制品和数据库保留在原位。

中断后的原操作可只读对账。若仍有服务运行，在原租约过期后按控制台的「放弃」流程结束未确认操作，再为同一受保护的恢复点提交新的站点退役预检和独立审批。续做时用新的计划绑定当时仍在运行的实例。命令行导入模式需为续做登记新的网关版本。已经停止的服务如果在新审批后重新启动，连接器会拒绝继续写入。

在隔离系统中，将 `TMPDIR` 指向 root 管理、systemd 单元可访问的测试目录，例如 `/var/lib/plumego-fixture`。设置 `CMP_TEST_NATIVE_LNMP_APPROVAL=1`、`CMP_TEST_NATIVE_LNMP_RETIREMENT=1` 和 `CMP_TEST_DELIVERY_CADDY`，运行 `go test ./app/localruntime -run '^TestLiveNativeLNMPReleaseApproval$' -v`。夹具同时生成真实 MySQL 联合恢复点，并使用 Caddy 验证摘流、中断、重审批及继续停机。
