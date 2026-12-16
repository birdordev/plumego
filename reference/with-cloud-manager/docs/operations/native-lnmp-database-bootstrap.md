# 审批初始化原生 LNMP 数据库

先安装[固定版本的 LNMP 软件包](native-lnmp-packages.md)，准备站点配置、独立 MySQL 运行账号和权限受限的应用及管理员密码文件。目标数据库目录须尚不存在，其直接上级目录由 root 持有，且所在文件系统须支持原子的不覆盖目录重命名。

## 控制台审批

应用迁移 `0474_local_native_lnmp_database_preflights` 后更新 API、控制台、告警控制器和站点连接器。以下字段加入以 root 运行的站点连接器配置。每个连接器最多登记 16 份初始化配置。

```json
{
  "token_file": "/etc/plumego/connector.token",
  "native_lnmp_database_profiles": ["/etc/plumego/site-db-bootstrap.json"],
  "operation_workers": 1,
  "operation_journal": "/var/lib/plumego/operations"
}
```

在「本地资源 → 应用交付 → 初始化 LNMP 数据库」选择站点数据库、运行预检，然后提交独立审批。预检可查看数据库账号、主机与目标目录摘要，通过后须在三分钟内提交。两次授权分别保护暂存初始化和正式发布。目标已存在时拒绝预检，站点配置或运行环境改变时须重新预检。回执丢失可由连接器只读核对并结案。完成后继续[发布站点](application-delivery.md#从应用交付审批原生-lnmp-发布)。

## 站点 CLI

以 root 运行以下命令。生成计划后，审批人核对站点、数据库、应用账号、目标摘要和主机摘要，再将计划返回的 `sha256` 作为执行参数。执行与对账使用同一操作 ID。

```sh
site-delivery native-lnmp-db-plan -native-lnmp-bootstrap "$bootstrap_profile"
site-delivery native-lnmp-db-apply -native-lnmp-bootstrap "$bootstrap_profile" \
  -id "$operation_id" -manifest-sha256 "$approved_sha"
site-delivery native-lnmp-db-observe -native-lnmp-bootstrap "$bootstrap_profile" \
  -id "$operation_id" -manifest-sha256 "$approved_sha"
```

计划绑定主机、启动代次、目录父级身份、运行账号和两份 MySQL 二进制摘要，以及应用和管理员密码文件的设备号、inode 与状态变更时间。密码及密码文件路径留在本地，审批摘要不包含密码内容的散列。替换文件、原地写入或更改权限导致文件代次变化时，需要重新预检与审批。文件系统的时间精度会影响原地变更识别，建议用原子替换发布凭据。升级连接器后，旧版待执行审批也需重新生成。执行在目录锁内重新核对输入，在临时 MySQL 上验证两个账号，随后复核输入和执行期间的凭据变化。成功后将 root 持有的初始化回执和新数据目录一并发布。目标目录提前出现时会拒绝发布。

站点配置使用 `mysqld` 指定服务端制品，引导配置使用 `mysql_client` 指定客户端制品。临时 MySQL 实例仅使用本机套接字，禁用文件导入导出和本地文件加载。初始化不依赖发行版默认的 `/var/lib/mysql-files` 目录。此限制只用于临时实例。

执行器需要能在 `/run` 创建私有暂存目录。目录由 root 持有，服务组仅有穿越权限。初始化脚本只允许 MySQL 运行账号读取，两个客户端配置仅允许 root 读取。文件均独占创建，路径已存在时直接报错。正常返回和错误返回都清理暂存目录，清理错误一并返回。

进程退出或输出丢失时，通过 `native-lnmp-db-observe` 只读核对操作 ID、审批摘要、目录身份与 MySQL 实例 UUID。对账无需启动数据库。已发布的本地回执记录初始化时的文件代次，只读对账使用该代次重算原计划，仍要求当前密码文件有效且其余绑定一致。旧格式回执按旧计划校验。

可在隔离 Linux MySQL 环境中设置 `PLUMEGO_NATIVE_LNMP_BOOTSTRAP_TEST_PROFILE`，运行 `go test ./app/delivery -run '^TestLiveNativeLNMPDatabaseApproval$' -v`。用例执行实际初始化，覆盖首次和最终授权撤回、只读对账和回执身份检查。用例会替换应用密码文件、原地重写管理员密码文件、修改本地回执并最终改写测试回执的所有者，须使用可丢弃数据目录。

2026-12-16 在隔离的 MySQL Community Server 8.4.13 arm64 实例上通过。实际执行了两次授权、拒绝发布时清理暂存、批准发布、回执读回和拒绝覆盖已有目标。另运行了 CLI 的计划、批准执行、观察及原有直接初始化入口。[MySQL 数据目录初始化](https://dev.mysql.com/doc/refman/8.4/en/data-directory-initialization.html)

在独占的 Linux MySQL 测试主机设置 `PLUMEGO_LNMP_DATABASE_CONSOLE_PROFILE` 和独立的 `CLOUD_MANAGER_TEST_DATABASE_URL`，执行 `go test ./app/integration/api -run '^TestLiveNativeLNMPDatabaseConsole$' -v`。用例使用实际 API、连接器及 MySQL 执行独立审批、授权后漂移拦截、两次授权、初始化和回执丢失后的对账。

2026-12-16 在隔离的 MySQL 8.4 arm64 和 PostgreSQL 17 上通过。首次作业在授权期间更改配置后被拒绝，未发布数据目录。恢复配置并重新审批后，连接器分别取得暂存与发布授权。测试中继丢弃首次成功回执，后续只读结案的回执与独立读回的数据目录身份和实例摘要一致。

2026-12-17 在隔离 Ubuntu 24.04 arm64、MySQL 8.0.46 与 PostgreSQL 16 上复验。交付层拒绝文件替换和原地重写后的旧审批，兼容旧回执并拒绝代次篡改。API 测试在丢弃成功回执后通过 chmod 改变管理员密码文件代次，连接器只读对账成功，写入授权次数仍为两次。本项验证文件代次变化，不涉及修改数据库账号密码。
