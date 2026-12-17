# 原生 LNMP 联合恢复点

在站点 Linux 主机上以 root 运行 `site-delivery`。准备已激活的原生 LNMP 发布制品、私有快照仓库，以及同一发行版的 MySQL 8 客户端和 `mysqldump`。恢复点包含发布配置、网站文件和站点数据库转储。配置制品保留原始发布回执、各服务的配置和 systemd 单元，保存外部依赖和凭据文件的引用。

采集前进入维护窗口，暂停对网站文件和数据库的写入，并按站点的 MySQL 运维流程开启 `super_read_only`。网站内容目录须由 root 持有，采集期间暂停文件编辑和发布。采集进程核验实际运行的发布版本、MySQL UUID、数据目录、只读状态和 InnoDB 表，拒绝参与复制的实例。采集结束后，依照维护前记录的状态恢复服务。 [MySQL 的只读和复制行为](https://dev.mysql.com/doc/refman/8.0/en/server-system-variables.html)

私有配置包含 `id`、`repository`、`release`、`mysql_client`、`mysqldump` 和 `admin_password_file`。其中 `release` 使用原生发布的 `site_profile`、`bundle` 和 `receipt_sha256`，两个客户端对象各指定绝对 `path` 和 `sha256`。MySQL 管理员密码由 `/run` 下的私有临时选项文件提供。采集进程使用独立的登录配置路径。 [MySQL 客户端选项文件](https://dev.mysql.com/doc/refman/8.0/en/option-files.html)

```sh
site-delivery native-lnmp-recovery-record -site-recovery-profile "$backup_profile"
site-delivery site-recovery-point-verify -repository "$repo" -id "$point" -manifest-sha256 "$point_sha"
site-delivery native-lnmp-recovery-stage -repository "$repo" -id "$point" -manifest-sha256 "$point_sha" -destination "$scratch"
```

记录返回恢复点摘要、采集窗口和三份制品的摘要。采集期间会持有快照仓库锁和本站主机的原生 LNMP 发布锁。使用同一标识和发布配置重试会核验并返回原回执。保留策略保护活动恢复点中的三份制品，显式退役该恢复点后再按仓库策略回收。

暂存结果包括 `configuration.json`、`website/`、`database.sql` 和 `recovery-receipt.json`。暂存会核对原发布回执、配置文件和各制品的摘要，校验成功后一次性发布到新目录。迁移到其他主机时，需要依照配置重新准备二进制、专用 PHP INI、运行账号、凭据和目标路径。在单独的 MySQL 实例导入转储并验证业务数据。SQL 转储采用 InnoDB 事务快照，包含表、视图、存储程序和事件。启用业务事件和恢复流量由现场控制。 [mysqldump 选项](https://dev.mysql.com/doc/refman/8.0/en/mysqldump.html)

在专用 Linux systemd 测试环境中，将 `CMP_TEST_NATIVE_LNMP_APPROVAL=1`、`CMP_TEST_NATIVE_LNMP_RECOVERY=1` 传给 `go test ./app/localruntime -run '^TestLiveNativeLNMPReleaseApproval$' -v`。可用 `CMP_TEST_NATIVE_LNMP_RECOVERY_CLI` 指定构建后的 `site-delivery`，运行真实 CLI 的记录和暂存路径。

## 网站全量校验与回执升级

先更新 API 和控制台，再升级站点连接器。第 2 版联合恢复回执包含 `tree_sha256`。解包时按源归档中的相对路径、类型、文件长度和内容计算网站摘要，包含空目录。导入 MySQL 后，封存过程中重算网站摘要。出现增删文件、重命名、类型或内容变化时，演练在网站校验阶段失败，不发布目标目录和成功报告。授权、备份保护和目标隔离规则保持不变。

只读对账会复核整份封存结果和新版网站摘要。第 1 版回执沿用原有的整份封存校验，无法事后证明封存之前网站与归档一致。

2026-12-17 在一次性 Ubuntu 24.04 ARM64 虚拟机使用 MySQL 8.0.46 执行 `TestLiveNativeLNMPRecoveryDrill`。同长度的非样本 CSS 文件替换被拦截，正常恢复、错误摘要拒绝、旧回执读回及归档后对账通过。将本次回执交给 `TestAcceptanceNativeLNMPRecoveryEvidence`，验证审批、回执存储和恢复台账。另用 `TestLiveRestoredLNMP` 验证 Nginx、PHP-FPM 和 MySQL 的业务读回与维护页回退。在同一虚拟机运行 `TestNativeDrill`，首次回执返回 503 后重启连接器。达标组和超限组均保留原始测量值，网站新增文件会阻止核对，移除后读回原报告。以上数据仅来自隔离演练。

## 审批式隔离恢复

在 Linux 上为恢复连接器配置专用非特权账号，并向该账号交付经校验的私有快照仓库或仓库副本。使用独立的 `site_recovery_drills` 配置和目标级 `operation_workers`。原生恢复从以 root 采集的联合恢复点读取制品，恢复进程以专用账号启动 MySQL。恢复点配置中的源主机、服务和凭据路径按原样归档。

演练配置沿用站点联合恢复的 `name`、`version`、`repository`、`point_id`、`point_sha256`、`destination`、`failure_at`、`max_rpo_ms`、`max_rto_ms`、`file_sample`、`file_sha256` 和 `database_sample`。原生模式填写 `native_mysql.mysqld` 与 `native_mysql.mysql`，分别指定绝对 `path` 和 `sha256`，省略 Compose 专用的 `database_profile`。恢复服务器的二进制摘要须与原生恢复点一致。MySQL 样本通过预先指定的表、整数键和列读取，SHA-256 以列的 MySQL 二进制表示计算。目标目录需由恢复账号新建，目标和暂存路径需适合 Unix socket 的路径长度限制。

```sh
site-delivery site-recovery-drill-plan -site-recovery-profile "$drill_profile" -id "$operation" > restore-plan.json
site-delivery site-recovery-drill-report -site-recovery-profile "$drill_profile" -id "$operation" -manifest-sha256 "$approved_plan_sha"
```

在同一连接器的「应用交付」导入计划。预览显示「原生 LNMP · 隔离 MySQL」。具备权限的另一位项目成员批准后，执行器校验恢复点和三份制品，在私有目录启动仅监听 Unix socket 的 MySQL，关闭数据库事件调度和本地文件加载，导入转储并核验网站样本和数据库样本。 [MySQL 客户端选项](https://dev.mysql.com/doc/refman/8.4/en/mysql-command-options.html)

数据库正常退出后，执行器核验并同步恢复目录，将离线数据、归档配置、启动配置和回执一并发布。回执记录从恢复点采集窗口开始到故障时间的 RPO，以及从故障时间到完整性校验完成的 RTO。原生恢复必须提交实测回执才能结案。超出目标的实测结果仍会保留，控制台标明未达目标。补发回执只读核对恢复目录的完整摘要。用于接管业务时，先将恢复产物复制到另一个目录，再配置正式凭据、部署 Nginx／PHP 并恢复流量。演练用 MySQL 在私有 socket 内使用临时实例的管理员身份保留转储中的对象定义。

`CMP_TEST_NATIVE_RECOVERY_DRILL=1 go test ./app/delivery -run '^TestLiveNativeLNMPRecoveryDrill$' -v` 在具备固定 MySQL 8 二进制的隔离 Linux 非特权环境中演练。将 `TMPDIR` 指向由演练账号独占的短路径，例如 `/var/lib/lnd`，使恢复目标和暂存目录中的 Unix socket 路径均能满足长度限制。MySQL 受 AppArmor 约束时，为该目录配置局部规则。启用 `CMP_TEST_NATIVE_RECOVERY_DRILL_CONSOLE=1` 同时覆盖控制台预检的恢复点保护期及源制品回收后的结果读回。可将 `CMP_TEST_NATIVE_RECOVERY_DRILL_PROOF` 指向临时证据文件，再以该文件运行 `TestAcceptanceNativeLNMPRecoveryEvidence`，验证真实计划、独立审批和现场回执的数据库接入。

## 从控制台审批到连接器重启对账

在独立 Linux 测试机上使用非特权账号。准备 MySQL 8 的 `/usr/sbin/mysqld`、`/usr/bin/mysql`、`/usr/bin/mysqldump`，为 `TMPDIR` 提供账号独占、允许执行且权限为 0700 的短路径（例如 `/d`）。将 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向可独立迁移的临时 PostgreSQL 测试库。在云管模块目录执行以下脚本。

```sh
set -eu
: "${TMPDIR:?}" "${CLOUD_MANAGER_TEST_DATABASE_URL:?}"
export TMPDIR CLOUD_MANAGER_TEST_DATABASE_URL
work=$(mktemp -d "$TMPDIR/native.XXXXXX")
trap 'rm -f "$work/delivery.test" && rmdir "$work"' EXIT
go test -c -o "$work/delivery.test" ./app/delivery
CMP_TEST_NATIVE_DELIVERY_BINARY="$work/delivery.test" go test ./app/integration/api -run '^TestNativeDrill$' -count=1 -timeout=6m -v
```

每个场景独立生成源库转储和恢复点。连接器从预检、独立审批到目标恢复均通过测试控制台 API 协调。首次提交回执时注入 HTTP 503，停止连接器，确认中心仍在等待回执，再撤销本地恢复登记并模拟租约到期。重启后核对封存结果、写授权次数、台账筛选与项目告警。第二组把 RPO 预算设为零以触发超限。测试不切换生产流量，也不要求上线 Nginx 和 PHP。

## 隔离副本接管与 HTTP 回退演练

在一次性 Ubuntu 24.04 虚拟机上安装 MySQL 8.0 服务端、客户端和 mysqldump、Nginx、PHP-FPM 8.3、PHP MySQL 扩展。准备专用非特权账号 `drill`。测试控制进程需要 root 写入受保护配置并切换进程身份。仅在专用测试机上用可信源码构建，使用 root 持有且允许 `drill` 遍历的目录存放二进制。以下命令从云管模块目录执行。

```sh
set -eu
work=$(mktemp -d /tmp/lnmp-test.XXXXXX)
trap 'rm -f "$work/delivery.test" && rmdir "$work"' EXIT
chmod 0711 "$work"
go test -c -o "$work/delivery.test" ./app/delivery
chmod 0755 "$work/delivery.test"
CMP_TEST_LNMP_WEB=1 "$work/delivery.test" -test.run '^TestLiveRestoredLNMP$' -test.timeout=4m -test.v
```

1. 非特权子进程生成含 PHP 探针、网页和 MySQL 二进制样本的恢复点，恢复并封存。只把网站和离线数据库复制到新的运行目录。
2. MySQL 仅监听私有 Unix 套接字，运行副本开启只读模式。PHP 以仅能查询样本表的数据库账号读回数据。Nginx 在回环地址随机端口提供服务。运行时路径由测试临时目录替代。
3. 先提供维护页，再切换到网页样本错误的版本。验证候选版本的响应头、503 状态和样本错误正文，等待自动回退后复查维护页。
4. 切换到正确副本，同一请求须读回原网页内容和数据库中的二进制样本。重复确认不能再次发送重载信号。
5. PHP 通过 `DB_PASSWORD_FILE` 加载随机生成的独立应用口令。临时 MySQL 在新旧口令并存期间验证旧文件仍有效，模拟错误文件引起的 HTTP 503，再原子切回旧文件。切换到新文件并验证读回后撤销旧口令。重新放入旧文件须得到 503，恢复新文件须重新读回正确内容。每一步使用新的 HTTP 请求，最后复核封存目录与报告。

口令只用于这次演练。管理员选项文件由 root 持有，测试通过标准输入提交口令变更，应用账号仅获样本表查询权限。仅在管理账号变更时暂时解除副本的超级只读状态，业务探测前恢复并核验该状态。

该用例通过进程信号执行 Nginx 重载，使用本地授权回调。控制台独立审批、systemd 服务托管、生产凭据轮换和外部流量切换须分别验证。配置仅适用于隔离演练，不可用作生产站点配置。
