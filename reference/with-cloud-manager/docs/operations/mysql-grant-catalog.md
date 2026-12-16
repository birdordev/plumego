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
