# 本地 PostgreSQL 实例盘点

在「本地资源 → 连接器详情 → PostgreSQL 实例」查看已登记的本地实例。页面显示版本、主库或备库状态、非模板数据库数量、所有者、是否允许连接、当前连接数和连接上限。可按库名或所有者筛选已采集的记录。每份样本最多包含按库名排序的前 64 个非模板库，并显示实际总数和截断提示。当前连接数来自 PostgreSQL 的数据库统计，在采样时读取。 [数据库统计](https://www.postgresql.org/docs/18/monitoring-stats.html#MONITORING-PG-STAT-DATABASE-VIEW)

先升级云管 API 和控制台，再升级连接器。将以下字段合并至站点连接器的私有配置。

```json
{
  "postgres_instances": [
    {
      "name": "orders-primary",
      "psql": "/usr/bin/psql",
      "socket_directory": "/run/postgresql",
      "port": 5432,
      "system_identifier": "7654321098765432100"
    }
  ]
}
```

连接器最多登记四个实例，名称须各自唯一，默认端口为 5432。由站点管理员从可信实例读取 `SELECT system_identifier FROM pg_control_system()` 或同版本 `pg_controldata` 的系统标识，并用字符串登记。连接器通过本机 Unix 套接字连接 `postgres` 数据库。可使用同名的操作系统用户与 PostgreSQL 登录角色进行 peer 认证。为专用角色授予 `postgres` 数据库的连接权限和 `pg_catalog.pg_control_system()` 的执行权限。盘点使用固定的只读查询，无需超级用户权限。 [PostgreSQL 控制文件函数](https://www.postgresql.org/docs/18/functions-info.html) · [数据库目录](https://www.postgresql.org/docs/18/catalog-pg-database.html)

实例与登记的集群身份不符、连接失败或权限不足时，该实例显示为不可用。超出两分钟的采样显示过期。其他实例仍可正常上报。快照包含盘点所需的目录元数据，套接字路径、集群标识、凭据和原始查询错误留在站点。

隔离 PostgreSQL 18.4 主库和物理备库以普通登录角色验收。两端均盘点出 67 个非模板库，并返回有确定顺序的 64 条目录记录。测试核对库所有者、禁止连接标志、连接上限和主备识别，验证错误集群标识仅使对应源不可用。项目快照验收覆盖非绑定服务账号拒绝、跨项目拒绝、无效目录拒绝和采集失败后移除旧目录。Chrome 使用接口夹具验证三语窄屏、目录截断和按所有者筛选。

## 查询完整数据库目录

应用迁移 `0466_local_postgres_catalog_reads`，升级 API、控制台和运行 `watch` 的连接器。实例卡片出现「浏览完整目录」后，可输入库名或所有者的一部分并发起搜索。搜索留空会列出所有非模板库。每页最多 50 条，按库名排序。下一页从上一页结束位置继续，可查询快照中未包含的记录。

查询由绑定连接器通过本地套接字执行。结果保留两分钟，只有发起查询的项目成员可读取。页面过期、成员授权代次变更或重新登记实例后，须重新发起搜索。结果反映每次查询时的目录，期间新增、更名或删除数据库可能改变后续页面。

## 查看角色与数据库授权

应用迁移 `0467_local_postgres_access_catalog`。依次升级 API、控制台和运行 `watch` 的连接器。支持权限盘点的实例会在完整目录显示「角色」，数据库条目提供「授权」入口。查询沿用项目查看权限和两分钟结果有效期，下一页绑定原查询类型、目标数据库和发起人。

角色列表提供登录、超级用户、创建库、创建角色、复制、绕过行级安全策略和连接限制等属性。可以按角色名搜索。连接器查询 `pg_roles` 的指定字段。 [PostgreSQL 角色视图](https://www.postgresql.org/docs/18/view-pg-roles.html)

数据库授权列表展示库级 ACL 的被授权人、授权人、权限和转授权标志。包含 `PUBLIC` 和数据库没有单独配置 ACL 时生效的默认项。可按被授权人或授权人搜索。有效权限还受角色成员关系、连接策略和对象自身授权影响。查询同时校验数据库 OID 和库名，目标在请求后被改名或替换时需回到数据库目录重新定位。 [PostgreSQL ACL 函数](https://www.postgresql.org/docs/18/functions-info.html)

隔离 PostgreSQL 18.4 和实际站点连接器验证了角色过滤、默认 `PUBLIC` 项、显式 `CONNECT WITH GRANT OPTION`、授权人以及库名错配拒绝。项目 API 回归验证了旧连接器不能领取授权目录任务、分页凭据不能跨查询类型或数据库使用，以及撤回目录能力后拒绝读取旧结果。Chrome 使用接口夹具验证三语窄屏角色和授权视图。
