# 审批初始化原生 LNMP 数据库

先安装[固定版本的 LNMP 软件包](native-lnmp-packages.md)，准备站点配置、独立 MySQL 运行账号和权限受限的应用及管理员密码文件。目标数据库目录须尚不存在，其直接上级目录由 root 持有，且所在文件系统须支持原子的不覆盖目录重命名。

以 root 运行以下命令。生成计划后，审批人核对站点、数据库、应用账号、目标摘要和主机摘要，再将计划返回的 `sha256` 作为执行参数。执行与对账使用同一操作 ID。

```sh
site-delivery native-lnmp-db-plan -native-lnmp-bootstrap "$bootstrap_profile"
site-delivery native-lnmp-db-apply -native-lnmp-bootstrap "$bootstrap_profile" \
  -id "$operation_id" -manifest-sha256 "$approved_sha"
site-delivery native-lnmp-db-observe -native-lnmp-bootstrap "$bootstrap_profile" \
  -id "$operation_id" -manifest-sha256 "$approved_sha"
```

计划绑定主机、启动代次、目录父级身份、运行账号和两份 MySQL 二进制摘要。密码及密码文件路径留在本地。执行在目录锁内重新核对输入，在临时 MySQL 上验证两个账号，随后复核输入和执行期间的凭据变化。成功后将 root 持有的初始化回执和新数据目录一并发布。目标目录提前出现时会拒绝发布。

进程退出或输出丢失时，通过 `native-lnmp-db-observe` 只读核对操作 ID、审批摘要、目录身份与 MySQL 实例 UUID。对账无需启动数据库。确认完成后可[发布站点](application-delivery.md#从应用交付审批原生-lnmp-发布)。前台控制台目前负责装包和发布，初始化在站点 CLI 执行。

可在隔离 Linux MySQL 环境中设置 `PLUMEGO_NATIVE_LNMP_BOOTSTRAP_TEST_PROFILE`，运行 `go test ./app/delivery -run '^TestLiveNativeLNMPDatabaseApproval$' -v`。用例执行实际初始化，覆盖首次和最终授权撤回、只读对账和回执身份检查。用例最后会改写测试回执的所有者，须使用可丢弃数据目录。

2026-12-16 在隔离的 MySQL Community Server 8.4.13 arm64 实例上通过。实际执行了两次授权、拒绝发布时清理暂存、批准发布、回执读回和拒绝覆盖已有目标。另运行了 CLI 的计划、批准执行、观察及原有直接初始化入口。[MySQL 数据目录初始化](https://dev.mysql.com/doc/refman/8.4/en/data-directory-initialization.html)
