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
