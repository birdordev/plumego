# 本地 MySQL 实例盘点

本地连接器可盘点 MySQL 8.0 和 8.4。控制台在对应连接器的快照中展示实例版本、读写状态、采集时间，以及采集账号可见的业务数据库、默认字符集和排序规则。当前每个连接器最多配置 4 个实例，每个实例上报可见数据库总数和按名称字节序排列的前 64 项。系统 schema 从目录中排除。目录的覆盖范围取决于 MySQL 对采集账号授予的权限。 [MySQL SCHEMATA 视图](https://dev.mysql.com/doc/refman/8.4/en/information-schema-schemata-table.html)

在已核实身份的本机 MySQL 上查询 `SELECT @@GLOBAL.server_uuid;`。为连接器建立独立的本地账号，只授予需要纳管的数据库上的最小读取权限。用连接器运行用户可读的私有 MySQL 客户端配置文件提供 `[client]` 下的账号和认证信息。该文件最大 8 KiB，使用 `0600` 或 `0400` 权限，所在目录由部署管理员控制。使用受信任的 MySQL 客户端绝对路径和真实套接字路径。 [MySQL 选项文件](https://dev.mysql.com/doc/refman/8.4/en/option-files.html)

先部署包含 `mysql-instance` 资源类型的中央 API 和控制台。在已有 [连接器配置](../inventory/local-connectors.md#在本地持续采集) 中增加以下字段并重启采集进程。用现场查到的 UUID 替换示例值。

```json
{
  "mysql_instances": [
    {
      "name": "site-primary",
      "mysql": "/usr/bin/mysql",
      "socket": "/var/run/mysqld/mysqld.sock",
      "defaults_file": "/etc/cloud-manager/private/mysql-inventory.cnf",
      "server_uuid": "11111111-2222-3333-4444-555555555555"
    }
  ]
}
```

客户端固定使用 Unix socket。本轮连接失败、超时或实例身份失配时，资源上报为不可用，采集进程记录简洁错误。同一快照仍可包含其余采集结果。认证信息、选项文件路径、套接字路径和 UUID 保留在站点。更换实例后先核验新身份，再更新连接器配置。 [MySQL 实例身份变量](https://dev.mysql.com/doc/refman/8.4/en/replication-options.html#sysvar_server_uuid)

## 浏览完整目录

应用迁移 `0469_local_mysql_catalog` 后，更新 API、控制台和站点连接器。连接器发布新快照后，在 MySQL 实例卡片打开「浏览完整 MySQL 目录」。可输入数据库名的一部分，按字面值忽略大小写查找。清空筛选并提交可浏览全部可见库，每页最多 50 条。续页使用原搜索条件，按数据库名的字节序继续读取；各页读取的是当时可见的数据。

目录查询由站点连接器主动领取，中央 API 无需连接 MySQL。请求只对发起人可见，页面在两分钟后过期。连接器撤销或实例绑定变更后，从新快照重新查询。实例身份与采集账号的权限在站点侧决定目录覆盖范围。

## 申请创建数据库

在实例配置中设置独立的 `writer_defaults_file`，并在 `create_databases` 中登记最多 8 个允许创建的库及其 `utf8mb4` 排序规则。同时配置连接器的 `operation_workers` 和私有 `operation_journal`。库名使用小写字母、数字和下划线并以字母开头。写账号仅授予精确库级的 `CREATE`，允许建立库及其回执表。库级授权是否将下划线视作通配符取决于服务器设置，部署时应验证授权只覆盖预定名称。采集账号仍通过自己的配置文件查询实例目录。 [MySQL GRANT 语句](https://dev.mysql.com/doc/refman/8.4/en/grant.html)

实例配置中的新增字段如下。

```json
{
  "writer_defaults_file": "/etc/cloud-manager/private/mysql-writer.cnf",
  "create_databases": [
    { "name": "application", "collation": "utf8mb4_0900_ai_ci" }
  ]
}
```

连接器对可写实例检查目标库不存在、排序规则可用且 InnoDB 提交时刷盘已启用。控制台管理者从快照选取库名并提交，另一位有审批权限的成员审核。执行时在同一个 MySQL 会话内再次核验实例标识、目标缺失及写入条件。成功回执读取实际字符集、排序规则和 InnoDB 回执表 `_plumego_schema_receipt` 上的操作标记。请保留该表供回执核验。

建库和写入回执标记分别由两条 DDL 完成。如果建库后在标记提交前中断，审批单保留为待核验。已有同名库且缺少匹配标记时也保留待核验状态。连接器的后续核验只读现场，由站点管理员根据实际状态处理这类结果。 [MySQL 原子 DDL](https://dev.mysql.com/doc/refman/8.4/en/atomic-ddl.html)

按库盘点现有账号授权时，可启用[直接库级授权清单](mysql-grant-catalog.md)。
