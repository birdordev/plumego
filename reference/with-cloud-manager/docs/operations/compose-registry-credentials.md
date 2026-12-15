# Compose 模板拉取私有镜像

为连接器的 `compose_catalog` 条目配置 `registry_credentials`，可在批准安装、重建或回滚后拉取目标引擎缺失的固定摘要镜像。Docker 和 Podman 使用同一配置。模板主服务、数据库和 PHP 的镜像均可按各自的仓库绑定凭据。

```json
{
  "compose_catalog": [
    {
      "bundle": "/srv/cloud-manager/releases/shop--v2/bundle.json",
      "actions": ["install", "recreate", "rollback"],
      "registry_credentials": {
        "registry.example.com": "/etc/cloud-manager/registries/shop-pull.json"
      }
    }
  ]
}
```

仓库地址必须与应用制品中完整镜像引用的前缀一致。显式端口也须一致。凭据文件和轮换方式与独立镜像拉取通用，账号或访问令牌应只授予批准镜像仓库的拉取权限。站点负责引擎的 TLS 信任和仓库代理配置。连接器通过既有 Unix socket 发送引擎的拉取请求。 [站点凭据文件](docker-resource-console.md#私有镜像仓库认证) · [Docker Engine 拉取协议](https://docs.docker.com/reference/api/engine/version/v1.57/operations/ImageCreate/) · [Podman 兼容 API](https://docs.podman.io/en/latest/markdown/podman-system-service.1.html)

预检展示镜像对应的服务、固定摘要及待拉取项，并校验站点凭据文件。审批只包含制品、仓库引用、镜像和现场状态等安全信息。配置的凭据文件路径进入站点目录代次的计算，文件内的账号和口令留在站点。同一路径可原子替换文件以续用当前批准。改动仓库绑定或文件位置后，重启连接器以发布新目录，再重新预检。

审批通过后，连接器在每次拉取请求前复核写入授权，并读取该镜像所绑定的凭据文件。全部镜像读回后运行 Compose 原生预演，再次检查审批、引擎以及项目状态后提交变更。Compose 发布仍使用 `--no-build --pull never`。启动和停止继续要求镜像已存在。凭据错误、凭据被撤下、审批撤销或准备失败时，正在运行的版本继续服务。已准备的镜像可保留在引擎缓存中，后续发布须按当前现场状态重新预检和审批。 [Compose 预演](https://docs.docker.com/reference/cli/docker/compose/#use-dry-run-mode-to-test-your-command) · [Compose 启动选项](https://docs.docker.com/reference/cli/docker/compose/up/)

在独立的 rootless Podman 测试引擎上，可运行 `go test ./app/localruntime -run '^TestLiveComposeCatalogStopsPullingAfterAuthorizationLoss$' -v`。使用 `CMP_TEST_PODMAN_PRIVATE_RESOURCE_PROFILE` 提供一次性资源配置，其中 `application` 为未缓存的私有镜像摘要。将另一未缓存的私有镜像摘要放在 `CMP_TEST_COMPOSE_CATALOG_NEXT_IMAGE`，两者都须匹配配置内的仓库凭据。通过 `CMP_TEST_COMPOSE_CATALOG_BINARY` 提供 Compose 程序的绝对路径。

完整生命周期验收使用 `go test ./app/localruntime -run '^TestLiveComposeCatalogLifecycle$' -v`。以引擎所属的非特权用户，在可访问引擎发布端口的 Linux 环境设置以下变量。两个镜像都须能运行静态站点模板使用的 Python，并在验收前保持未缓存状态。

| 变量 | 验收值 |
| --- | --- |
| `CMP_TEST_COMPOSE_CATALOG_REQUIRE_ROOTLESS` | `1` |
| `CMP_TEST_COMPOSE_CATALOG_RUNTIME` | `podman` |
| `CMP_TEST_COMPOSE_CATALOG_SOCKET` | 测试引擎 Unix socket |
| `CMP_TEST_COMPOSE_CATALOG_ENGINE` | 已核对的引擎标识，或 `auto` |
| `CMP_TEST_COMPOSE_CATALOG_BINARY` | Compose 程序的绝对路径 |
| `CMP_TEST_COMPOSE_CATALOG_IMAGE` | 首版的私有仓库镜像摘要 |
| `CMP_TEST_COMPOSE_CATALOG_NEXT_IMAGE` | 同仓库中升级版的不同镜像摘要 |
| `CMP_TEST_COMPOSE_CATALOG_REGISTRY` | 测试仓库凭据文件路径 |

验收通过宿主机回环发布端口核对业务版本，检查错误凭据期间旧版继续服务，并在授权期间轮换凭据。升级后会在测试引擎中移除首版镜像，确认回滚需要从仓库重新拉取，同时验证只读回执。

也可通过 `registry_refs` 引用站点的命名仓库配置。 [统一镜像仓库配置](registry-settings.md)

已有预拉取流程可以继续使用。仓库配置针对每份模板制品生效，保留历史版本的制品及仓库访问权限，以便在本地镜像已清理时进行获批回滚。
