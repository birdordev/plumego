# Compose 站点目录

站点管理员可将准备好的 Compose 版本开放给项目控制台。目录接受 `web`、`static-site`、`web-postgres` 和 `lnmp` 的版本制品。使用 [应用交付](application-delivery.md) 中的 `compose-prepare` 生成制品，并将固定摘要的镜像提前放入对应引擎，或配置私有仓库供通过审批后拉取。模板引用的外部卷也须提前创建。 [Compose 私有仓库](compose-registry-credentials.md)

无公网的站点可通过 `compose-offline-import` 校验 OCI 布局，将固定摘要镜像导入本地 TLS 仓库并生成可登记的版本制品。 [离线导入操作说明](compose-offline-import.md)

站点可按应用开放控制台配置编辑。公开标题、服务资源限制和重启策略以独立版本发布，沿用预检、审批及回滚。 [配置编辑](compose-configuration-edit.md)

已停止和摘流的应用可在目录中审批卸载。预检绑定容器和专属网络的精确身份，并显示保留的数据卷和外部网络。 [应用卸载](compose-uninstall.md)

清理数据卷须单独审批。在对应版本的目录项增加 `"volume_cleanup": ["state"]`，填写 Compose 配置里的逻辑卷名，每个版本最多八个。目录项可以只登记清理操作。配置修订不会自动继承这份清单。

在连接器现有配置中保留引擎、项目授权、执行进程数和操作日志，追加版本及允许的操作。配置中的 `profile.json` 和 `bundle.json` 须来自同一次制品准备。一个连接器最多登记 16 个版本制品。

```json
{
  "compose_profiles": [
    "/var/lib/plumego/portal/v1/profile.json",
    "/var/lib/plumego/portal/v2/profile.json"
  ],
  "compose_catalog": [
    {
      "bundle": "/var/lib/plumego/portal/v1/bundle.json",
      "actions": ["install", "start", "stop", "rollback"]
    },
    {
      "bundle": "/var/lib/plumego/portal/v2/bundle.json",
      "actions": ["start", "stop", "recreate", "rollback"]
    }
  ]
}
```

配置须启用 `operation_workers`，并通过 `operation_journal` 指定私有操作日志路径。重载连接器后，在[容器运维工作台](../resources/container-operations.md)选择连接器、Docker 或 Podman，再打开「Compose 站点交付」。连接器的「应用交付」也可打开目录。选择已登记的版本和操作。

选择「删除数据卷」及对应逻辑卷后发起预检。数据须先备份，所有容器引用都须解除，包括已经停止的容器。审批页显示实际引擎、逻辑卷名和物理卷名。站点撤回登记会阻止审批和写入。已授权的写入仍可按原引擎和计划只读对账。 [卷清理规则](../inventory/local-connectors.md#单独审批-compose-命名卷清理)

部署类预检使用站点引擎执行 Compose 预演，检查当前容器实例与状态、回环端口、固定镜像和外部数据卷。首次安装要求项目尚无容器，也会检查受管数据卷是否已存在。计划显示模板、版本、服务、镜像、外部卷和当前部署配置摘要。升级或回滚时，连接器用当前实例的版本与配置摘要找到匹配的站点制品，再对比两份引擎解析后的配置。网页按配置项显示新增、移除和修改。镜像引用和网站公开标题可直接比较，命令、私有环境变量和其他站点配置只显示变化位置。当前制品缺失或摘要无法复算时显示基线不可核验，控制台保留当前部署摘要供核对。提交后由具备权限的其他操作者审批，执行器取得目标租约后再次核对目录和部署基线。目录撤回、容器状态变化或依赖变化会阻止写入。控制台仅展示最近 45 秒仍在上报的目录。预检须重新生成并审批才能执行新基线。 [Docker Compose 预演](https://docs.docker.com/reference/cli/docker/compose/)

升级选择目标版本的 `recreate`。回滚选择曾成功部署的版本，并确认该版本仍在目录中。启停检查当前版本和容器身份。执行回执包含核验过的配置摘要、各 Compose 服务的完整容器 ID、镜像 ID、运行状态和健康检查状态。启停回执还核对容器与批准前的实例相同。业务可用性可通过站点的 `site-delivery health -bundle "$bundle"` 独立检查。 [Docker Compose 更新与重建](https://docs.docker.com/reference/cli/docker/compose/up/)

连接器在取得写授权后、启动 Compose 前再次核对镜像与卷。Podman 卷使用原生接口的完整创建时间，同名卷在同一秒内重建也会使原计划失效。批准时缺少的镜像可以按计划拉取，拉取后记录实际镜像并在派发前再核实。升级连接器前生成、仍绑定旧 Podman 卷时间摘要的计划，若无法通过新校验，需要重新预检和审批。已派发操作继续按原计划只读对账。

部署命令以非零状态退出且连接器读回本次版本的全部受管实例时，按实例启动状态或健康检查结算为「部署失败」。已有可回滚版本的站点可重新预检并独立审批回滚。执行上下文超时、无法读回引擎状态或实例无法绑定到本次操作时，仍显示待核验，目标继续受租约保护。

已有部署先更新 API 和控制台，再更新站点连接器。历史计划继续按原回执格式对账。新版预检包含配置差异并要求结构化部署证据，缺失或与批准计划错配的成功回执会被拒绝。

既有站点 CLI 可继续提交独立的 `compose-plan`，历史已授权操作仍可只读对账。Podman 站点通过[连接器的 Podman Compose 配置](application-delivery.md#podman-compose)登记引擎和项目。
