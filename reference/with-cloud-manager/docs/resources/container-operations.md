# 容器运维工作台

[Kiri 站点](../operations/kiri.md)使用 Docker 工作台，按已绑定的引擎查看开发环境与本地域名。

在「容器管理 → 容器运维」选择站点连接器和运行时。也可从连接器盘点详情或容器监控打开同一工作台。连接器和运行时保存在页面地址中，刷新后可回到相同范围。

| 运行时 | 盘点与监控 | 管理员可申请的操作 |
| --- | --- | --- |
| Docker，包括 Colima Docker | 按已上报的引擎筛选 Compose 项目、服务、容器、镜像、网络和卷。可打开各来源的状态、用量和历史 | 登记的 Compose 版本、独立容器生命周期，以及[镜像、网络和卷](../operations/docker-resource-console.md) |
| Podman | 按引擎筛选镜像、网络和卷，查看已配置的容器监控来源 | 登记的 Compose 版本、独立容器生命周期以及镜像、网络和卷 |
| Colima containerd | 按连接器查看已登记的 profile 和 namespace，打开对应来源的状态、历史与诊断 | — |

引擎选择器筛选盘点。操作表单使用站点登记的版本或配置，实际写入由连接器的引擎绑定、预检与批准计划决定。待审批的操作可通过结果链接打开既有操作单，审批人也可从连接器操作历史打开同一记录。只读成员可查看盘点和监控。

[独立容器的浏览器交付](../operations/container-lifecycle-console.md) · [Compose 站点目录](../operations/compose-site-catalog.md) · [容器监控](container-monitor.md)
