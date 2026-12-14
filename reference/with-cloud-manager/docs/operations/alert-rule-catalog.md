# 项目告警规则工作台

项目管理员在「运维 → 告警 → 告警规则」可查看未撤销连接器下的站点流量规则来源。按连接器 ID 筛选，表格显示站点、最后采集时间、已配置和启用的规则数。每页最多 40 个来源。

选择站点后，可设置 4xx 比例、5xx 比例和慢请求比例。每条规则可独立设置启用状态、阈值、统计窗口与最少样本数。工作台与站点流量页使用同一个阈值编辑器、API 和审计记录。并发更新遇到版本冲突时，先重新读取规则，再提交变更。

预算告警区提供项目预算和云账号预算入口。预算按其原有账期、币种、成本口径和账号维度生效。

如需自动化发现可编辑的站点，使用 `GET /v1/tenants/:tenant/projects/:project/alert-rule-sources/website-traffic`。接口可接收单个 `connector` 和上一页响应中的 `next` 值作为 `after` 参数。编辑操作继续使用连接器内的站点流量规则接口。

## Linux 主机阈值

升级前运行 `migrate` 应用 `0433_local_host_threshold_alerts`。在项目告警工作台的「告警规则 → Linux 主机阈值」中选择已通过 Linux 连接器上报的主机。表格显示已启用规则数和最后采样时间。项目管理员编辑规则，项目成员可读取已知连接器的规则和告警。

每台连接器可配置三项规则。CPU 以毫核计量，内存以 MiB 计量，文件系统以配置采集项中的最高占用率计量，9000 基点等于 90%。窗口范围为 2–15 个已完成的分钟桶。窗口内每个有效采样都达到或超过阈值才触发，全部低于阈值才恢复。重复采样、缺样、过期样本和混合窗口保留当前告警状态。禁用规则、撤销连接器或采集到新的主机身份时，原告警以监控结束关闭。重新绑定须显式保存规则。

使用 `GET /v1/tenants/:tenant/projects/:project/alert-rule-sources/linux-hosts` 枚举当前项目主机，可用上一页的 `next` 作为 `after`。使用 `GET /v1/tenants/:tenant/projects/:project/local-connectors/:connector/host-threshold-rules` 读取阈值。对同一路径追加 `/:metric` 并发起 PUT，正文提供 `resource`、`after`、`enabled`、`window_minutes` 和 `threshold`。创建时版本为 0。资源身份或版本已变化时返回 409，重新读取可获得最新状态。可在接收组中按 `linux_host_threshold` 匹配，并在连接器诊断时间线查看告警开闭。
