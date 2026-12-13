# 原生项目网页发布

平台迁移至 `0418_local_project_release_preflight` 后，在连接器配置中开启 `project_release_console`。需要已配置的 `project_release_profiles`、`operation_workers` 和私有 `operation_journal`。每个可发布版本使用[原生项目发布描述](application-delivery.md#原生项目发布与回滚)指向独立制品。

在「本地资源 → 应用交付 → 原生项目列表」打开项目详情，选择「发布或回滚」，再选择登记版本和操作。预检由现场连接器核对制品及当前 systemd 单元。预览列出当前服务状态、当前和候选单元摘要、候选资源限制及就绪检查方式。单元内容、进程参数和现场文件路径保留在站点。 [systemd-analyze verify](https://www.freedesktop.org/software/systemd/man/latest/systemd-analyze.html#systemd-analyze%20verify%20FILE...)

由另一位具备项目审批角色的用户批准同一份计划。发布要求单元基线和登记版本仍然一致。回滚目标还须在该连接器下有成功发布的历史回执，并且制品摘要与该版本的审批记录一致。已经部署的同一候选单元和缺少现场基线的回滚请求会显示为不符合操作条件。原计划过期或现场运行代次变化时，需要生成并审批新计划。

执行器先保存旧单元，再切换并核对新进程。登记了回环 HTTP 就绪探针时，发布成功还要求该进程通过 HTTP 检查。探针失败会恢复旧单元及原运行状态，执行结果在项目发布历史中显示。成功标记保留已核验的 systemd 运行代次，补发回执时用同一代次核对，避免把后续独立重启算成原发布成功。

站点可以关闭 `project_release_console` 停止网页发起流程。保留原发布描述及日志后，已经发起的操作仍可只读对账。CLI 计划也可继续从项目详情导入。

## 启动、停止和重启

在同一项目详情选择「服务启停」，选中当前部署的版本和动作，再生成预检。已停止或失败的服务可申请启动，运行中的服务可申请停止或重启。预检只接受现场单元与登记版本的摘要一致。启动与重启会校验实际制品，并在配置了回环 HTTP 探针时等待就绪。停止会核对单元已停机。 [systemctl 手册](https://freedesktop.org/software/systemd/man/latest/systemctl.html)

审批沿用原生项目的独立复核与执行租约。动作前会再次核对单元、状态和运行代次。连接器将包含 systemd 状态变更时间的结果指纹写入既有项目日志。systemd 回收已停止的单元时可能清空状态时间，此时仍需原停机动作成功且当场核验状态后生成的持久化证据。补发回执会核对证据和当前单元，缺少原操作的结果证据时计划保持待核实。再次发起操作前，可先刷新现场状态并重新预检。发布、回滚与服务启停都可以在项目操作历史中回查。 [systemd 单元回收](https://www.freedesktop.org/software/systemd/man/latest/systemd.unit.html#Unit%20Garbage%20Collection)
