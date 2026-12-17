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

## 连接器快照

先升级云管 API 和控制台，再升级站点连接器。在连接器私有配置中登记源。每个连接器最多登记 16 个，名称和配置文件路径分别唯一。以下字段可和已有连接器配置并存。

```json
{
  "postgres_wal_archives": [
    {
      "name": "orders",
      "profile": "/var/lib/plumego/archive.json",
      "psql": "/usr/bin/psql",
      "socket_directory": "/run/postgresql",
      "port": 5432,
      "max_backlog_age_seconds": 300
    }
  ]
}
```

端口默认 5432。阈值默认 300 秒，可显式设置为 1 至 86,400 秒。连接器账号需要与命令行检查相同的本机连接和读取权限。归档源可以由专用连接器采集。检查会使用连接器快照的采样预算，部分源不可用时仍上报其他结果。

在「本地资源 → 连接器详情」查看归档状态、待归档文件数、队列最早时间以及最近成功和失败时间。超过两分钟的观测会标为过期。采集失败会保留该源并显示不可用。快照只包含源名称、归档状态、观测时间、计数和阈值。

## 项目告警与通知

应用迁移 `0465_local_postgres_wal_alerts` 后，项目告警控制器会检查已登记的 WAL 归档源。采集不可用、采样超过两分钟、归档停用或失败、积压超限和最近制品无法核验都会触发告警。等待首份归档和未超限的积压继续显示在连接器详情。

持续异常按连接器和归档源合并。连接器离线期间保留活动告警。收到更新的健康采样并确认归档已追平后，告警以恢复结案。已恢复前的旧采样重传时不会重开告警。撤销连接器或从新鲜快照中移除源时，以「监控结束」结案。

在通知接收组中选择「PostgreSQL WAL 归档异常」即可接收打开和结案通知。项目告警详情可进入对应连接器。诊断时间线记录告警的打开、确认和结案。

从归档源名称旁的「归档诊断时间线」查看状态变化、迟到样本、告警触发原因及恢复记录。升级顺序和筛选参数见[站点诊断时间线](diagnostic-timeline.md)。
