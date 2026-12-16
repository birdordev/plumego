# 控制台审批安装原生 LNMP 软件包

应用迁移 `0473_local_native_lnmp_package_preflights`，升级云管 API、控制台、告警控制器和站点连接器。在 Ubuntu 24.04 主机准备[固定版本和服务维护策略](application-delivery.md#原生-lnmp-交付制品)，为以 root 运行的连接器增加以下配置。每台主机登记一份装包配置，站点保留 APT 源、凭据和配置文件。

```json
{
  "token_file": "/etc/plumego/connector.token",
  "native_lnmp_package_profile": "/etc/plumego/lnmp-packages.json",
  "operation_workers": 1,
  "operation_journal": "/var/lib/plumego/operations"
}
```

进入「本地资源 → 应用交付 → 安装 LNMP 软件包」，选择站点主机并检查包变更。预览列出目标主机、固定版本和 APT 模拟的安装及配置操作。准备完成后三分钟内提交，由另一位审批人批准。包配置、主机身份、启动代次、服务策略或待执行的包变更发生变化时，需要重新预检。

连接器在主机锁内获取写授权，再次校验 APT 变更后执行安装。成功回执核验全部指定包版本和 dpkg 状态。执行回执丢失时，连接器在同一主机启动代次只读检查已安装版本。现场存在半配置包或已安装版本不符时，待人工核对后按当前状态重新预检。

软件包安装完成后，继续[初始化站点数据库并发布站点制品](application-delivery.md#原生-lnmp-交付制品)。

在隔离 Ubuntu 24.04 测试主机登记尚未安装的固定包配置，设置 `PLUMEGO_LNMP_PACKAGE_TEST_PROFILE` 和独立测试数据库的 `CLOUD_MANAGER_TEST_DATABASE_URL`，执行 `go test ./app/integration/api -run '^TestLiveNativeLNMPPackagePreflight$' -v`。测试会执行真实装包，并注入获授权后的配置漂移及首次回执丢失。

2026-12-16 在 Ubuntu 24.04 arm64 和 PostgreSQL 17 上使用离线测试包验证。直接导入计划和自行审批均被拒绝。授权发出后改写配置时，测试核对 APT 计划仍与执行前一致。重新预检和独立审批后，APT 安装四个固定版本的测试包。首次成功回执被中继拒绝后，连接器以只读检查完成结算，并由独立 dpkg 查询确认版本和状态。
