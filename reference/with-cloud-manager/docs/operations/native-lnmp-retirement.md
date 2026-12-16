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

## 保护期后的自动回收

为专属目录启用到期回收时，在 `retirement.native_reclaim_directory` 填写该站点的根目录。根目录只包含当前发布的配置、网站文件和 MySQL 数据三个直接子目录。根目录及父级由 root 管理，路径不穿过符号链接，目录内不含独立挂载。共享或旧版本目录、安装制品、密码文件和快照仓库放在根目录之外。连接器在审批前绑定三个目录的身份，控制台显示回收范围。

在站点安装 [systemd service](../../deploy/site-delivery/systemd/plumego-native-lnmp-reclaim@.service) 和 [timer](../../deploy/site-delivery/systemd/plumego-native-lnmp-reclaim@.timer)。每个快照仓库设置一个实例。以 `primary` 实例为例，在 root 专用的 `/etc/plumego/native-lnmp-reclaim/primary.env` 填写 `PLUMEGO_NATIVE_LNMP_REPOSITORY=/srv/plumego/snapshots`，再启用 `plumego-native-lnmp-reclaim@primary.timer`。定时器每五分钟检查到期任务。 [systemd.timer 手册](https://freedesktop.org/software/systemd/man/latest/systemd.timer.html)

退役任务在停机后登记回收计划并记录当时的文件元数据。到了仓库实际记录的保护期限，执行器重新验证联合恢复点、三份快照、已摘除的域名及上游、停止的 systemd 单元和目录身份。文件在停机后发生变更、备份损坏、出现未识别的 Caddy 路由或待回收目录下出现挂载时会停止回收，错误进入定时任务日志。回收通过同级目录原子移动开始，随后移除经核对的三个单元和站点目录。中断后由下一轮检查继续。安装制品、凭据、仓库和恢复点独立保留。

```sh
site-delivery native-lnmp-reclaim-tick -repository "$repository"
site-delivery native-lnmp-reclaim-cancel -repository "$repository" -id "$point" -retirement-sha256 "$approved_retirement_sha"
```

手动检查同样执行符合条件的任务，并输出 `scheduled`、`reclaiming`、`reclaimed` 或 `cancelled` 回执。源目录回收后，连接器可以按同一审批摘要对账。移动站点目录前，站点管理员可用原审批摘要取消。需要继续回收时，应重新预检、审批并设置未来的保护日期。回收待执行或正在执行时，恢复点须继续保留。已回收或已取消且保护期结束后，可以按仓库策略另行退役恢复点。

### 在控制台核对回收状态

应用迁移 `0476_local_native_lnmp_reclaim_status` 后，升级中心 API、控制台、站点连接器和回收定时器。将定时器使用的仓库绝对路径加入连接器的 `native_lnmp_reclaim_repositories`，最多 8 个。连接器在 `watch` 模式按批读取退役审批对应的站点回执。中心核对审批摘要、恢复点摘要及已经批准的目录身份。采集路径只读取回执和保护记录。

在已完成的站点退役操作详情查看回收状态、最早回收时间和回执更新时间。首次成功采集前显示「等待站点回执」。到期后仍显示「已安排回收」时，可查看站点的回收定时器日志定位阻塞。取消后重新审批会归档旧回执，每次审批独立显示结果。终态在中心保留，迟到的采集结果不会让它退回待回收。

回收处于「已安排回收」时，项目管理员可从原退役详情选择「申请取消回收」，由另一位有审批权限的用户审核取消工单。站点连接器要同时启用 `operation_workers` 和 `operation_journal`。取消与定时回收共用仓库锁。若回收器已移动站点目录，取消工单会返回回收已经开始。若取消先完成，连接器持久化取消回执，原恢复点继续遵循已批准的保护期。回执丢失后，连接器使用只读对账补回取消结果。

设 `CMP_TEST_NATIVE_LNMP_RECLAIM=1` 复用站点退役夹具，演练到期执行、内容变更拦截、取消后重新审批、挂载拦截和移动后的断点恢复。

在隔离系统中，将 `TMPDIR` 指向 root 管理、systemd 单元可访问的测试目录，例如 `/var/lib/plumego-fixture`。设置 `CMP_TEST_NATIVE_LNMP_APPROVAL=1`、`CMP_TEST_NATIVE_LNMP_RETIREMENT=1` 和 `CMP_TEST_DELIVERY_CADDY`，运行 `go test ./app/localruntime -run '^TestLiveNativeLNMPReleaseApproval$' -v`。夹具同时生成真实 MySQL 联合恢复点，并使用 Caddy 验证摘流、中断、重审批及继续停机。
