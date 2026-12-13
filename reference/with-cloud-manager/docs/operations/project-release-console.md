# 原生项目网页发布

平台迁移至 `0418_local_project_release_preflight` 后，在连接器配置中开启 `project_release_console`。需要已配置的 `project_release_profiles`、`operation_workers` 和私有 `operation_journal`。每个可发布版本使用[原生项目发布描述](application-delivery.md#原生项目发布与回滚)指向独立制品。

在「本地资源 → 应用交付 → 原生项目列表」打开项目详情，选择「发布或回滚」，再选择登记版本和操作。预检由现场连接器核对制品及当前 systemd 单元。预览列出当前服务状态、当前和候选单元摘要、候选资源限制及就绪检查方式。单元内容、进程参数和现场文件路径保留在站点。 [systemd-analyze verify](https://www.freedesktop.org/software/systemd/man/latest/systemd-analyze.html#systemd-analyze%20verify%20FILE...)

由另一位具备项目审批角色的用户批准同一份计划。发布要求单元基线和登记版本仍然一致。回滚目标还须在该连接器下有成功发布的历史回执，并且制品摘要与该版本的审批记录一致。已经部署的同一候选单元和缺少现场基线的回滚请求会显示为不符合操作条件。原计划过期或现场运行代次变化时，需要生成并审批新计划。

执行器先保存旧单元，再切换并核对新进程。登记了回环 HTTP 就绪探针时，发布成功还要求该进程通过 HTTP 检查。探针失败会恢复旧单元及原运行状态，执行结果在项目发布历史中显示。成功标记保留已核验的 systemd 运行代次，补发回执时用同一代次核对，避免把后续独立重启算成原发布成功。

站点可以关闭 `project_release_console` 停止网页发起流程。保留原发布描述及日志后，已经发起的操作仍可只读对账。CLI 计划也可继续从项目详情导入。
