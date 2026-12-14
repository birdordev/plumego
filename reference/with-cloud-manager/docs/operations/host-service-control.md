# 从连接器快照发起服务操作

在使用 `linux_host` 的 Linux 连接器中，将站点私有服务配置登记到 `service_profiles`。设置 `"service_console": true`、`operation_workers` 和持久化的 `operation_journal`。新版连接器从实际 systemd 状态为已登记单元生成当前允许的计划。项目管理员在连接器快照打开「Linux 服务操作」，选择启动、停止或重启，检查单元和主机身份后提交。另一位有审批权限的成员在应用交付中审批。

提交、审批和写入授权均要求计划仍出现在该连接器最新且 90 秒内的完整快照。执行时再次核验主机、服务配置摘要及运行代次。回执丢失时只读确认服务状态，无法确认实际结果的操作保持待对账。撤销站点授权或移除其计划后，连接器不会再次执行旧动作。浏览器计划与已有 CLI 计划使用各自的指纹，继续支持现有的 CLI 计划导入流程。

## 开机自启

服务列表分别显示运行状态和开机自启策略。对于在 `[Install]` 中仅配置 `WantedBy=multi-user.target` 的单元，面板会按当前 `UnitFileState` 提供「启用开机自启」或「取消开机自启」。修改 `[Install]` 后，更新站点配置中的单元文件摘要，再重新读取计划。 [systemd 单元安装规则](https://www.freedesktop.org/software/systemd/man/latest/systemd.unit.html)

自启与启停使用独立的操作单。连接器修改持久化自启关联，systemd 按常规流程重新读取单元配置，回执核对目标自启状态及原运行代次。运行代次发生变化或读回失败时，操作保留待对账状态。启动或停止运行中的服务使用相应独立操作。 [systemctl 单元文件操作](https://www.freedesktop.org/software/systemd/man/latest/systemctl.html)

现场服务配置见[交付手册](application-delivery.md#linux-主机服务与限定目录)。
