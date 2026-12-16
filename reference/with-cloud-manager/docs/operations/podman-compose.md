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

## 按业务版本确认发布

Docker 和 Podman 的 `web`、`web-postgres` 交付包可以在应用配置里增加 `"readiness_version": "v2"`，同时设置 `"version": "v2"` 和 `"health_path": "/version"`。服务必须在该路径返回 HTTP 200，正文为 `v2`，允许末尾一个 LF 或 CRLF。版本应来自实际运行的程序。仅调整 CPU、内存或重启策略产生的配置修订沿用原业务版本。未启用时沿用现有健康检查。此项用于 Compose，不改变 Kubernetes 探针。

部署前升级站点连接器、站点交付命令以及检查该来源的网关。使用新版本号重新生成交付包并预检。手工维护的 Compose 文件可在一个服务的 `labels` 中设置 `dev.plumego.cloud-manager.version-probe: "v2:/version"`，该服务只发布一个绑定 `127.0.0.1` 的 TCP 端口，宿主端口范围为 1024 至 65535。版本、检查路径和映射随解析后的配置纳入计划摘要。连接器需能直接访问该回环端口。

安装、启动、升级或回滚后，连接器确认容器、标签与端口，再用最多 6 秒重试读取业务版本，禁止跟随重定向。检查通过后再次核对容器启动时间、标签、健康状态和端口。回执丢失后的只读对账执行相同检查。响应不匹配时不会提交成功回执。应检查实际版本与操作记录，必要时单独审批回滚。停止服务不要求业务端点可用。

在前述隔离验收环境中，额外指定 `CMP_TEST_MANAGED_COMPOSE_WRONG_VERSION` 指向一个引擎判定健康、已配置版本探针但业务返回旧版本的升级配置。该测试会替换运行中的项目，请使用一次性项目。

2026-12-17 在隔离的 Ubuntu 24.04 arm64 上以 UID 503 使用 rootless Podman 4.9.3、Docker Compose 2.40.3 和本机摘要固定镜像验收。安装 v1、升级 v2 及回滚 v1 后均通过 HTTP 核对。返回旧版本的候选容器在写入后和只读对账中均未获成功回执。另一个引擎健康检查失败的版本也未获成功回执，随后完成显式回滚与停服。此轮使用连接器执行路径和本地授权回调，未接入中心审批服务。

## 中心审批和失败对账

先升级中心 API 和控制台，再升级连接器并重新预检。启用版本检查的目录交付会把预期业务版本写入审批清单，安装、重新创建与回滚的预览显示该版本。只调整配置时，预期业务版本可以与配置修订号不同。

- 在操作对应的容器运行且引擎健康的前提下，开始检查至少 5 秒后，若最后连续至少 3 次收到 HTTP 200 和合法但不匹配的版本号，连接器会再次核对容器、启动时间、镜像、配置、端口与操作标记。证据齐全时中心记录 `rejected / compose_version_mismatch`，保留实例证据，不保存响应正文。
- 上述结论表示候选应用已经运行但未通过业务版本验收。现场可能仍在运行该版本。检查实际流量后，可从同一引擎的项目详情选择曾经成功交付的版本，重新预检并由另一位成员审批回滚。平台不会直接重放原写入或自动批准回滚。
- 网络中断、非 200 响应、格式错误、检查期间实例变化或证据不全不能单独证明版本不符。已授权但结果未确认时保留只读对账。旧审批和直接 CLI 计划没有这项中心版本声明，不能凭该错误结束操作。没有新发布标记的普通启动也不能据此判定部署失败。

### 复验方法

在隔离 Linux 主机使用独立 PostgreSQL 测试库和非特权 Podman 用户，准备三个已缓存的摘要固定镜像。镜像应在容器内监听 8080，并由 `GET /version` 分别返回 `v1`、`v2`、`v1`。第三个镜像将按 `wrong` 版本部署。测试占用宿主回环端口 18982，需预先确保可用。

设置 `CLOUD_MANAGER_TEST_DATABASE_URL`、`CMP_TEST_COMPOSE_APPROVAL_SOCKET`、`CMP_TEST_COMPOSE_APPROVAL_BINARY` 和镜像引用 `CMP_TEST_COMPOSE_APPROVAL_V1`、`CMP_TEST_COMPOSE_APPROVAL_V2`、`CMP_TEST_COMPOSE_APPROVAL_WRONG`。在云管模块执行 `go test ./app/integration/api -run '^TestLiveComposeVersionApproval$' -count=1 -v -timeout=7m`。测试调用真实 API 路由和连接器，模拟中继丢弃首次回执，在独立测试库内提前令租约过期，核对中心最终记录、容器身份和写入授权次数。若意外中断，先核对本次测试的项目再处理残留资源。

2026-12-17 在隔离 Ubuntu 24.04 arm64、PostgreSQL 16、rootless Podman 4.9.3 和 Docker Compose 2.40.3 上通过。真实连接器经本机 TLS 测试服务访问中心 API。安装 v1、升级 v2、部署错误版本、回滚 v1、停止和卸载均验证申请人不可自批。丢弃 v2 成功回执和错误版本拒绝回执后，两次重新观察的配置与实例证据分别与原回执一致，每次只有一次写入授权。该演练未覆盖目标机房或跨站网络。
