# Docker 镜像、网络与卷审批

Docker Engine 和 Colima 的 Docker 后端使用站点登记的 Unix socket。运行 `site-delivery container-engine-id -engine-runtime docker -engine-socket "$socket"` 核对引擎身份。将下列资源配置保存为站点私有 JSON 文件，加入连接器的 `docker_resource_profiles`，并启用 `operation_workers` 和持久化 `operation_journal`。对单个引擎使用一个资源配置，每个连接器最多登记八个配置，每个配置最多登记 32 项。部署时先应用迁移 `0426_local_docker_resource_preflights`，再更新 API、告警控制器、控制台和连接器。

```json
{
  "name": "site-docker",
  "socket": "/var/run/docker.sock",
  "engine_id": "<verified Docker engine ID>",
  "images": {
    "app": "registry.example.com/team/app@sha256:<64-character-digest>"
  },
  "networks": {
    "backend": { "name": "site-backend", "internal": true }
  },
  "volumes": {
    "data": "site-app-data"
  }
}
```

在「容器管理 → 容器运维」选择连接器、Docker 和「Docker 资源」。管理员可以申请按固定摘要拉取或移除镜像、创建或移除桥接网络，以及创建或移除本地命名卷。预检显示实际的资源引用和移除前的对象身份，网络计划显示是否启用内部模式。由另一位项目审批人批准后，连接器核对最新目录、引擎身份和现场基线，再获取写入授权并重新读回目标。成功回执记录资源已经存在或移除。回执丢失后按原批准计划只读核对。

网络和卷移除要求资源具有该 Docker 配置写入的归属标签。镜像有其他仓库引用、普通标签，或者资源仍被运行中、已停止、尚未启动的容器引用时，预检会拒绝移除。移除使用 Docker 的普通保护机制，镜像操作保留其父层。请将同一个引擎的受管资源交给同一连接器，并在维护时协调其他直接访问引擎的写入者。[镜像摘要拉取](https://docs.docker.com/reference/api/engine/version/v1.57/operations/ImageCreate/) · [镜像删除参数](https://docs.docker.com/reference/api/engine/version/v1.57/operations/ImageDelete/)

在隔离 Docker 引擎中，将 `CMP_TEST_DOCKER_RESOURCE_PROFILE` 指向包含 `application` 镜像、`private` 网络和 `data` 卷的一次性配置，运行 `go test ./app/localruntime -run '^TestLiveDockerResources$' -v`。测试覆盖六项操作、拒绝派发、只读对账和已创建容器引用拦截。

## Rootless Podman 资源验收

准备独立的 rootless Podman 引擎及其 Unix socket，以该引擎所属的非特权用户运行连接器。使用 `site-delivery container-engine-id -engine-runtime podman -engine-socket "$socket"` 获取配置所需的 `engine_id`，并将该资源配置登记在连接器的 `podman_resource_profiles`。镜像使用验证环境可访问的固定仓库摘要。

将 `CMP_TEST_PODMAN_RESOURCE_PROFILE` 指向包含 `application` 镜像、`private` 网络和 `data` 卷的一次性配置，在云管模块运行 `go test ./app/localruntime -run '^TestLiveRootlessPodmanResources$' -v`。测试通过原生 API 验证引擎的 rootless 状态，覆盖六项操作、拒绝派发、未启动容器的引用保护和丢失回执后的只读对账。删除发出后，原计划仍绑定已批准的删除前基线；连接器确认目标已不存在才补报成功。配置或引擎身份变更会阻止对账。


## 私有镜像仓库认证

Docker 和 Podman 的镜像、网络与卷 profile 都支持 `registry_credentials`。在需要认证的 profile 中加入仓库地址与站点凭据文件的映射。

```json
{
  "registry_credentials": {
    "registry.example.com": "/etc/cloud-manager/registries/registry.example.com.json"
  }
}
```

将对应文件保存为连接器账号私有的普通文件，权限设为 `0600`，所在目录仅允许经授权的站点管理员写入。文件使用以下结构。仓库要求访问令牌时，将仅具备拉取权限的令牌填入 `password`。

```json
{
  "registry": "registry.example.com",
  "username": "<site-pull-user>",
  "password": "<site-pull-password-or-token>"
}
```

`images` 中的镜像须填写与绑定一致的完整仓库地址及摘要。使用非默认端口时，在镜像、映射键和文件的 `registry` 中填写相同的 `host:port`。Docker Hub 使用显式的 `docker.io` 或 `index.docker.io` 前缀。审批预览显示仓库地址，凭据文件位置、账号与口令保留在站点。预检核对文件及地址绑定，有效凭据由引擎在实际拉取时验证。缺失、不可读或错配的文件会拒绝执行。公开仓库可沿用已有配置。 [Docker 仓库地址](https://docs.docker.com/reference/cli/docker/login/) · [Podman 兼容 API](https://docs.podman.io/en/v3.0/_static/api-static.html)

同一路径下原子替换凭据文件即可轮换，等待执行的批准计划继续使用同一仓库绑定。执行器完成写入授权与目标复核后，在发出拉取请求前读取凭据文件。文件已撤下时，拉取会在派发前中止。已获授权并拉取成功的操作仍可通过本地引擎只读核对。更改仓库地址或凭据文件路径后需重新预检和审批。站点管理员负责配置引擎对仓库的 TLS 信任和镜像代理。请为携带凭据的仓库使用受信的 HTTPS 连接。

在隔离的 rootless Podman 引擎上，将 `CMP_TEST_PODMAN_PRIVATE_RESOURCE_PROFILE` 指向一次性资源配置，使用 `application` 登记未缓存的私有镜像摘要，并绑定有效的 HTTPS 仓库凭据。运行 `go test ./app/localruntime -run '^TestLiveRootlessPodmanRegistryRotation$' -v`，验证错误凭据、授权期间轮换和撤下凭据、只读补报及 Compose 镜像准备。验收使用同一引擎拉取及移除该测试镜像。

独立镜像拉取与 Compose 发布可复用站点登记的命名仓库配置。 [统一镜像仓库配置](registry-settings.md) · [Compose 私有仓库](compose-registry-credentials.md)
