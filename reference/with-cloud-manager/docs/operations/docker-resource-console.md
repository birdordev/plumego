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

在「资源 → 容器运维」选择连接器、Docker 和「Docker 资源」。管理员可以申请按固定摘要拉取或移除镜像、创建或移除桥接网络，以及创建或移除本地命名卷。预检显示实际的资源引用和移除前的对象身份，网络计划显示是否启用内部模式。由另一位项目审批人批准后，连接器核对最新目录、引擎身份和现场基线，再获取写入授权并重新读回目标。成功回执记录资源已经存在或移除。回执丢失后按原批准计划只读核对。

网络和卷移除要求资源具有该 Docker 配置写入的归属标签。镜像有其他仓库引用、普通标签，或者资源仍被运行中、已停止、尚未启动的容器引用时，预检会拒绝移除。移除使用 Docker 的普通保护机制，镜像操作保留其父层。请将同一个引擎的受管资源交给同一连接器，并在维护时协调其他直接访问引擎的写入者。专用仓库认证的配置属于独立功能，当前拉取适用于引擎可直接访问的仓库。 [镜像摘要拉取](https://docs.docker.com/reference/api/engine/version/v1.57/operations/ImageCreate/) · [镜像删除参数](https://docs.docker.com/reference/api/engine/version/v1.57/operations/ImageDelete/)

在隔离 Docker 引擎中，将 `CMP_TEST_DOCKER_RESOURCE_PROFILE` 指向包含 `application` 镜像、`private` 网络和 `data` 卷的一次性配置，运行 `go test ./app/localruntime -run '^TestLiveDockerResources$' -v`。测试覆盖六项操作、拒绝派发、只读对账和已创建容器引用拦截。
