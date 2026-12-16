# Podman Compose

如需查看状态、历史用量和日志诊断，请另外配置[Podman 监控来源](../resources/container-monitor.md#linux-podman)。

Linux 连接器可以通过 Podman 的 Docker 兼容 Unix 套接字管理 Compose。运行 `site-delivery container-engine-id -engine-runtime podman -engine-socket "$socket"` 记录站点、存储目录和引擎身份。目标配置填写 `"runtime": "podman"`，`binary` 指向支持 JSON 配置、预演和等待就绪的 Docker Compose 可执行文件。

将相同的套接字、引擎身份以及允许部署的项目登记到连接器的 `podman_compose`，并在 `compose_profiles` 登记各版本私有配置。

```json
{
  "podman_compose": [
    {
      "socket": "/run/user/1000/podman/podman.sock",
      "engine_id": "<container-engine-id 输出的引擎摘要>",
      "projects": ["billing"]
    }
  ],
  "compose_profiles": ["/var/lib/plumego/billing/v1/profile.json"]
}
```

计划绑定引擎和解析后的配置。安装、启动、停止、重建和版本回滚须经审批执行。站点冻结配置后重新解析并比对批准的摘要，保留容器命令中的字面美元符。预演只检查拟执行的变更，因此当前版本不健康时也可以生成回滚计划。执行后根据 Compose 项目标签、操作标记和容器详情中的结构化健康状态核对结果。已声明健康检查的容器须通过检查。可将固定摘要镜像预先放入目标 Podman 存储，也可按站点目录触发私有镜像拉取。连接器应由目标套接字所属的站点账号运行。 [仓库配置](compose-registry-credentials.md)

升级连接器后，`podman_compose` 同时提供只读盘点。可仅配置这项并省略 `compose_profiles`，用同一套接字和项目白名单上报 Podman 中实际存在的 Compose 项目、服务、容器、网络和卷。盘点前后都核对引擎身份。采集失败时保留中央的上次资源快照，连接器日志提供本次失败原因。在「本地资源」的盘点详情点击项目名称，可查看该项目的资源层级。运行时列区分 Docker 和 Podman，同名项目按各自引擎和项目身份独立查看。

Docker 和 Podman 的 Compose 项目详情均可展开「发布与服务操作历史」。历史按连接器、运行时、引擎摘要和项目名称精确定位，可查看发布、启停、回滚、卸载和命名卷清理的计划与回执。具备审批权限的用户可在详情内执行现有独立复核。卸载后，即使项目已从盘点消失，也可从「应用交付」里的原操作单打开项目历史。

管理员可在同一详情打开「Compose 站点交付」，选择属于该项目和引擎的已登记版本及动作。预检和提交沿用相同的项目范围，独立审批仍在操作详情完成。提交成功后，项目历史刷新并打开刚提交的操作。若引擎身份或目录代次已变化，需要刷新目录并重新预检。

部署时先升级中心 API，再升级控制台和连接器。新版连接器上报引擎摘要后，盘点详情显示历史入口，目录同步引擎摘要后可从详情发起变更。同一配置的既有审批继续沿用原摘要。早期通过 CLI 提交且未保存引擎绑定的操作，在原有连接器操作列表中查阅。

同一连接器可以在已登记的不同引擎上管理同名同版本的项目。每个引擎使用独立的制品目录和可用的回环端口。目录选项显示引擎摘要，审批详情显示完整摘要。版本一致性和回滚历史按引擎核对，同名写操作仍按原有规则串行执行。缺少明确引擎绑定的旧 CLI 操作遇到多个匹配配置时会停止，需从该引擎的项目详情重新预检。升级顺序为中心 API、控制台、站点连接器，已有审批和在途预检可按原绑定继续处理。

在独立 Linux 验收环境，先用 `id -u`、`podman info --format '{{.Host.Security.Rootless}}'` 和 `systemctl --user is-active podman.socket` 核对连接器账号和引擎权限。`TestLiveManagedCompose` 可使用 `CMP_TEST_MANAGED_COMPOSE_PROFILE`、`CMP_TEST_MANAGED_COMPOSE_PROJECT`、`CMP_TEST_MANAGED_COMPOSE_UPGRADE` 和 `CMP_TEST_MANAGED_COMPOSE_INSTALL=1` 验证安装、升级与回滚。设置 `CMP_TEST_MANAGED_COMPOSE_BAD_UPGRADE` 可注入健康检查失败版本，`CMP_TEST_MANAGED_COMPOSE_URL` 指定返回当前版本号的回环健康端点。设置 `CMP_TEST_MANAGED_COMPOSE_REQUIRE_ROOTLESS=1` 时，上述安装、升级和失败版本夹具为必填项，测试会检查连接器以非 root 用户运行，并通过同一个 Unix 套接字向 Podman 原生 API 核对 rootless 身份和版本。执行阶段的错误和暂存清理错误会同时返回，连接器在提交回执前记录操作 ID、类型和失败阶段。 [Lima 的 Podman 环境](https://lima-vm.io/docs/examples/containers/podman/) · [Docker Compose 独立二进制](https://docs.docker.com/compose/install/standalone/)
