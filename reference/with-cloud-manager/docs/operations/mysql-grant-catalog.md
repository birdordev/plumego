# 本地 MySQL 直接库级授权清单

应用迁移 `0470_local_mysql_grant_catalog`，更新中央 API、控制台和站点连接器。在已有 [MySQL 实例配置](mysql-inventory.md) 中，额外登记需要查看授权的库，最多 16 个。配置单独的 MySQL 客户端选项文件，权限为 `0600` 或 `0400`。盘点账号仍负责确认目标库在自己的可见范围内，读取授权的账号留在站点。

```json
{
  "grant_defaults_file": "/etc/cloud-manager/private/mysql-grants.cnf",
  "grant_databases": ["application", "report_data"]
}
```

为授权读取账号授予 `mysql.db` 的所需列权限。可以交由站点管理员通过可信本地客户端执行以下示例，账号名按实际部署填写。 [MySQL 授权表](https://dev.mysql.com/doc/refman/8.4/en/grant-tables.html)

```sql
GRANT SELECT (
  Host, Db, User, Select_priv, Insert_priv, Update_priv, Delete_priv, Create_priv,
  Drop_priv, Grant_priv, References_priv, Index_priv, Alter_priv,
  Create_tmp_table_priv, Lock_tables_priv, Create_view_priv, Show_view_priv,
  Create_routine_priv, Alter_routine_priv, Execute_priv, Event_priv, Trigger_priv
) ON mysql.db TO 'cloud_manager_grants'@'localhost';
```

项目成员可以在实例的完整数据库目录中打开已登记库的授权清单，按账号或主机筛选。每页最多 50 项，续页绑定原实例、库名、筛选条件和查询人。中央只保存短期查询结果，请求会在两分钟后过期。

清单展示直接、精确匹配到该库名的账号、主机、库级权限和转授权选项。它按服务器的 `partial_revokes` 设置解释库名中的下划线。全局、表级、列级、通配库名和角色继承权限需要通过对应的授权来源另外核对。MySQL 连接配置、账号密码和密码散列留在站点。 [MySQL GRANT 语义](https://dev.mysql.com/doc/refman/8.4/en/grant.html)

## 审批授予与撤销

在实例配置中添加独立的 `acl_defaults_file`，并在 `acl_targets` 中登记最多 8 个允许变更的库、已有账号、账号主机和单项权限。连接器需要启用 `operation_workers` 和私有操作日志 `operation_journal`。支持的直接库级权限为 `SELECT`、`INSERT`、`UPDATE`、`DELETE`。例如，以下配置允许管理现有账号 `app_reader`@`localhost` 对 `report_data` 的读取权限。

```json
{
  "acl_defaults_file": "/etc/cloud-manager/private/mysql-acl-writer.cnf",
  "acl_targets": [
    { "database": "report_data", "user": "app_reader", "host": "localhost", "privilege": "SELECT" }
  ]
}
```

为变更账号授予所需库级权限及对应库的 `GRANT OPTION`、上文列出的 `mysql.db` 授权列，以及 `mysql.user` 的 `User` 和 `Host` 两列。以站点实际账号执行精确授权，含下划线的库名要在 `GRANT` 中转义。直接库级操作在 `partial_revokes` 关闭时才生成变更计划，避免把直接库级撤销应用成全局权限的数据库例外。针对已有库级转授权选项的账号，连接器不生成写入计划。 [MySQL GRANT 语义](https://dev.mysql.com/doc/refman/8.4/en/grant.html)

在实例卡片选取变更并核对库名、账号和权限，提交后由另一位有审批权限的成员审核。连接器在写入前复核实例身份及直接授权基线。执行使用 MySQL 原生 `GRANT` 或 `REVOKE`。回执丢失后只读取当前直接授权，与预期状态匹配时确认权限状态。直接授权状态无法证明哪个外部会话执行了变更，因此请通过同一审批链处理纳管权限，避免其他管理员同时修改同一账号的库级授权。回执也不代表既有客户端会话已刷新权限。 [MySQL 权限生效时机](https://dev.mysql.com/doc/refman/8.4/en/privilege-changes.html)

## 分析角色来源

应用迁移 `0471_local_mysql_role_catalog` 并更新 API、控制台和站点连接器。使用同一个授权读取账号，在实例配置的 `role_accounts` 中登记最多 16 个已存在的账号，采用 `用户@主机` 格式并使用小写账号名及主机名。例如，`"role_accounts": ["app_reader@localhost"]`。角色视图使用已有的 `grant_databases` 限定数据库范围。

为现有授权读取账号增加以下列的读取权限。

```sql
GRANT SELECT (Host, User) ON mysql.user TO 'cloud_manager_grants'@'localhost';
GRANT SELECT (FROM_HOST, FROM_USER, TO_HOST, TO_USER) ON mysql.role_edges TO 'cloud_manager_grants'@'localhost';
GRANT SELECT (HOST, USER, DEFAULT_ROLE_HOST, DEFAULT_ROLE_USER) ON mysql.default_roles TO 'cloud_manager_grants'@'localhost';
```

在完整数据库目录打开目标库的授权清单，再选择「分析角色授权」。结果展示账号自己的精确库级权限，以及显式授予、强制角色和经这些角色继承可达的角色。若同一角色通过多条路径可达，其中任一路径在登录时启用即可将该角色标为启用。开启服务器的 `activate_all_roles_on_login` 时，所有可达角色都标为登录时启用。角色列表每页最多 50 项，续页仍绑定原账号和数据库。 [MySQL 角色与启用规则](https://dev.mysql.com/doc/refman/8.4/en/roles.html)

此视图分析的是精确库级授权和当前服务器登录策略。强制角色及其继承关系会标明来源。查询期间若服务器改动强制角色配置，请重试。全局授权可按下节启用。对象级权限、通配库名规则和现有会话的 `SET ROLE` 状态需按各自来源核对。 [MySQL 可用角色视图](https://dev.mysql.com/doc/refman/8.4/en/information-schema-applicable-roles-table.html)

## 追溯全局授权

如需同时查看账号和角色的全局静态库级授权，由站点数据库管理员在目标 MySQL 执行[全局授权视图安装 SQL](../../migrations/sql/mysql_global_grant_projection.sql)。它创建锁定的视图定义者 `plumego_grant_projection`@`localhost`，视图只投影账号身份、可作用于数据库的静态权限、转授权选项和权限限制。站点脚本和中央 PostgreSQL 迁移分开运行。 [MySQL 视图权限](https://dev.mysql.com/doc/refman/8.4/en/create-view.html)

在已有授权读取账号上执行以下示例授权，再为该实例配置 `"global_grant_catalog": true` 并重启站点连接器。

```sql
GRANT SELECT ON plumego_privilege_inventory.global_sources TO 'cloud_manager_grants'@'localhost';
```

角色分析将精确库级授权、全局授权以及全局权限在当前库的部分撤销分别显示。页面展示各授权来源，最终权限由 MySQL 按会话启用的角色、限制合并规则及对象授权共同决定。动态管理权限和表、列、例程级权限需在对应来源核查。 [MySQL 部分撤销的合并规则](https://dev.mysql.com/doc/refman/8.4/en/partial-revokes.html)

## 查询表、列和例程授权

应用迁移 `0472_local_mysql_object_grant_catalog`，更新 API、控制台和站点连接器。在 MySQL 实例配置中启用 `"object_grant_catalog": true`，复用已有的 `grant_databases`、`role_accounts` 和授权读取账号。为该账号补充以下元数据列的权限。 [MySQL 对象授权表](https://dev.mysql.com/doc/refman/8.4/en/grant-tables.html)

```sql
GRANT SELECT (Host, Db, User, Table_name, Table_priv)
  ON mysql.tables_priv TO 'cloud_manager_grants'@'localhost';
GRANT SELECT (Host, Db, User, Table_name, Column_name, Column_priv)
  ON mysql.columns_priv TO 'cloud_manager_grants'@'localhost';
GRANT SELECT (Host, Db, User, Routine_name, Routine_type, Proc_priv)
  ON mysql.procs_priv TO 'cloud_manager_grants'@'localhost';
```

从数据库的角色分析面板选定已登记的账号，再打开「对象授权」。清单每页最多 50 条，展示对象、授权账号或角色、具体权限及转授权选项。可以区分账号的直接授权、登录时启用的角色、可手动启用的角色和经过强制角色继承的来源。续页绑定原数据库、账号和查询人。

库级授权和全局授权仍从各自的视图查看。对象清单展示直接落在表、列、函数或存储过程上的授权来源，实际会话的权限由 MySQL 结合会话角色及其他授权层级确定。

## 审批变更对象授权

可在同一实例的 `acl_targets` 中登记表、列、函数和存储过程，有对象的条目使用 `object_kind`、`object`，列级条目另外填写 `column`。库级条目仍使用原有字段。两类条目合计最多 8 个，每个条目管理一个账号和一项权限。

```json
{
  "acl_targets": [
    { "database": "report_data", "user": "app_reader", "host": "localhost", "privilege": "SELECT", "object_kind": "table", "object": "daily_report" },
    { "database": "report_data", "user": "app_reader", "host": "localhost", "privilege": "SELECT", "object_kind": "column", "object": "daily_report", "column": "published_at" },
    { "database": "report_data", "user": "app_reader", "host": "localhost", "privilege": "EXECUTE", "object_kind": "procedure", "object": "refresh_report" }
  ]
}
```

变更账号需要对应对象的目标权限和转授权能力，以及上节所列的对象授权元数据列读取权限。仅配置对象条目时，按所用对象类型授予所需元数据列。例程支持 `EXECUTE` 和 `ALTER ROUTINE`，列支持 `SELECT`、`INSERT`、`UPDATE` 和 `REFERENCES`。审批计划展示库、对象、列和账号。连接器使用对象所在层级的 `GRANT` 或 `REVOKE` 并对账该层级的直接权限。 [MySQL 授权层级和语法](https://dev.mysql.com/doc/refman/8.4/en/grant.html)

库级、全局和角色路径上的授权仍需分别核对。例如，撤销列上的直接授权后，账号仍可能经表级授权读取该列。对象已有转授权选项时，连接器保留现场状态并暂停生成该对象的变更计划。
