# 云管面板的隔离恢复

面板恢复点把云管 PostgreSQL 的逻辑备份与管理员显式选择的部署配置打成一个快照。现有快照仓库负责配额、保留和完整性校验，也可复用 S3、SFTP、WebDAV 的加密传输。面板数据库和配置可能含敏感信息，本地仓库及恢复暂存都要使用专用账号和私有目录。适用于离线恢复演练、部署迁移和逐份读回。数据库级故障接管与在途操作结算继续使用 PostgreSQL 时间点恢复及派发冻结流程。 [物理恢复和派发冻结](../acceptance/local-recovery.md#postgresql-时间点恢复演练)

## 取备份

创建权限为 `0600` 的 JSON 配置，并按实际部署填写绝对路径。

```json
{
  "panel": "cloud-manager-prod",
  "backup_id": "before-maintenance",
  "repository": "/srv/backup/panel",
  "postgres_bin": "/usr/lib/postgresql/18/bin",
  "service_file": "/srv/secrets/panel-backup-service.conf",
  "database": "cloud_manager",
  "settings": {
    "api-env": "/srv/cloud-manager/env/api.env",
    "worker-short-profiles": "/srv/cloud-manager/runtime/worker-short/profiles.json"
  }
}
```

连接文件使用 libpq 的 `[panel]` 节，显式指定主机、用户和 TLS 参数。需要密码文件时，在该节使用绝对路径的 `passfile`。连接文件只用于备份，命令不会把它自动写入制品。所选设置文件必须是私有常规文件，名称只允许小写字母、数字和连字符，最多 32 个，每个最多 1 MiB。可按需纳入自有证书材料或外部密钥引用。部署镜像和数据库全局角色需要分别保全，外部密钥仍由对应密钥系统管理。备份窗口内暂停配置发布，确保选取的配置与数据库版本配套。 [PostgreSQL 连接服务文件](https://www.postgresql.org/docs/18/libpq-pgservice.html) · [pg_dump](https://www.postgresql.org/docs/18/app-pgdump.html)

```sh
umask 077
site-delivery panel-backup -panel-backup-profile "$profile"
shasum -a 256 "$repository/before-maintenance/manifest.json"
```

备份先检查数据库含有面板操作账本及工作区结构，再生成 PostgreSQL 自定义格式的逻辑转储。恢复审批记录实际清单文件的 SHA-256。上传时 `backup_id` 指向该恢复点。

### 纳入独立受理归档库

如部署了独立的受理回执归档，在备份配置增加 `"admission_archive_database": "cloud_manager_receipts"`。在同一私有 libpq 连接文件添加 `[admission-archive]` 节，并将它指向实际归档库。归档库必须具备归档和确认表，并且与面板库分离。任一转储失败都不会发布新的恢复点。省略此项可继续按原方式备份面板。

两个数据库分别执行事务一致的逻辑转储，快照清单记录包含的数据库。需要共同切换截止点时，先停止新受理，确认已受理事件已归档，再取备份及独立核对证据。恢复时通过派发冻结与回执对账验证截止点。本地及站外保留策略分别为仅面板及包含指定归档库的恢复点计算最低保留数量。 [PostgreSQL 逻辑备份](https://www.postgresql.org/docs/18/app-pgdump.html) · [恢复栅栏与签名解冻](recovery-and-events.md)

## 定时备份与站外重试

为面板添加私有的计划文件。计划名称在同一仓库内应唯一，计划按配置时区每天生成一个快照编号。计划运行时可省略备份配置和传输配置中的 `backup_id`。

```json
{
  "name": "panel-nightly",
  "timezone": "Asia/Shanghai",
  "at": "02:30",
  "missed": "latest",
  "source": "cloud-manager-panel",
  "source_profile": "/srv/cloud-manager/panel-backup.json",
  "transfer_profile": "/srv/cloud-manager/panel-remote.json"
}
```

由部署主机的定时器每五分钟串行运行一次。省略 `transfer_profile` 时只备份到本地。配置传输时，使用与面板源相同的本地仓库。

```sh
site-delivery protection-tick -schedule "$panel_schedule"
```

远端认证或网络失败时，命令返回错误，并在结果中保留已创建的快照。同一计划日重试会核对原快照的面板名、面板与归档库名称及载荷摘要，再继续上传。同一计划日重试时会核对远端清单摘要和载荷是否存在，确认后复用回执，发现对象缺失则用原快照补齐。用 `snapshot-remote-verify` 可读回整个远端载荷并检验摘要。同一计划日新增归档库覆盖时，先用新的备份编号手动备份，或从下一计划日起使用新的配置。 [站外备份发现、校验和回收](remote-snapshot-catalog.md)

## 隔离恢复

先在无生产云凭据、无生产网络访问的演练主机准备一个私有父目录。将备份取回后按审核过的摘要创建新的暂存目录。

```sh
site-delivery panel-restore-stage -repository "$repository" \
  -id before-maintenance -manifest-sha256 "$reviewed_digest" \
  -destination "$recovery_dir/staged"
```

暂存命令核对清单和完整载荷，再原子发布 `panel.dump` 和 `settings/`。已有目标目录会被保留。怀疑备份来源不可信时，应先审阅其数据库对象和 SQL。 [pg_restore 的来源信任要求](https://www.postgresql.org/docs/18/app-pgrestore.html)

在同一隔离主机初始化全新的 PostgreSQL 数据目录，使用与备份兼容的版本。用独立的私有 Unix 套接字目录，设置 `listen_addresses = ''`、`unix_socket_permissions = 0700` 和 `max_locks_per_transaction = 384`，并令本地身份验证使用 peer。启动后，从该套接字创建空的演练数据库，将归档事务式导入。

```sh
pg_restore --host "$drill_socket" --username "$drill_owner" \
  --dbname cmp_restore_drill --no-password --single-transaction \
  --no-owner --no-privileges --no-tablespaces "$recovery_dir/staged/panel.dump"
```

从站外选择恢复点时，可在 `snapshot-remote-list` 的清单记录中查看 `admission_archive_database`。包含归档库的恢复点暂存后还会生成 `admission-archive.dump`。将它导入独立的空归档库，使用与上例相同的事务和权限选项，并显式指定归档库的私有套接字。用独立的归档连接运行 `cloud-manager admission-archive export SOURCE FROM THROUGH`，按原归档来源核对回执编号、正文摘要和确认时间。保持发布器暂停，直到归档与面板恢复点完成对账。 [pg_restore](https://www.postgresql.org/docs/18/app-pgrestore.html)

用新的隔离部署配置启动面板 API 并绑定环回地址。确保数据库连接指向演练套接字，配置中的外部凭据、服务地址和网关身份逐项重新绑定。校验 `/readyz`，再使用范围受限的演练身份读回已知资产和项目。记下恢复点时间、就绪时间和业务读回时间。恢复出的历史数据可包含已授权令牌、会话和待执行任务。启动任务 Worker、控制器或事件发布器前，须按照跨状态恢复流程完成派发冻结与回执对账。 [连接隔离](https://www.postgresql.org/docs/18/runtime-config-connection.html) · [恢复栅栏与签名解冻](recovery-and-events.md)

## 可复跑验收

在模块目录构建 `site-delivery`，将其绝对路径设到 `CLOUD_MANAGER_TEST_SITE_DELIVERY`，再执行：

```sh
CLOUD_MANAGER_TEST_PANEL_RESTORE=1 go test -race -count=1 -timeout 4m \
  ./app/integration/cloud -run '^TestAcceptancePanelSnapshot(Restore|WithAdmissionArchive)$' -v
```

演练使用两个独立 PostgreSQL 数据目录和套接字。覆盖真实 CLI 备份、错误摘要拒绝、目标目录保护、配置原样读回、事务式导入、恢复后面板就绪和带项目授权的资产读回。源库在快照后发生的修改仍只存在于源库。归档演练另外校验来源隔离、任一库备份失败时不发布半成品、独立归档库恢复及确认回执读回。

计划验收另外需要将 `CLOUD_MANAGER_TEST_PANEL_SCHEDULE_RCLONE` 设为 rclone 二进制绝对路径，再运行 `TestAcceptanceScheduledPanelSnapshotRestore`。演练通过有认证的 WebDAV 测试端点验证上传失败、重试、同日回执复用，以及从加密站外副本取回后恢复面板并读回资产。
