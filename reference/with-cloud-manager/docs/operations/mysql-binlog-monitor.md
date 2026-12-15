# MySQL 归档状态采集

启用站点的 [MySQL 自动归档](application-delivery.md#mysql-自动归档)后，可从项目的「本地资源 → 连接器详情」查看归档检查、追平时间和积压。先升级 API 和控制台，再更新连接器。原有快照可继续读取。

在连接器的私有配置中显式登记归档源。每个连接器最多登记 16 个源，名称与状态目录分别唯一。连接器的执行身份须具备读取私有归档配置和状态目录的权限。保留状态目录的所有者专用权限。

```json
{
  "mysql_binlog_archives": [
    {
      "name": "orders",
      "profile": "/etc/plumego/site-delivery/mysql-binlog/orders.json",
      "status_directory": "/var/lib/plumego/mysql-binlog-status/orders",
      "max_status_age_seconds": 300,
      "max_backlog_age_seconds": 300
    }
  ]
}
```

两个时限默认各为 300 秒，可显式设置为 1 至 86,400 秒。归档状态随连接器快照刷新。归档配置及状态文件不可读时，页面标明缺报或不可读。积压处于时限内、积压超限、归档失败与检查逾期分别显示。连接器停报时，页面提示采集数据已过期。上报只包含状态、检查与追平时间、积压起点、待归档日志数和时限。
