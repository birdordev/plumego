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

## 查看角色成员关系与有效权限

应用迁移 `0468_local_postgres_access_details`，依次升级 API、控制台和连接器。在完整目录打开「角色成员关系」可按角色、成员或授权人检索直接成员边。每条记录显示管理选项。PostgreSQL 16 及更新版本提供成员边的继承和切换角色选项。较早版本缺少的字段显示为「未报告」。 [PostgreSQL 角色成员目录](https://www.postgresql.org/docs/18/catalog-pg-auth-members.html)

打开库的「授权」，再切换到「有效权限」，可按角色搜索 PostgreSQL 为该库判断的 `CONNECT`、`CREATE`、`TEMPORARY` 和各项转授权能力。计算包含当前可继承的角色权限、`PUBLIC`、所有者和超级用户语义。界面单独显示角色能否登录。实际连接还受数据库状态、接入规则和凭据影响。 [PostgreSQL 权限检查函数](https://www.postgresql.org/docs/18/functions-info.html)

两个视图沿用现有目录读权限和租约。每页最多 50 条，分页凭据绑定查询类型、发起人、实例代次和数据库目标。旧连接器仍可处理其支持的目录任务。

隔离 PostgreSQL 18.4 与真实连接器验证了直接成员边选项、自动继承和仅允许切换角色的差异、`PUBLIC` 的连接和临时表权限、继承的转授权及库名错配拒绝。项目 API 验证了不同查询类型的分页凭据不能混用，旧版连接器不会领取新视图任务，能力撤回后旧结果不可读取。Chrome 使用接口夹具验证三语窄屏界面及旧版本缺失选项的显示。

## 审批创建组角色

在 PostgreSQL 16 或更新版本的主库上，可为已登记实例启用组角色创建。连接器使用单独的 PostgreSQL 登录角色通过本机 Unix 套接字连接。该角色须有 `CREATEROLE` 和盘点所需的只读权限。超级用户不发布创建计划。 `CREATEROLE` 允许连接器账号管理自己创建的角色，建议将该账号与业务账号分开。 [PostgreSQL 角色属性](https://www.postgresql.org/docs/18/role-attributes.html)

升级 API、控制台和连接器后，给实例添加 `"creatable_roles": ["app_readers"]`，并为连接器配置 `operation_workers` 和私有 `operation_journal`。最多可登记八个角色，每个角色须采用小写字母开头的字母、数字和下划线名称。实例只为登记且尚不存在的角色发布计划。

在实例卡片选择组角色并提交。申请人与审批人须为不同项目成员。执行前会复核快照、审批、实例身份和角色空位。角色创建为不可登录、不可自动继承的组角色，申请不附加成员或对象授权。PostgreSQL 会向创建者记录管理成员关系。 [PostgreSQL 角色创建](https://www.postgresql.org/docs/18/sql-createrole.html)

创建和回执标记在同一事务写入。回执丢失时，连接器根据该操作的标记及实际角色属性进行只读核对。现有同名角色保留。如果标记或属性被其他管理员改动，操作需要人工核对。 [PostgreSQL 角色注释](https://www.postgresql.org/docs/18/sql-comment.html)

在隔离 PostgreSQL 18.4 通过真实连接器验证了独立审批、不可登录和无管理属性、保留已有同名角色。另以数据库故障注入验证审批拒绝无写入、授权期间出现同名角色时保留该角色，以及凭相同操作证据只读恢复回执。

## 审批变更角色成员

在 PostgreSQL 16 或更新版本的主库上，由 DBA 在目标实例的 `postgres` 数据库准备专用回执表。将 `role_operator` 指定为站点连接器的数据库登录角色。执行账号还需要盘点权限，以及目标组角色授予该账号的直接 `ADMIN OPTION`。

```bash
psql -X --dbname postgres --set role_operator=site_connector \
  --file migrations/sql/site_postgres_membership_receipts.sql
```

为实例登记 `"role_memberships": [{"role":"app_readers","member":"app_user"}]`，最多八对，并启用 `operation_workers` 与 `operation_journal`。组角色须为不可登录且无管理属性的普通角色。连接器按快照显示可执行的授予或撤销计划。升级 API、控制台和连接器后再启用配置。

项目管理员提交计划，由另一位审批人批准。连接器在事务内重新核对组角色、成员、授权人的 OID 和当前成员边。授予固定为允许继承、禁用切换角色和转授资格。撤销指定原授权人并使用 `RESTRICT`。其他授权人发出的成员边保留。成功变更与回执同时提交，重传可以只读核对。若回执表或成员关系被外部修改，原操作可能需要人工核对。 [PostgreSQL 成员授权](https://www.postgresql.org/docs/18/sql-grant.html) · [撤销规则](https://www.postgresql.org/docs/18/sql-revoke.html)

创建角色和变更成员都要求 `fsync=on`。权限变更事务将 `synchronous_commit` 至少设为 `on`，保留已有的 `remote_apply`。成员回执必须使用写 WAL 的普通表。提交过程收到诊断或丢失命令结果时，连接器记录失败阶段并提交待核对回执，随后通过原操作的标记与实际权限状态进行只读核对。控制台可看到待核对状态，数据库诊断原文由站点的 PostgreSQL 日志策略控制。跨主备接管后的数据覆盖仍取决于站点的同步复制策略。 [PostgreSQL WAL 配置](https://www.postgresql.org/docs/18/runtime-config-wal.html)

## 审批变更数据库权限

在 PostgreSQL 16 或更新版本的主库上，由 DBA 在 `postgres` 数据库执行以下命令，建立库级 ACL 回执表。

```bash
psql -X --dbname postgres --set acl_operator=site_connector \
  --file migrations/sql/site_postgres_database_acl_receipts.sql
```

给独立的连接器登录角色授予目标库上相应权限的直接 `WITH GRANT OPTION`，例如 `GRANT CONNECT ON DATABASE orders TO site_connector WITH GRANT OPTION`。连接器账号须为非超级用户，与目标库所有者及被授权角色分离。被授权角色须为无管理属性的普通角色。保留实例只读盘点权限，启用 `operation_workers` 与 `operation_journal`。

在实例配置加入 `"database_acl": [{"database":"orders","role":"app_readers","privilege":"CONNECT"}]`。最多八组库、角色、权限组合，支持 `CONNECT`、`CREATE`、`TEMPORARY`。先升级 API 和控制台，再启用连接器配置。实例详情根据实际的直接授权展示授予或撤销计划。项目管理员提交后，由另一位审批人审批，审批详情显示数据库、权限、被授权角色及绑定的 OID。

连接器核对库、所有者、被授权人和授权人身份，在同一事务写入 ACL 与持久化回执。授予不附加转授选项，撤销使用 `RESTRICT`，仅处理连接器自己授出的该项权限。其他授权人、`PUBLIC` 或角色成员关系仍可能提供同一权限，可通过数据库目录的有效权限视图复核。带转授选项的已有边由 DBA 处理。批准后如需手工调整同一授权，先停止该连接器的权限写入并核对在途操作。 [PostgreSQL 授权规则](https://www.postgresql.org/docs/18/sql-grant.html) · [PostgreSQL 撤销规则](https://www.postgresql.org/docs/18/sql-revoke.html)

## 审批变更模式、表和序列权限

为需要管理对象权限的每个目标数据库执行同一份 `site_postgres_database_acl_receipts.sql`，通过 `--dbname` 选择该数据库。已在目标库安装回执表时直接沿用。授予连接器进入目标库的 `CONNECT` 权限。表和序列需要其所在模式的 `USAGE` 权限，另给连接器拟管理权限的直接 `WITH GRANT OPTION`。

将下列条目合并到实例的 `database_acl`，与库级授权共用八组配置额度。对象名称按实际大小写填写。

```json
[
  {"database":"orders","role":"app_readers","privilege":"USAGE","object_kind":"schema","schema":"sales"},
  {"database":"orders","role":"app_readers","privilege":"SELECT","object_kind":"table","schema":"sales","object":"orders"},
  {"database":"orders","role":"app_writers","privilege":"USAGE","object_kind":"sequence","schema":"sales","object":"orders_id_seq"}
]
```

模式支持 `USAGE` 和 `CREATE`。普通表和分区表支持 `SELECT`、`INSERT`、`UPDATE`、`DELETE`、`TRUNCATE`、`REFERENCES`、`TRIGGER`，PostgreSQL 17 起还支持 `MAINTAIN`。序列支持 `USAGE`、`SELECT` 和 `UPDATE`。每份计划只覆盖指定对象，使用序列的应用可分别申请表和序列权限。系统模式和连接器回执模式由 DBA 管理。 [PostgreSQL 对象权限](https://www.postgresql.org/docs/18/ddl-priv.html)

审批预览显示对象名称与 OID。执行器在目标库内核对所连数据库、模式、对象、所有者及授权角色后变更 ACL。对象被替换，或作用域与审批绑定不符时，需要重新获取计划。成功回执在目标库的对应表中写入，丢失的回执仍可只读核对。某个登记库连接失败时，其他库已成功读取的计划仍可展示。
