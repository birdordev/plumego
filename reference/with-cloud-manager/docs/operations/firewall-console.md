# 防火墙规则工作台

升级平台和站点连接器并应用 `0417_local_firewall_preflight`。按[防火墙审批配置](application-delivery.md#在控制台审批防火墙变更)登记目标主机、规则文件及回滚程序。在连接器配置中开启 `firewall_console`，沿用 `firewall_change_profiles`、`operation_workers` 和私有 `operation_journal`。

项目管理员在「本地资源 → 应用交付 → 防火墙规则」选择规则版本和「生成防火墙预检」。预检检查本机身份和回滚配置，用 `nft --check` 校验候选事务。预览展示当前管理表的规则数、现场摘要、拟替换的拦截规则、受保护的管理端口和回滚窗口。私有配置文件路径与执行命令留在站点。 [nft 命令参考](https://netfilter.org/projects/nftables/manpage.html)

提交人发起变更，另一位具备项目审批角色的用户审批。平台在审批和执行授权时核对目录版本。规则文件、保护配置和实际网络命名空间共同决定目录版本。连接器在写入前重新核对这些配置与现场基线。变更或撤权时，可重新生成预检并提交。连接器配置变更后重启生效，中心目录最多保留最近 45 秒的上报。

连接器先登记独立的 systemd 回滚计时器，再应用规则。窗口内操作详情显示已应用且处于自动回滚保护。站点人员从独立管理通道核验连通性，再用 `firewall-change-status` 读取尝试 ID 和已应用摘要，通过 `firewall-confirm` 确认。未在窗口内确认时，计时器尝试恢复此前的管理表。独立读回确认状态和摘要后，操作详情显示最终确认或已回滚。 [systemd-run 计时器](https://freedesktop.org/software/systemd/man/latest/systemd-run.html)

关闭 `firewall_console` 会撤下浏览器入口的已登记版本。保留原审批配置和私有现场日志，连接器仍可核对在途操作的确认或回滚。隔离验收使用两个专用网络命名空间，通过真实 HTTP 流量检查管理端口保护和规则回滚。
