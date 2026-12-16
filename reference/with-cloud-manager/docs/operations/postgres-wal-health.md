# 检查 PostgreSQL WAL 归档健康

以 PostgreSQL 服务操作系统账号在同一主机运行下列命令。填写实际的 `psql`、Unix 套接字目录和端口，使用与归档命令相同的私有配置。检查连接本机 `postgres` 数据库，账号需要读取 `pg_stat_archiver`、归档状态目录和控制文件元数据，并能读取本地归档目录。

```bash
site-delivery postgres-wal-health -postgres-wal-profile /var/lib/plumego/archive.json \
  -postgres-wal-psql /usr/bin/psql -postgres-wal-socket /run/postgresql \
  -postgres-wal-port 5432 -postgres-wal-max-backlog-age 5m
```

命令输出待归档文件数、最早排队时间、最近归档成功和失败时间。归档尚未启用显示 `disabled`，等待首份成功归档显示 `awaiting_archive`。最近失败未恢复显示 `failed`。有排队文件时按最早的等待时间区分 `backlog` 和 `lagging`。最近成功文件缺失或文件类型、大小、权限异常时显示 `archive_unverified`。最近成功归档位于绑定同一集群的仓库且队列为空时显示 `healthy`。连接、中途超时、集群身份和配置错误以退出失败报告。正常读取到任何状态均输出 JSON，自动化应该同时判断命令退出状态和 JSON 的 `state`。

检查只读核对最近成功归档的文件元数据。归档内容完整性、日志连续性和可恢复性仍以恢复预检与演练为准。积压阈值应根据备份间隔和实际 RPO 设置。 [PostgreSQL 归档状态函数](https://www.postgresql.org/docs/18/functions-admin.html) · [持续归档与失败语义](https://www.postgresql.org/docs/18/continuous-archiving.html)

在隔离的 macOS arm64 主机使用 PostgreSQL 18.4 和实际归档命令验证禁用、等待首份归档、积压、失败和恢复。测试移走最后一个归档文件并换为符号链接，两次都返回 `archive_unverified`。恢复原文件后，通过 CLI 读到 `healthy`。错误的集群标识会拒绝采集。复跑时将 `PLUMEGO_POSTGRES_TEST_BIN` 指向 PostgreSQL 的二进制目录，将 `PLUMEGO_TEST_SITE_DELIVERY` 指向构建好的站点命令，再在云管模块运行 `go test -race ./app/delivery -run '^TestLivePostgresWALHealth$' -count=1`。
