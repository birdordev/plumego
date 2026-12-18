# 本地连接器

项目通过连接器接收站点进程主动发送的只读盘点。连接器状态和最后一份完整快照可从云管 API 和 CLI 读取。云管使用数据库时间标记接收时刻，超过 90 秒未收到新上报时显示离线并保留快照。

## 登记与授权

1. 运行 `cloud-manager migrate` 应用 `0376_local_connectors`，再部署新版 API。
2. 为连接器创建专用项目服务账号，角色设为 `viewer`。每个服务账号只绑定一个连接器。使用[项目服务账号和凭据](../governance/access.md)为该主体签发短期 Bearer 凭据。
3. 使用项目管理员身份登记。以下命令使用现有 CLI 的 `CLOUD_MANAGER_API_URL` 和 `CLOUD_MANAGER_API_TOKEN`。远端地址使用 HTTPS。

```sh
cloud-manager local-connectors register TENANT PROJECT <<'JSON'
{"id":"dev-mac","agent":"local-inventory-agent"}
JSON
```

更换短期凭据时可以保持同一服务主体。同样的连接器标识撤销后永久停止接收数据。要替换已撤销的绑定，为新专用主体登记新标识。

## 上报与查询

连接器使用自己的 Bearer 凭据上报。先执行 `get` 读取当前序号，从当前值加一。省略 `resources` 表示心跳，只更新在线状态。空数组表示一次完整的空盘点。完整盘点最多包含 500 项，上报请求体最大 256 KiB。资源使用明确的种类、名称、状态和父资源 ID。父资源必须包含在同一快照内。

```sh
cloud-manager local-connectors publish TENANT PROJECT dev-mac <<'JSON'
{"sequence":1,"resources":[{"id":"colima:dev","kind":"colima-profile","name":"dev","state":"running"}]}
JSON
cloud-manager local-connectors list TENANT PROJECT
cloud-manager local-connectors get TENANT PROJECT dev-mac
```

发送回执丢失时，可重放最后一次相同序号和相同内容的报告。重放沿用原时间戳。跳号、旧序号或相同序号的不同内容返回冲突。上报失败后保留最后一次完整快照，心跳不会更新快照时间。管理员可执行 `local-connectors revoke TENANT PROJECT dev-mac`，撤销与项目审计在同一事务提交。

API 位于 `/v1/tenants/{tenant}/projects/{project}/local-connectors`。通过 `GET` 查询集合和单条记录，`POST` 登记，`DELETE` 撤销，`PUT /{connector}/observation` 上报。API 对外只返回采集后的结构化资产，采集凭据和运行时连接配置放在站点。

## 在本地持续采集

在拥有本地站点权限的用户下运行 `collect` 做单次采集，或由该用户的服务管理器运行 `watch` 持续上报。采集进程只向中央云管发起 HTTPS 请求。绑定状态和序号单独查询，正常采集不下载上一份资源快照。

将下例保存为仅文件所有者可读的 JSON 文件，例如权限 `0600`。令牌文件同样使用私有权限。每轮读取一次令牌文件，可用原子替换续签，采集配置改动后重启进程。安装在不同路径的 Colima 或 Lima 使用相应的绝对路径。

```json
{
  "token_file": "/absolute/private/connector-token",
  "colima": {
    "binary": "/opt/homebrew/bin/colima",
    "names": ["default"]
  },
  "docker": {
    "socket": "/absolute/runtime/docker.sock",
    "engine_id": "approved-engine-id",
    "name": "dev-engine",
    "projects": ["dev-services"],
    "colima_profile": "default"
  }
}
```

```sh
cloud-manager local-connectors collect TENANT PROJECT dev-mac /absolute/private/connector.json
cloud-manager local-connectors watch TENANT PROJECT dev-mac /absolute/private/connector.json
```

- `mysql_instances` 可独立配置。[本地 MySQL 实例盘点](../operations/mysql-inventory.md)说明了所需权限、身份绑定和覆盖范围。
- `docker` 可独立配置。使用受信任的本机操作查询目标 socket 及 Docker Engine ID，再录入配置。盘点只访问该 Unix socket，读取已批准 Compose 项目的容器、服务、网络和卷。项目及服务归集使用 Compose 标签。没有对应标签的外部卷和网络不进入项目快照。 [Docker Engine API](https://docs.docker.com/reference/api/engine/)
- `colima` 和 `lima` 可分别配置或同时配置。Lima 使用相同的 `binary` 和 `names` 字段，执行 `limactl list --format json`。订阅范围由本机配置限定。配置 `colima_profile` 后，Docker Engine 归属该 Colima profile。 [Colima Profiles](https://colima.run/docs/profiles/) · [Lima CLI](https://lima-vm.io/docs/reference/limactl/)
- 本机进程归集所有已配置来源，校验通过后一次提交完整快照。任一来源失联、Engine 身份不符或数据不完整时发送心跳，保留原快照及其时间。已知的离线虚拟机如需单独更新状态，可以将虚拟机和 Docker 配置分配给独立连接器。每轮结束后等待 20 秒。收到项目权限拒绝或连接器撤销时停止。
- 控制台「基础设施 → 本地资源」显示最近心跳、最近盘点及父资源关系。虚拟机容量显示已配置 CPU、内存和磁盘，容量未知时保留未知状态。

## 网站访问统计

应用迁移 `0393_local_website_traffic` 后，先更新 API，再更新连接器。Linux 和 macOS 的 `watch` 支持每个连接器最多 16 个网站来源。为每个站点指定一个独立的日志文件，配置示例如下。路由前缀按完整路径段匹配，最长前缀优先。每个来源可配置最多 12 个前缀，中心为每个来源最多记录 32 个不同标签。若标签用满，为新的统计维度使用新的来源名称。

```json
{
  "token_file": "/absolute/private/connector-token",
  "website_traffic": [
    {
      "name": "website",
      "path": "/absolute/private/access.jsonl",
      "format": "nginx",
      "routes": {"/docs": "docs", "/api": "api"},
      "ignore_paths": ["/metrics"]
    }
  ]
}
```

日志须为私有目录下的常规文件。文件权限使用 `0600` 或 `0640`。[Compose LNMP](../operations/application-delivery.md#compose-lnmp) 和[原生 LNMP](../operations/native-lnmp-gateway.md#原生站点访问统计) 均可输出该格式。下列配置也可用于已有站点。重命名旧文件为 `.1` 后让 Nginx 重新打开日志，按数字保留最近的未压缩轮转文件，最多读取 8 份。Caddy 使用单站点文件、`format json` 和 `roll_uncompressed`。每种格式的来源使用独立文件。 [Nginx access_log](https://nginx.org/en/docs/http/ngx_http_log_module.html) · [Caddy log](https://caddyserver.com/docs/caddyfile/directives/log)

切换到下一份日志前，采集器会重新检查旧文件的大小、修改时间和游标前最多 64 字节的摘要。旧进程仍在追加时继续读取原文件。截断或摘要变化时，采集器标记数据缺口并从该文件开头重读，期间的统计可能重复。读取失败会报告采集异常，保留上次成功上报的游标。

```nginx
log_format plumego_traffic escape=json
  '{"at":"$msec","status":"$status","duration":"$request_time",'
  '"in":"$request_length","out":"$bytes_sent","method":"$request_method",'
  '"uri":"$uri","content_type":"$sent_http_content_type"}';
access_log /absolute/private/access.jsonl plumego_traffic;
```

控制台在「基础设施 → 本地资源 → 连接器详情 → 网站访问统计」展示 1 小时、24 小时和 7 天的趋势与路由聚合。页面浏览量只计返回 HTML 的 2xx GET，默认排除 `/readyz`、`/healthz` 和显式配置的精确路径。P50、P95 展示直方图区间的上界，超过最后一个区间时显示大于 30 秒。慢请求阈值为 1 秒。Nginx 字节数含 HTTP 请求和响应头，Caddy 统计请求体和响应体。路由统计使用配置标签，未归类路径合并为「其他路由」。

点击路由排行中的路由标签，可查看它在所选窗口内的请求、流量、错误、规则拦截总数与 P50／P95。30 天和 90 天使用 UTC 日归档，规则名称排行仅在全站视图展示。路由排行在筛选时仍显示全站，方便切换对照。HTTP 查询参数 `route` 使用相同的标签，未归类路由用 `other`，标签在该站点和窗口内没有数据时返回空趋势。

连接器本地解析日志，中心只接收分组后的分钟数据与文件检查点。不会发送原始 URL、查询参数、IP 或请求头，也无法从该数据得出独立访客数。检查点和计数在同一个 PostgreSQL 事务内提交。响应丢失或连接器重启后从已提交的位置继续。被截断、替换或提前清理的日志可能造成数据缺口，控制台显示发现的缺口与跳过记录。最近上报时间代表已提交批次，在线状态以连接器心跳为准。

应用迁移 `0394_local_website_traffic_alerts` 并重启 API 和告警控制器后，项目管理员可在站点的「流量告警规则」设置 4xx 错误率、5xx 错误率和慢请求比例。每个指标可单独启停，窗口为 5 至 60 分钟，可同时指定触发比例和最小请求数。API 在 `/{connector}/website-traffic/{site}/rules` 列出规则，通过 `PUT .../rules/{metric}` 保存全部设置。创建时传入 `after: 0`，更新时传入当前修订号。过期修订号返回 409。

告警评估使用至少结束两分钟的时间桶，最近一条样本须位于评估窗口末尾三分钟内。达到最小请求数且比例大于等于阈值时打开告警。现有告警在观测不足时仍保持打开，样本充足且比例回落后自动恢复。规则停用、连接器撤销或来源移除会结束监控。打开、确认和恢复沿用项目告警和审计。配置了项目事件接收端时，打开和恢复事件按现有 SMTP 或 Webhook 设置投递。 [项目通知投递](../operations/project-operations.md)

## 生成 Compose 启停预案

在目标机上使用本机管理员维护的私有配置调用 `local-compose plan`。该配置单独绑定目标 Unix socket、Engine ID、Compose 程序及项目目录内的 Compose 文件与环境文件。使用已安装的独立 Compose 可执行文件，例如 `/opt/homebrew/bin/docker-compose`。项目按以下配置显式指定。

```json
{
  "binary": "/opt/homebrew/bin/docker-compose",
  "socket": "/absolute/runtime/docker.sock",
  "engine_id": "approved-engine-id",
  "directory": "/absolute/projects/dev-services",
  "project": "dev-services",
  "file": "/absolute/projects/dev-services/compose.yaml",
  "environment": "/absolute/projects/dev-services/.env",
  "version": "release-2026-12-09"
}
```

预览生成前后都要核对目标 Engine。客户端解析 Compose 配置并用原生 dry-run 检查启停。启动预览禁止构建、拉取镜像。配置内容在预览期间发生变化时，命令拒绝生成预案。输出包含项目、动作、排序后的服务名和摘要。解析后的 Compose 配置和外部进程输出留在本地进程。请对受信任的本地项目配置使用该命令。

```sh
cloud-manager local-compose plan /absolute/private/compose-profile.json dev-services start
cloud-manager local-compose plan /absolute/private/compose-profile.json dev-services stop
```

该命令生成审阅材料。可使用下文的审批流程在站点执行变更。 [Compose dry-run](https://docs.docker.com/reference/cli/docker/compose/#use-dry-run-mode-to-test-your-command)

## 审批并执行 Compose 变更

在连接器配置的 `compose_profiles` 数组中登记私有 Compose profile 的绝对路径，并在同一连接器的 `docker.projects` 允许对应项目。每个项目和版本只能匹配一个 profile。只在 `watch` 运行中领取审批任务。控制端和站点应同步时钟，并为每个连接器保持一个持续运行的 agent。启用任何写能力前，在连接器 profile 中填写 `operation_journal`，指向站点预先建立的私有目录，权限为 `0700`。该目录应位于可持久化磁盘，并随站点 agent 备份及迁移。

用 `local-compose plan PROFILE PROJECT ACTION` 生成预案。支持 `start`、`stop`、`recreate` 和 `rollback`。提交记录必须包含版本名和配置摘要。以下请求体中的值分别取自预案的 `project`、`action`、`version`、`plan_sha256` 和 `config_sha256`。

```json
{
  "id": "operation-2026-12-09-a",
  "plan": {
    "kind": "compose",
    "target": "dev-services",
    "action": "start",
    "version": "release-2026-12-09",
    "sha256": "<plan_sha256>",
    "artifact_sha256": "<config_sha256>"
  }
}
```

使用有执行权限的项目身份运行 `local-connectors request-operation TENANT PROJECT CONNECTOR`，从标准输入接收请求体。独立的项目审批人运行 `local-connectors review-operation TENANT PROJECT CONNECTOR OPERATION`，输入 `{"action":"approve","sha256":"<plan_sha256>"}`。状态和回执可用 `get-operation` 查看。审批有效期 15 分钟。操作 ID 重试必须携带原始请求。

也可在控制台连接器的「应用交付」中导入站点生成的 JSON 文件或粘贴内容。提交预览与审批详情使用相同字段，展示目标、操作、版本、相关资源、计划及制品摘要。有当前状态摘要时一并显示。可能中断服务、恢复数据或删除卷的操作会显示影响提示。

操作绑定 Engine、项目、动作、版本和配置摘要。站点执行前重新校验摘要，在私有临时目录固化已解析的 Compose 配置。执行需要已在目标 Engine 中存在的摘要固定镜像，以及没有外部文件引用的 Compose 配置。每个服务使用一个副本。支持命名卷，禁止文件绑定挂载、构建、外部配置和外部秘密。原生命令输出及固化配置不会上传。启动等待健康检查并保留已有容器。纳入已有且尚无管理版本标识的容器时，先审批该版本的重建操作。停止保留卷；重建和回滚也保留命名卷。回滚要提交独立预案并指向操作记录中已成功发布过的同一版本及摘要。 [Compose up](https://docs.docker.com/reference/cli/docker/compose/up/) · [Compose stop](https://docs.docker.com/reference/cli/docker/compose/stop/)

控制端先持久化领取记录，再返回执行授权。站点在本地磁盘记录操作 ID 和批准摘要，在实际写入前复核连接器、申请人、审批人、领取期限和恢复冻结。切换或恢复数据库后，冻结点之前的旧计划不再领取。站点对同一个操作 ID 只尝试一次原生写入，即使控制库重复提供该操作。不要在迁移连接器或恢复数据库时清除本地执行目录。回执丢失后等领取窗口结束，进入只读对账。重建和回滚必须看到对应操作写入的容器标签。无法确认结果时保留 `uncertain`。运维人员在站点完成核查后，可由另一位项目管理员提交 `{"action":"abandon","sha256":"<plan_sha256>"}` 解除阻塞。原操作不会重新派发。申请、审批、领取、回执和放弃均写入项目审计。

### 目标互斥与长时间数据库恢复

先执行 `migrate` 应用 `0391_local_operation_leases` 并升级全部 API 实例。为连接器配置 `operation_workers`（1 至 4）启用目标级领取，未设置时保留原有串行模式。Compose 发布、启停、卷清理及 Compose 数据库恢复按同一连接器下的项目名互斥。无法稳定映射到共同目标的操作继续在连接器内独占执行。目标进入待对账时，其他已隔离的项目可继续领取。同一个连接器由一个持续运行的 agent 管理，使用持久化执行日志。

目标级领取签发短期凭证，仅写入前授权、续期和回执接口接受。数据库保存其摘要，普通操作详情和审计不含凭证。MySQL 与 PostgreSQL 恢复初始可领取三分钟，agent 每 45 秒续期，最晚在首次领取后两小时结束。审批窗口内方可开始写入。已经取得写入授权的恢复可以续期，续期仍复查申请人与审批人权限、连接器及数据库恢复围栏。续期失败时取消本地执行，到期后用新的只读授权核对回执。该流程能延长正在执行的恢复，跨进程重启后从备份中间位置续传仍需由具体适配器提供。

## 审批并执行 Colima／Lima 实例启停

在现有 `colima` 或 `lima` 读源上显式增加 `managed_home`。该路径对应目标用户的 `COLIMA_HOME` 或 `LIMA_HOME`。连接器只处理 `names` 中已存在的实例，且要求 `PROFILE/colima.yaml` 或 `INSTANCE/lima.yaml` 是归档在对应实例目录的私有文件，权限为 `0600` 或更严格。

```sh
cloud-manager local-vm plan /absolute/private/connector.json colima-profile dev start
cloud-manager local-vm plan /absolute/private/connector.json lima-vm test stop
```

将预案中的 `kind`、`target`、`action`、`sha256` 和 `artifact_sha256` 放入通用操作申请的 `plan` 中。领取前仍需独立审批。站点检查本地实例、配置及摘要，执行固定的本地 CLI 命令。Colima 启动时避免激活 Docker 或 Kubernetes 上下文，Lima 禁用交互。回执以原生列表确认运行状态。配置文件变化、实例状态无法识别或实例缺失时拒绝执行。站点应由同一个实例管理者协调原生 CLI 操作和连接器操作。

启停保留 VM 和磁盘。实例初始化、重设和删除需要通过站点原生运维流程执行。 [Colima 命令](https://colima.run/docs/commands/) · [Lima CLI](https://lima-vm.io/docs/reference/limactl/)

## 纳管私网 Kubernetes／k3s

在集群网络内运行连接器。在连接器配置中用 `kubernetes_profiles` 登记私有站点配置的绝对路径，每个连接器最多四份。每份站点配置指定 `site`、`endpoint`、`ca_pem`、非空的 `allowed_endpoint_cidrs`、`bearer_token_file`、`identity_namespace` 与其 UID `identity_uid`、可读的 `namespaces`，以及 `service_account` 的命名空间、名称和 UID。站点和令牌文件使用 `0600`，通过 Kubernetes TokenRequest 签发并轮换短期令牌。连接器验证服务端 TLS、网络范围、ServiceAccount 实际身份和集群身份命名空间。中央 API 只接收快照，站点也无需为中央服务开放 Kubernetes API 入站连接。

读账号需要执行 SelfSubjectReview、读取身份命名空间、列出节点，并在批准的命名空间列出 Deployment、StatefulSet、DaemonSet、Job 和 CronJob。通过资源名和命名空间限定授权。快照显示集群、可读命名空间、节点及工作负载的关系。节点容量使用 Kubernetes 的可分配值。每个连接器快照最多 500 个对象，超限或任一来源失败时保留上一份完整快照。大型集群可按命名空间拆分连接器，并在汇总时使用集群和节点的稳定 ID 去重。 [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/)

## 发布和回滚私网 Kubernetes 应用

连接器的 `kubernetes_releases` 指向站点管理员登记的私有 JSON，每个版本一个文件。每份文件有 `target`、`version`、`site`、`writer_profile`、`namespace`、`deployment`、`container` 和 `image`。镜像必须通过 `@sha256:…` 固定。初次接入时，可使用[应用目录的首次安装](../operations/application-delivery.md#私网-kubernetes-和-k3s-首次安装)或现有集群交付流程创建 Deployment，至少配置一个期望副本。连接器只变更指定 Deployment 中已存在的容器镜像和发布标识。

发布读取者另需对目标 Deployment 的 `get` 权限。写 profile 使用独立 ServiceAccount，站点地址、CA 和身份命名空间必须与读取 profile 一致。写账号通过指定命名空间和资源名授予目标 Deployment 的 `get`、`patch`，另需读取身份命名空间和执行 SelfSubjectReview。不要向控制端上传私有 profile 或短期令牌。

```sh
cloud-manager local-kubernetes plan /absolute/private/connector.json example-app v2 deploy
cloud-manager local-kubernetes plan /absolute/private/connector.json example-app v1 rollback
```

把输出对象作为通用操作申请的 `plan` 提交。该预案固定集群身份、Deployment 对象 UID、容器、镜像摘要、读取和写入身份，以及目标的当前镜像。审批人只能批准已经成功部署过的版本用于回滚。执行通过单次 JSON Patch 要求对象 UID、资源版本和原镜像一致。确认完成还要求当前 Pod 模板的操作标识、镜像与批准值一致，控制器已观察当前代次，所有副本可用且没有旧副本。回执丢失后只重读 Kubernetes 状态，不重新写入。回滚是另一笔需要审批的操作，原生控制器负责滚动替换。 [Deployment 进度和回滚](https://kubernetes.io/docs/concepts/workloads/controllers/deployment/)

## 单独审批 Compose 命名卷清理

清理会删除卷数据，需要独立提交和批准。确认备份并解除所有容器引用后，在站点生成单卷计划。停止的容器如果仍挂载该卷，也会阻止清理。 已登记的命名卷也可从控制台发起同类预检。 [Compose 站点目录](../operations/compose-site-catalog.md)

```sh
cloud-manager local-compose plan-volume /absolute/private/compose-profile.json example-project state
```

用输出对象作为通用操作申请的 `plan`。连接器只清理由同一 Compose 项目创建、与批准版本对应的 Docker 或 Podman 本地命名卷。Podman profile 使用 `"runtime": "podman"`，其套接字、引擎 ID 和项目须共同登记在连接器的 `podman_compose`。站点对比引擎、项目标签、逻辑卷名、物理卷名、创建时间及原生属性。Podman 通过原生接口读取完整精度的创建时间，并明确检查容器清单中的卷引用，覆盖仅创建和尚未启动的容器。执行器在取得当前写授权后重查卷和引用，发起一次非强制单卷删除。回执丢失时只读同一引擎，以卷不存在确认结果。引擎写入和读回错误保留执行阶段记录。排除匿名卷、外部卷、带自定义存储参数的本地卷和外接驱动卷。站点运维需协调其他原生卷修改。 [Docker Engine 删除卷](https://docs.docker.com/reference/api/engine/version/v1.57/operations/VolumeDelete/)

## 采集来宾和裸金属 Linux 用量

给 `colima` 或 `lima` 读源增加 `collect_guest_stats: true` 后，连接器可以从被允许且运行中的来宾读取实际 CPU 与内存用量。采样使用固定的只读命令，Lima 采样不会启动虚拟机。Colima 仅在原生盘点确认实例运行时尝试读取。独立的 Linux 主机连接器可以配置 `"linux_host": {"name":"rack-a-server-01","system_uuid":"<Redfish ComputerSystem UUID>"}`，用小写 UUID 将操作系统计数与机房设备对应。启用方式、采样指标和验收门槛见[跨环境利用率与容量验收](../acceptance/hybrid-runtime.md)。

启用 Linux 主机采集后，可在连接器快照打开「主机历史」。当完整上报中只有一个带有效用量的 Linux 主机时，每分钟保留一份样本，最多保留七天。CPU 和内存旧接口继续可用。先执行 `migrate` 应用 `0389_local_host_history` 和 `0392_local_host_detail_history`，再升级 API 副本及站点连接器。

连接器另外读取 Linux 负载、Swap、任务总数和可运行任务数。任务统计包括进程与线程。主机历史提供 10、60、300 秒三种 Linux 压力阻塞指标窗口，显示 CPU、内存和 I/O 受阻时间占比。内存与 I/O 可分别查看至少一个任务受阻及所有非空闲任务同时受阻的占比。Linux 未启用 PSI 或某一读数不可用时，保留缺测。 [Linux 负载及任务计数](https://man7.org/linux/man-pages/man5/proc_loadavg.5.html) · [Linux PSI](https://docs.kernel.org/accounting/psi.html)

可在 `linux_host` 中显式指定每类最多八个监控对象。挂载点路径仅保留在私有配置中，平台按配置的名称显示。

```json
{
  "name": "rack-a-server-01",
  "system_uuid": "abcd1234-ab01-412a-9f9f-000000000120",
  "disks": ["nvme0n1"],
  "interfaces": ["eth0"],
  "filesystems": [{"name": "root", "path": "/"}, {"name": "data", "path": "/srv/data"}],
  "services": ["k3s.service", "containerd.service"]
}
```

磁盘显示读写速率，网卡显示收发及丢包速率。设备消失、标识改变或计数回退时保留缺测。文件系统显示空间、可用容量和 inode，路径须是当前实际挂载点。`systemctl` 默认取 `/usr/bin/systemctl`，也可配置为站点的绝对路径。服务探针只执行 `show`，将不存在的单元记为不可用，将无法判断的状态记为未知。查询支持最近一小时、一天和七天，数值取时间桶内的均值，服务显示桶内最后一次状态及失败观测数。采样过期和来源失联会留下时间缺口。 [Linux 磁盘计数](https://docs.kernel.org/admin-guide/iostats.html) · [systemctl 属性查询](https://freedesktop.org/software/systemd/man/latest/systemctl.html)

`host-metric-history` 支持 `tasks_runnable`、`tasks_total`，以及 `pressure_some_10s`、`pressure_some_60s` 和 `pressure_some_300s`。压力查询使用 `entity=cpu|memory|io`。内存和 I/O 也支持将对应指标名中的 `some` 改为 `full`。接口用整数基点返回占比，例如 `1234` 对应 `12.34%`。升级采集端、API 和控制台后，新读数沿用现有主机历史存储。

磁盘历史还可查询 `disk_read_ops`、`disk_write_ops`、`disk_read_latency`、`disk_write_latency` 与 `disk_busy`。完成次数按每秒计，平均读写耗时用微秒保存并在控制台显示毫秒。采样间隔没有完成 I/O 时，耗时保持缺测。忙碌占比使用块设备的累计 I/O 时间估算并用基点表示。历史聚合对有效采样值取平均。网卡支持 `network_receive_packets`、`network_transmit_packets`、`network_receive_errors` 与 `network_transmit_errors`，按每秒计。先升级 API 和控制台，再升级采集端。旧采样的新增字段保持缺测。 [Linux 块设备统计](https://docs.kernel.org/admin-guide/iostats.html) · [Linux 网卡统计](https://docs.kernel.org/networking/statistics.html)

系统服务历史按时间桶展示最后一次状态、有效样本数、失败样本数和观测状态分布。`service_state` 查询响应的 `state_counts` 记录每种已观测状态的出现次数。服务先失败、不可用或未知，随后在同一时间桶内恢复时，中间状态仍可查。缺测不计入状态分布，无观测的时间桶不会补样。这些计数来自采样，无法确定两次采样之间的状态转换或停机时长。

同一探针从已加载的 systemd 服务读取 `NRestarts`。主机历史的「自动重启计数」展示每个时间桶内观测到的最高计数，可发现已经恢复的服务曾经自动重启。该值来自服务管理器，可能归零，查询不计算区间重启次数。有效的零计数会显示为零，旧连接器、缺失属性和不可用单元保留缺测。接口查询使用 `metric=service_restarts&entity=<服务名>`。先更新 API 和控制台，再更新采集端，沿用现有历史表。 [systemd 服务属性](https://www.freedesktop.org/software/systemd/man/250/org.freedesktop.systemd1.html)

### 查看 Linux 进程

在站点私有配置的 `linux_host` 中添加 `"processes": ["k3s", "containerd"]`，重启连接器并等待下一次完整上报。在连接器快照打开「Linux 进程」，可按 PID 或进程名筛选，按 CPU、常驻内存或 PID 排序。配置最多包含八个不同名称，按 Linux 内核进程名精确匹配，名称最长 15 个 ASCII 字符。删除该配置后，下一次完整上报会清除进程面板的数据。

采集器在两次采样间根据 PID 和进程启动时钟计数核对连续性，再计算进程 CPU 毫核数，1000 毫核等于单个 CPU 核。新启动、PID 已重用或计数不可用的进程显示 CPU 缺测。RSS 是 Linux 提供的常驻内存估计。采集器只发送订阅名称、PID、启动标识、状态、线程数、CPU 和 RSS。命令行、环境变量、文件路径和用户身份不会进入快照。[Linux 进程采样字段](https://man7.org/linux/man-pages/man5/proc_pid_stat.5.html)

每次采样最多扫描 4096 个 `/proc` 条目，超出读取预算时标记为部分采样。超过 32 个匹配进程时，优先保留最多 16 个 CPU 用量最高的进程，其余名额按 RSS 填充。项目成员通过现有快照读取权限查看当前数据。进程明细仅存在于最新快照，主机历史继续保留原有聚合指标。

#### 审批式优雅终止

在 `linux_host.terminable_processes` 登记明确允许终止的对象，例如 `[{"name":"site-worker","executable":"/usr/local/libexec/site-worker","uid":1001}]`。名称须已列入 `processes`，可执行文件须由 root 持有、可执行且无组或全局写权限。使用具备 Linux pidfd 和 Go 1.26 支持的站点连接器，配置 `operation_workers` 与持久化的 `operation_journal`。进程的实际可执行文件和 UID 匹配后，项目管理员可在进程面板申请优雅终止，由另一位成员审批。 [Linux pidfd](https://man7.org/linux/man-pages/man2/pidfd_open.2.html)

平台在提交、审批和写入授权时核对 90 秒内的完整快照。连接器绑定主机、开机标识、PID、启动时钟和可执行文件身份，并在授权前后复核。只有通过 pidfd 向该进程发送一次 SIGTERM。回执核对原进程是否退出，超时后的接管只读核验原进程，仍存在时保留待对账状态。 [Linux pidfd 信号语义](https://man7.org/linux/man-pages/man2/pidfd_send_signal.2.html)

### 查看 Linux 磁盘与挂载

升级 API、控制台和连接器后，在已有 `linux_host.disks` 或 `linux_host.filesystems` 配置的连接器快照中打开「Linux 磁盘与挂载」。块设备表显示设备号、容量、分区、只读状态和可读到的逻辑块大小。连接器按每个磁盘最多 32 个分区上报。设备不可读时保留已配置的名称以及缺测状态。

挂载表使用站点配置的别名，显示文件系统类型、访问模式和可用容量。盘点按设备号关联已观测的磁盘或分区。多层存储未产生直接匹配时显示设备号。未挂载、叠加挂载无法判定、以及采样期间挂载变化分别按该时点的实际可观测状态显示。原始挂载路径、挂载源字符串和磁盘序列号留在现场。拓扑仅保留于最新快照，原有容量和磁盘吞吐历史沿用当前保留窗口。[Linux 块设备接口](https://docs.kernel.org/6.0/admin-guide/abi-stable.html) · [Linux 挂载信息](https://man7.org/linux/man-pages/man5/proc_pid_mountinfo.5.html)

#### 已登记 ext4 数据卷的挂载审批

在 `linux_host.filesystems` 中登记 `/mnt/` 下的目标目录和别名。在 `linux_host.managed_mounts` 为该别名登记 `name`、`device`、`uuid` 和 `read_only`，并配置 `operation_workers` 与持久化的 `operation_journal`。推荐使用 `/dev/disk/by-uuid/` 中的设备路径。目录和父级由 root 管理，挂载前目标目录须为空。项目管理员从「Linux 磁盘与挂载」发起操作，另一位有审批权限的成员在应用交付中审批。

执行前核对主机、开机与挂载命名空间、ext4 卷 UUID、设备身份以及挂载点。挂载启用 `nodev,nosuid,noexec`，`read_only` 为 `true` 时以只读方式打开文件系统并跳过日志回放。已在同一命名空间挂至其他位置的卷、有子挂载的目标及忙卷均会阻止相关操作。卸载保留普通内核忙碌检查。回执丢失后，连接器只读核验新状态。[Linux 挂载选项](https://man7.org/linux/man-pages/man8/mount.8.html) · [ext4 超级块](https://docs.kernel.org/next/filesystems/ext4/super.html)

即时挂载变更作用于连接器所在的挂载命名空间。站点可以为指定的现有 ext4 数据卷设置 `manage_boot: true`，在同一面板独立审批启用或取消开机挂载。该选项要求连接器在目标 Linux 主机上运行，系统的 `/dev/disk/by-uuid/` 指向已登记设备，且挂载路径使用可移植的字母、数字、点、连字符和下划线。启用前应确认目标没有由 systemd 单元或其他工具单独管理。开机配置以设备 UUID 写入 `/etc/fstab`，附带 `nofail` 和 systemd 设备等待上限，保留实时挂载状态。连接器不会触发重启或重新加载 systemd。 [fstab 配置格式](https://man7.org/linux/man-pages/man5/fstab.5.html) · [systemd 挂载选项](https://www.freedesktop.org/software/systemd/man/latest/systemd.mount.html)

启用和取消都读取现有配置并核对审批摘要。已有条目与目标路径、子路径或卷身份冲突，配置文件经过修改，或者原文件带扩展属性时，操作会被拒绝。取消只删除与当前卷配置完全匹配的托管行。站点维护窗口内应避免与配置管理工具并行修改该文件。回执丢失时只读复核托管行。

#### 已挂载 ext4 文件系统的在线扩容

设置 `manage_growth: true` 可对明确登记的读写 ext4 数据卷启用在线扩容。站点先备份数据，再扩大底层块设备，并让 Linux 识别到设备的新容量。控制台仅在 `amd64` 和 `arm64` Linux 连接器确认已挂载卷有可用空间时提供申请入口。计划预览展示扩容前容量和目标容量，二者均采用 ext4 块计数计算。设备最后不足一个文件系统块的空间不纳入目标容量。带错误状态、启用 bigalloc 或未启用日志的卷不会生成扩容计划。 [ext4 超级块定义](https://docs.kernel.org/filesystems/ext4/super.html)

独立审批后，连接器再次核对卷身份、设备容量、当前文件系统容量和挂载代次，以打开的挂载目录描述符调用 Linux 的扩容接口。成功须读回同一挂载及确切目标容量，回执丢失时只读对账。容量采样按 Linux 文件系统统计口径显示，可用容量会受保留块及文件系统元数据影响。分区与文件系统分别审批。逻辑卷、底层块设备和格式化由站点现有流程管理。 [Linux ext4 扩容接口](https://github.com/torvalds/linux/blob/master/include/uapi/linux/ext4.h)


#### GPT 数据盘的分区扩容

对 GPT 磁盘上的 Linux 数据分区，在已登记 ext4 卷的 `partition_growth` 中填写父盘 `disk` 与小写磁盘 GUID `table_uuid`。父盘须可写。执行前应卸载整盘上的挂载并停用关联的 swap 和设备映射。站点须提供 util-linux 的 `/usr/sbin/sfdisk`，已验证版本为 2.39.3。审批前确认近期备份。`disk` 建议使用稳定的 `/dev/disk/by-id/` 路径。 [sfdisk 操作参考](https://man7.org/linux/man-pages/man8/sfdisk.8.html)

在 `linux_host.managed_mounts` 的目标数据卷条目下增加以下配置。

```json
"partition_growth": {
  "disk": "/dev/disk/by-id/your-data-disk",
  "table_uuid": "8345d117-e73f-44e9-8216-babe450f0624"
}
```

计划将下一分区的起点或 GPT 尾部保留区作为上限，只使用目标分区紧邻的空闲区。分区起始扇区、类型、名称、属性与 UUID 保持原状，扩容后的结束边界按 1 MiB 对齐。连接器在独立审批后复核整张 GPT 表、挂载与占用、磁盘容量和内核分区几何信息，并通过已打开的父盘描述符更新目标条目。执行时使用磁盘锁，维护期间应避免并行运行分区工具。容量发生变化时先重新采集并审批。

成功回执要求写回 GPT 后，内核识别到目标分区与批准容量，其他分区的元数据和大小均与计划相符，备份 GPT 头也位于父盘末尾。写入后发生异常时进入只读对账，不自动重发写入。分区扩容完成后，可挂载该卷并单独申请文件系统在线扩容。混合 MBR 和整盘迁移仍由站点现有流程处理。

##### 同盘文件系统保持挂载时扩容

对由一个 Linux 节点独占管理的 GPT 磁盘，可在已登记卷的 `partition_growth` 中设置 `"online": true`。在线审批适用于 amd64 和 arm64。目标可以是已在登记路径读写挂载的 ext4 卷，同盘其他分区可继续挂载。连接器会核对整盘分区信息，目标或父盘被设备映射或 swap 占用时拒绝写入。多个节点共享的 LUN 需要站点协调，维护窗口内仍应避免其他工具并行修改分区表。

在线模式先写入并同步 GPT，读回确认邻接分区、目标起始位置和批准容量，再用 Linux 的 `BLKPG_RESIZE_PARTITION` 只刷新目标分区。若只写入 GPT，原操作保持待对账，连接器不会自动重发。两处容量一致后，才能使用新增的分区空间扩展 ext4。 [Linux 分区更新接口](https://github.com/torvalds/linux/blob/master/include/uapi/linux/blkpg.h)

##### 恢复 GPT 与内核容量不一致

当主、备 GPT 及分区条目通过校验，目标起点和其他分区与 Linux 一致，且只有目标内核容量落后时，「Linux 磁盘与挂载」会显示「申请刷新内核分区容量」。计划列出当前内核容量和已验证的 GPT 容量。若上一操作仍待对账，恢复单可先申请，须由另一位有项目管理权限的成员关闭已过期的上一操作后，连接器才能领取。恢复单同样须独立审批。

刷新操作只更新目标分区的内核容量，并校验 GPT 内容和相邻分区均未发生变化。主、备 GPT 不匹配、分区起点变化或磁盘上的容量小于内核容量时，控制台不会生成恢复计划。刷新成功后可按常规流程单独申请 ext4 扩容。

#### 已挂载 LVM 线性逻辑卷扩容

在 `linux_host.managed_mounts` 的目标卷条目中登记 `logical_growth`。该对象包括卷组名称 `group` 和 UUID `group_uuid`、逻辑卷名称 `volume` 和 UUID `volume_uuid`、卷组的全部物理卷路径 `physical_devices` 以及绝对目标容量 `target_bytes`。每个卷组最多登记八个物理卷，建议使用稳定的设备路径。目标容量须按卷组 extent 对齐，目标卷须为已激活且在登记路径读写挂载的 ext4 线性卷。站点需安装 LVM2，默认执行 `/usr/sbin/lvm`，已验证版本为 2.03.16。采用其他安装路径时，可由站点管理员在 `executable` 中配置可信的绝对路径。

连接器把卷组元数据版本、物理卷身份、extent 及可用数量绑定到审批计划。执行时只对登记的物理设备调用 `lvextend`，使用绝对 extent 数并启用 LVM 元数据备份。维护窗口内应避免其他工具并行重命名、重新分配或扩展卷。执行后须核对同一个逻辑卷及批准的内核容量，异常回执只读对账。逻辑卷扩容后，文件系统扩容另行申请。该入口适用于本机线性卷，thin pool、镜像和集群锁卷组有各自的分配和故障语义。 [LVM 扩容命令说明](https://man7.org/linux/man-pages/man8/lvextend.8.html)

##### 将底层设备新增空间纳入物理卷

如需管理 LVM 物理卷扩容，在 `logical_growth` 中增加 `physical_growth`，其中 `device` 必须与 `physical_devices` 中的一条路径相同，`uuid` 为该 PV 的 LVM UUID。站点须先扩大底层设备。控制台显示当前和审批目标的 **PV 可分配总容量**，以完整 extent 计算。仅为可分配、具有一份元数据副本且未额外预留引导区的物理卷生成计划。目标 ext4 逻辑卷可保持读写挂载。

连接器核对设备容量、PV 身份、已分配 extent 与卷组版本，以审批时的设备容量调用 `pvresize` 并启用 LVM 元数据备份。读回时须确认批准的 extent 数、PV 身份和已有分配相符。执行期间应避免并行调整同一设备和卷组。成功后新增空间进入卷组，逻辑卷和 ext4 仍分别审批扩容。 [LVM 物理卷容量命令](https://man7.org/linux/man-pages/man8/pvresize.8.html)

##### 管理已初始化物理卷的卷组成员关系

在 `logical_growth.physical_devices` 中登记目标卷组的现有全部物理卷，以及一个由站点管理的候选物理卷。通过 `logical_growth.physical_membership` 的 `device`、`uuid` 和 `desired` 指定候选设备、PV 的 LVM UUID 和目标成员状态。`desired` 为 `attached` 时，控制台可申请将独立的已初始化 PV 加入卷组。`desired` 为 `detached` 时，只能申请移出尚未分配 extent 且没有挂载、swap 或其他设备映射占用的成员。逻辑卷可保持挂载。

接入和移出分别审批，连接器执行前复核设备容量、成员身份、卷组元数据版本和已分配 extent。接入时使用指定设备，移出时保留其 LVM 标签。执行后复核成员关系和原逻辑卷，回执丢失时只读对账。维护期间应避免并行对同一卷组进行分配、重命名或接入操作。 [添加卷组成员](https://man7.org/linux/man-pages/man8/vgextend.8.html) · [移出卷组成员](https://man7.org/linux/man-pages/man8/vgreduce.8.html)

##### 初始化候选整盘

对已确认可初始化的整盘，将 `physical_membership.device` 配为 `/dev/disk/by-id/` 下的稳定路径，并在该配置中设置 `"desired": "attached"` 和 `"initialize": true`。提前在 `uuid` 中准备本机唯一的 LVM PV UUID。站点须提供 LVM2 和 util-linux 的 `/usr/sbin/wipefs`。控制台为至少 16 MiB、可写、没有内核分区和占用的设备提供初始化计划。签名探测必须为空，设备首尾各 4 MiB 必须为零。站点仍需在申请前确认设备归属及数据留存要求。 [wipefs 签名探测](https://man7.org/linux/man-pages/man8/wipefs.8.html)

连接器把容量、内核设备代次和准备写入的 UUID 绑定到审批计划。写入前重新检查签名与占用，以普通 `pvcreate` 写入指定 UUID。读回确认该设备只有 LVM 签名，且对应尚未加入卷组的 PV。初始化成功后，按独立审批申请加入卷组。遇到已有签名或身份漂移时，操作会停止。 [LVM 物理卷初始化](https://man7.org/linux/man-pages/man8/pvcreate.8.html)


##### 创建和退役独立 LVM 卷组

在 `linux_host.managed_volume_groups` 中登记卷组名称、期望状态、物理区段大小和全部成员。该配置可独立于 `filesystems` 使用。例如，在 `linux_host` 对象中增加以下字段。

```json
{
  "managed_volume_groups": [
    {
      "name": "site-data",
      "desired": "present",
      "extent_bytes": 4194304,
      "devices": [
        {
          "path": "/dev/disk/by-id/wwn-0x5000000000000001",
          "uuid": "AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG"
        }
      ]
    }
  ]
}
```

创建使用站点已初始化、未入组、可写且未被占用的 PV。检查可见卷组中的同名冲突，并将设备数量、总字节数、物理区段大小及 PV 身份绑定到审批计划。站点可以用 `vgs -o vg_name,vg_uuid,vg_extent_size,pv_count,lv_count` 获取实测卷组信息。退役时将 `desired` 改为 `absent`，增加目标卷组的 `uuid`，并保留它的全部成员及物理区段大小。卷组有逻辑卷、已分配的 extent、缺失成员或占用时，停止退役。

控制台中的创建和退役分别审批。连接器在授权前后核验设备及卷组状态。退役命令按 UUID、成员数及零逻辑卷筛选，并保留 PV 标签。回执丢失时只读核对卷组和 PV 身份。维护期间应避免其他进程或主机修改同一组块设备与 LVM 元数据。 [LVM 创建卷组](https://man7.org/linux/man-pages/man8/vgcreate.8.html) · [LVM 退役卷组](https://man7.org/linux/man-pages/man8/vgremove.8.html)

##### 在现有 LVM 精简池创建逻辑卷

在上面的 `managed_volume_groups` 卷组项中保留 `desired: present`，增加卷组的实际 `uuid`，并登记要创建的逻辑卷。站点可用 `lvs -o lv_name,lv_uuid,segtype,zero,data_percent,metadata_percent` 检查精简池。

```json
{
  "thin_volumes": [
    {
      "name": "tenant-data",
      "pool": "site-pool",
      "pool_uuid": "AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG",
      "size_bytes": 16777216
    }
  ]
}
```

虚拟容量须是卷组物理区段大小的整数倍。连接器要求池已激活、可写、启用块清零且健康。已用数据和元数据分别低于 80%，同池所有精简卷的虚拟容量加上本次申请不得超过池数据容量。控制台显示可申请、已存在、创建受阻或不可用。批准后如池状态或卷组元数据变化，须重新生成计划。

创建操作绑定卷组、物理卷、精简池和虚拟容量。新逻辑卷保持未激活，并设置跳过自动激活。连接器通过审批摘要标签和实际卷信息只读对账。激活、文件系统初始化和挂载分别通过后续运维流程处理。日常操作期间应避免站点外部程序修改同一精简池。 [LVM 逻辑卷创建](https://www.man7.org/linux/man-pages/man8/lvcreate.8.html)

##### 扩展现有 LVM 精简池

在 `managed_volume_groups` 中登记卷组 UUID、物理卷和 `thin_pools`。每个精简池配置填写它的实际 UUID、数据区和元数据区的**绝对目标容量**，单位为字节。

```json
{
  "thin_pools": [
    {
      "name": "site-pool",
      "uuid": "AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG",
      "data_bytes": 201326592,
      "metadata_bytes": 16777216
    }
  ]
}
```

目标须按卷组物理区段对齐，元数据目标范围为 2 MiB 至 15 GiB。可以同时扩展两部分，也可以只扩展其中一部分。连接器为已激活、健康、还有可用数据与元数据空间，并且两块组成卷均为线性的本地精简池提供计划。卷组可用空间须覆盖本次增长和可能需要扩展的备用元数据卷。

审批后，连接器重新核对池身份、物理卷和卷组元数据版本，只对已登记设备调用 `lvextend`，并启用 LVM 元数据备份。执行后和回执丢失时，会核验池、数据卷和元数据卷的 UUID、内核设备关联及容量。若仍需扩容，按最新状态生成新计划。应在空间耗尽前扩容，池已故障时按站点的离线修复流程处理。 [LVM 精简池扩容说明](https://man7.org/linux/man-pages/man7/lvmthin.7.html)

##### 在已登记卷组中创建 LVM 精简池

在具有实际 `uuid` 且 `desired: present` 的 `managed_volume_groups` 卷组下加入 `thin_pools`。创建配置通过块大小声明新池，待创建的池无需预填 UUID。

```json
{
  "thin_pools": [
    {
      "name": "site-pool",
      "data_bytes": 134217728,
      "metadata_bytes": 8388608,
      "chunk_bytes": 131072
    }
  ]
}
```

容量须按卷组物理区段对齐，元数据区范围为 2 MiB 至 15 GiB。块大小以 64 KiB 为步长，范围为 64 KiB 至 1 GiB，数据区还须包含整数个块。连接器预留数据区、元数据区和额外一份同等容量的备用元数据空间。同名卷、空间不足或卷组元数据变化会阻止执行。

创建使用已登记的物理设备，启用新池和块清零，并保留备用元数据卷。执行后核验实际容量、块大小、内核映射和审批标签。控制台显示新池 UUID，可将其填入同一池配置的 `uuid`，删除 `chunk_bytes`，再按扩容流程管理；拟创建精简逻辑卷时也可将该 UUID 填入 `thin_volumes[].pool_uuid`。 [LVM 精简池创建](https://man7.org/linux/man-pages/man7/lvmthin.7.html)

##### 退役空 LVM 精简池

在已登记池的 `thin_pools` 配置项中增加 `"retire": true`，保留池 UUID，填写当前数据区和元数据区容量。先迁移数据并按站点流程移除所有精简逻辑卷与快照，删除该池在 `thin_volumes` 中的创建配置，再由站点管理员停用池。控制台仅在池及组成卷均已停用、没有逻辑卷引用、并且实际容量与配置吻合时提供退役计划。

退役须独立审批。连接器绑定池、数据卷、元数据卷 UUID 和卷组元数据版本，重新核验后调用 `lvremove`。原生筛选条件也会核验卷组版本、池 UUID 及内核未激活状态，操作不自动确认提示。执行后核对池及两个组成卷已消失，待补发回执时按同一身份只读对账。同名的替换池会使旧操作停止。

退役释放数据卷和元数据卷所占空间，其他池沿用卷组级备用元数据卷的原生 LVM 管理规则。LVM 配置备份无法恢复已退役池中的数据。 [LVM 精简池删除语义](https://man7.org/linux/man-pages/man7/lvmthin.7.html)

##### 创建只读 LVM 精简卷快照

在已登记且以 UUID 固定身份的卷组配置中加入 `thin_snapshots`，指定快照名、精简池及源卷。连接器会从 LVM 读取源卷的实际虚拟容量，并绑定到审批计划。

```json
{
  "thin_snapshots": [
    {
      "name": "data-before-change",
      "pool": "site-pool",
      "pool_uuid": "AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG",
      "origin": "tenant-data",
      "origin_uuid": "BBBBBB-bbbb-cccc-dddd-eeee-ffff-GGGGGG"
    }
  ]
}
```

创建需要同一池中的有效精简源卷，池须已激活、健康且启用块清零，数据和元数据使用率均低于 80%。快照的虚拟容量计入池的容量预算，避免持续修改源卷后产生超配。同名卷存在或源卷容量、卷组版本发生变化时，需重新核对计划。

快照按只读方式创建，保持未激活并跳过自动激活。回执或只读对账核对池、源卷、虚拟容量、快照权限与审批摘要标签。源卷保留原状态并可继续使用。需要应用一致性时，应在申请和执行窗口内协调应用停写或执行应用自身的快照前处理。现场读取可按站点流程显式激活快照。 [LVM 精简快照语义](https://man7.org/linux/man-pages/man7/lvmthin.7.html)

##### 将 LVM 快照恢复到新卷

在卷组的 `thin_snapshots` 配置中用 `restore: true` 声明独立恢复卷。填写未使用的目标卷名，以及源快照和精简池的名称与 UUID。可用 `lvs -o lv_name,lv_uuid,origin,pool_lv,lv_attr` 获取实测信息。

```json
{
  "thin_snapshots": [
    {
      "name": "recovered-data",
      "pool": "site-pool",
      "pool_uuid": "AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG",
      "origin": "data-before-change",
      "origin_uuid": "BBBBBB-bbbb-cccc-dddd-eeee-ffff-GGGGGG",
      "restore": true
    }
  ]
}
```

控制台在 **LVM 快照恢复** 中显示恢复申请。要求源卷是同一精简池中按 UUID 登记的只读精简恢复点，并沿用精简快照的虚拟容量预算。原卷删除后，只要快照仍可用，就可从该快照恢复。审批和执行绑定源快照身份、池身份、目标名、虚拟容量以及卷组元数据版本。

执行在同一精简池创建新的可写卷并跳过自动激活。回执核对实际源快照、容量、可写权限和审批标签。站点管理员可在独立挂载点核验恢复卷，再按业务切换流程使用。原卷和源快照可继续访问。池故障或跨池迁移使用独立备份和恢复流程。 [LVM 精简快照](https://man7.org/linux/man-pages/man7/lvmthin.7.html)

##### 设置 LVM 快照保留期与到期退役

在已登记卷组中配置 `thin_snapshot_retention`，用快照和精简池的实际 UUID 固定范围。保留期限使用秒级 RFC 3339 时间，审批计划统一显示为 UTC。登记退役前，应将该快照移出创建配置，并移除引用它的恢复申请配置。

```json
{
  "thin_snapshot_retention": [
    {
      "name": "data-before-change",
      "uuid": "BBBBBB-bbbb-cccc-dddd-eeee-ffff-GGGGGG",
      "pool": "site-pool",
      "pool_uuid": "AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG",
      "retain_until": "2027-01-01T00:00:00Z"
    }
  ]
}
```

保留期内控制台显示保护状态。到期后，只有已停用且没有下游快照或恢复卷引用的只读快照可以申请退役。延长保留期会使旧计划失效。中央数据库时钟和站点执行前都核对审批期限。执行使用限定卷组版本、UUID 和未激活状态的 LVM 筛选，删除后只读核对快照身份已消失。

退役不可通过卷组配置备份恢复。需要长期保存的恢复点应按业务需要单独备份。 [LVM 精简快照与删除](https://man7.org/linux/man-pages/man7/lvmthin.7.html)

##### 从只读 LVM 快照恢复到同卷组的另一个精简池

在已登记的卷组中配置 `cross_pool_restores`。登记实际快照及两个精简池的 UUID，并选一个未使用的目标卷名。源快照需由站点管理员只读激活。目标池需已激活、可写且启用块清零，当前数据与元数据用量均低于 80%，虚拟容量预算需覆盖整个恢复卷。

```json
{
  "cross_pool_restores": [
    {
      "name": "data-restored",
      "source": "data-before-change",
      "source_uuid": "AAAAAA-bbbb-cccc-dddd-eeee-ffff-GGGGGG",
      "source_pool": "site-pool",
      "source_pool_uuid": "BBBBBB-bbbb-cccc-dddd-eeee-ffff-GGGGGG",
      "target_pool": "recovery-pool",
      "target_pool_uuid": "CCCCCC-bbbb-cccc-dddd-eeee-ffff-GGGGGG"
    }
  ]
}
```

在主机存储工作台预览源快照、目标池和容量，再提交独立审批。连接器在可续租的两小时执行窗口内创建独立的精简卷，跳过全零的复制块，写入后同步并对全卷读回校验。完成时目标卷处于停用状态，自动激活保持关闭，可由站点管理员按交付流程启用。

如果任务在创建目标卷后中断，保留该卷供核对。没有完成证据时控制台显示复制未完成。后续恢复可申请新的目标卷，原目标卷按现场流程单独处置。

##### 在同一主机跨卷组恢复 LVM 快照

将源和目标卷组分别登记为 `present`，填写各自卷组和物理卷 UUID。恢复申请放入目标卷组的 `cross_pool_restores`。在上述配置项中额外填写源卷组信息。

```json
{
  "source_group": "backup-vg",
  "source_group_uuid": "DDDDDD-bbbb-cccc-dddd-eeee-ffff-GGGGGG"
}
```

两个卷组可以使用相同的池名。连接器以各自的设备范围读取池和快照，按设备顺序锁定两组物理卷，写入前重新核验两个卷组的状态。若源卷组正在计划退役相关池或快照，配置校验会拒绝恢复申请。复制校验完成后，目标读回和操作对账可独立于源卷组进行。该流程适用于同一连接器主机上的本地卷组。
