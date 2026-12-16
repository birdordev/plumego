# 原生 LNMP 首次建站编排

站点管理员先准备独立的站点和 MySQL 运行账号、站点内容及 `readyz.php`、权限受限的凭据文件。装包策略固定 Nginx、PHP-FPM、PHP MySQL 扩展和 MySQL 的包版本。站点配置固定三个可执行文件的 SHA-256，可从经过验证的包制品获得。数据库目录和发布制品目录必须尚不存在。数据库上级目录须由 root 所有，制品上级目录及编排日志目录须为 root 所有的私有目录。

在 Ubuntu 上使用发行版 MySQL 的 AppArmor 策略时，管理员需按站点授权数据库目录和初始化暂存目录，以及 `/run/plumego-lnmp-<站点名>-mysql/` 下的 `mysql.sock`、`mysql.sock.lock` 和 `mysql.pid`。发布失败时可从对应单元的 journal 定位权限拒绝，修正后用原审批续做。

将以下配置保存为权限为 `0600` 的私有文件。数据库初始化配置引用的站点配置同时用于生成发布制品，确保初始化的数据目录、数据库账号和发布使用的配置一致。

```json
{
  "package_profile": "/etc/plumego/lnmp-packages.json",
  "database_profile": "/etc/plumego/site-database.json",
  "bundle": "/srv/plumego/bundles/site-v1",
  "journal": "/var/lib/plumego/site-provisioning"
}
```

## 计划、执行与续做

```sh
umask 077
site-delivery native-lnmp-provision-plan -native-lnmp-provision "$profile" > "$plan_file"
site-delivery native-lnmp-provision-apply -native-lnmp-provision "$profile" \
  -native-lnmp-provision-plan "$plan_file" -id "$operation_id" -manifest-sha256 "$approved_sha"
site-delivery native-lnmp-provision-status -native-lnmp-provision "$profile" \
  -native-lnmp-provision-plan "$plan_file" -id "$operation_id" -manifest-sha256 "$approved_sha"
```

计划显示完整的固定版本装包变更，并绑定数据库身份、站点配置和候选发布制品。审批人确认计划后，将返回的 `sha256` 作为批准摘要。执行依序装包、初始化数据库、生成制品并激活 systemd 单元。只有候选站点通过业务就绪验证才返回 `phase: "active"`。

失败或进程退出后，在同一次主机启动会话内用原计划、摘要和操作 ID 重跑。执行器验证已安装的包，读取绑定到原操作的数据库回执，并核对已生成的制品。发布开始前保存原发布计划，回执丢失时观察站点是否已生效。系统单元处于不明确状态时停止续做，保留阶段和现场证据。主机重启后须人工核对现场及原审批。部署失败时沿用原生发布的撤回机制并保留已初始化的数据库及包。

只读状态命令在尚未完成的阶段返回进度和相应错误。更换操作 ID 后无法复用原操作创建的数据库。编排日志中保存计划身份和发布检查点，续做期间须保留日志。域名和 HTTPS 接入可按[原生站点网关流程](native-lnmp-gateway.md)继续。

## 从控制台发起

在站点连接器的本地配置中填写 `native_lnmp_provision_profiles`，值为最多 16 个私有编排配置的绝对路径。执行器需要既有的 `operation_workers` 和 `operation_journal`。中心侧应用迁移 `0475_local_native_lnmp_provision_preflights`。连接器只向中心上报站点、版本和计划身份摘要，配置文件与数据库凭据留在站点。

项目管理员在连接器的交付操作中打开「原生 LNMP 首次建站」，选择站点并生成预检。申请展示固定软件包版本、APT 变更、数据库及应用账号、候选制品摘要。由另一位审批者核准后，站点执行器领取可续期租约，每个有副作用的阶段重新核对审批和现场配置。包管理器由主机共享，首次建站在同一连接器内与其他写入任务互斥。

控制台只在数据库回执与通过业务就绪检查的发布证据同时匹配时显示成功。回执丢失或租约中断后，连接器先只读核对，并显示待确认的阶段。若已确认站点上线，连接器直接补回成功回执。

原操作停在待核对阶段时，另一位具备审批权限的用户可选择「批准继续建站」。中心保留原操作 ID 和计划摘要并吊销旧租约。连接器领取新租约，核对原本地日志和当前配置，只续做尚未确认完成的阶段。使用此入口需同时更新中心和站点连接器，并保留两个本地日志目录。若主机已经重启、软件包处于未配置状态、配置发生漂移或日志损坏，先由现场管理员核对实际状态。

## 验收

设置 `PLUMEGO_LNMP_PROVISION_TEST_PROFILE`，在独立 Ubuntu APT 与 MySQL 环境中运行 `go test ./app/delivery -run '^TestLiveNativeLNMPProvisionResume$' -v`。用例在初始化完成后拒绝下一次授权，并确认续做复用数据目录及原回执。若测试主机具备真实 systemd、Nginx 和 PHP-FPM，另设置 `PLUMEGO_LNMP_PROVISION_TEST_ACTIVE=1` 可验证站点激活和只读就绪复核。

在新的独立站点配置上，设置 `PLUMEGO_LNMP_PROVISION_CONSOLE_PROFILE` 和 `CLOUD_MANAGER_TEST_DATABASE_URL`，运行 `go test ./app/integration/api -run '^TestLiveNativeLNMPProvisionConsole$' -v`。该用例走真实 PostgreSQL、控制台 API 和站点连接器，验证预检、不同人审批、故意丢失发布回执后的只读对账。

在另一份未初始化的独立站点配置上，设置 `PLUMEGO_LNMP_RESUME_CONSOLE_PROFILE` 和相同的 PostgreSQL 测试环境变量，运行 `go test ./app/integration/api -run '^TestLiveNativeLNMPProvisionResumeConsole$' -v`。用例在原数据库落盘后阻断发布授权，停掉连接器，随后通过控制台重新审批并启动连接器。用例同时验证旧租约失效、同一阶段再次中断后仍可审批，以及数据库目录复用。
