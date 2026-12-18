# 统一镜像仓库配置

在站点连接器配置中通过 `registry_profiles` 登记命名仓库。每个配置指定镜像仓库地址和一份仅站点连接器账号可读的凭据文件。

```json
{
  "registry_profiles": {
    "site-images": {
      "registry": "registry.example.com:5443",
      "credential_file": "/etc/cloud-manager/registries/site-images.json"
    }
  }
}
```

在 Docker 或 Podman 的镜像资源 profile 中，或在 `compose_catalog` 的版本条目中，添加 `"registry_refs": ["site-images"]`。镜像完整引用须使用同一个仓库地址和端口。每个连接器最多登记 16 个命名仓库。可用不同命名配置为同一仓库设置不同的拉取账号，单个引擎资源配置或模板版本对同一个仓库只允许绑定一份凭据。逐资源 `registry_credentials` 仍可使用。同一消费者引用多个配置时，重复绑定会被拒绝。 [凭据文件格式和轮换](docker-resource-console.md#私有镜像仓库认证) · [Compose 模板配置](compose-registry-credentials.md)

控制台在「容器管理 → 容器运维 → 镜像仓库设置」显示当前连接器的命名仓库、凭据文件检查结果、最近观测时间以及实际引用它的 Docker、Podman 和 Compose 版本。文件检查覆盖权限、格式和地址绑定。仓库的远端认证在获批拉取时执行。修改配置或文件路径后重启站点连接器发布新目录，原路径原子替换凭据可直接轮换。控制台与审计记录只接收仓库地址、命名配置和消费者标识。

## 暂停和恢复审批拉取

项目管理员可按连接器和仓库地址暂停平台管理的认证拉取。更新携带当前策略版本，并发修改后需刷新再操作。暂停限制新的审批、执行授权和续租，覆盖独立镜像操作和有待拉取镜像的 Compose 操作。已经发往引擎的请求可能仍在处理，运行中的容器与已下载镜像可继续使用。恢复策略后，仍须经原有预检和独立审批流程取得执行授权。已停止的执行需新建预检。Docker Hub 的 `docker.io` 和 `index.docker.io` 共用暂停策略。

部署时应用迁移 `0427_local_registry_policy`，然后更新 API、控制台和站点连接器。读取和更新策略使用已有项目权限和会话校验。暂停和恢复均写入项目审计。
