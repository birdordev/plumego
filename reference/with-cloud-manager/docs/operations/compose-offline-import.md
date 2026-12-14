# Compose 离线镜像导入

无公网的站点可以把获准使用的镜像以 OCI image layout 目录交付，在站点内导入 TLS 镜像仓库，再通过现有控制台审批部署。适用于 Compose 的单服务、PostgreSQL 和 LNMP 模板。

## 准备交付目录

从受信的连接环境取得应用 JSON 指定的每份镜像。保持原始 SHA-256 摘要，把镜像清单、索引、配置及镜像层放入同一个 OCI layout。顶层 `index.json` 须直接包含各指定镜像摘要。引用多架构索引时，索引所引用的清单及其内容也须完整交付。单架构站点可以在应用 JSON 中固定供应方已批准的对应平台清单摘要。 [OCI Image Layout](https://specs.opencontainers.org/image-spec/image-layout/?v=v1.1.0)

例如，可以在连接环境中把支持原摘要复制的镜像逐份写入同一个新建私有目录。把应用所需的每个引用替换到命令中，为各镜像使用不同的 OCI 引用名称。复制工具若无法保留摘要，应重新选用供应方提供的原始 OCI 制品或另行批准可交付的确切摘要。 [Skopeo 复制文档](https://github.com/podman-container-tools/skopeo/blob/main/docs/skopeo-copy.1.md)

```sh
mkdir -m 0700 "$layout"
skopeo copy --all --preserve-digests "docker://$approved_image" "oci:$layout:web"
# 数据库和 PHP 镜像使用各自批准的摘要，分别写入同一布局的 database 和 php 引用。
```

传送目录请使用站点已有的制品交付渠道。保持导入过程中目录只由站点执行身份访问，导入执行期间冻结内容。

## 在站点导入

在站点准备支持 Distribution API 的 HTTPS 仓库，以及专用于应用的仓库路径。导入账号需要读写该路径。支持匿名仓库和 HTTPS Basic 认证。带认证时，`-registry-credential` 指向权限为 `0600` 的现有仓库凭据格式，包含 `registry`、`username` 和 `password`。私有 CA 使用 `-registry-ca` 提供受保护的 PEM 信任文件，同时给目标 Docker 或 Podman 引擎配置对应的 CA 信任。 [仓库凭据格式](compose-registry-credentials.md) · [OCI Distribution API](https://specs.opencontainers.org/distribution-spec/)

```sh
site-delivery compose-offline-import \
  -app "$app" -target "$target" -layout "$layout" -root "$versions" \
  -registry registry.site.example:5000 -repository delivery/portal \
  -registry-credential "$push_credential" -registry-ca "$site_ca"
```

命令核对目标引擎身份和系统架构，在开始访问仓库前检查每个受批准镜像的完整内容、摘要和目标平台。默认最多核验 64 GiB，`-max-bytes` 可调整，最多 1 TiB。默认总超时 45 分钟，可用 `-timeout` 按站点制品大小调整。导入仅联系指定的仓库，禁止跳转到其他地址。

写入过程保留原摘要，发布前逐项读回清单和镜像层元数据。用于保留镜像的 `sha256-<摘要>` 标签与实际部署使用的摘要对应。已有对象经核验后复用，传输失败后可使用同一输入重试。失败时没有新的应用制品可登记，仓库可能保留已经成功传送的内容；仓库管理员可按站点策略清理未使用内容。重复导入同一版本会核对已有版本文件，内容不同的版本需要采用新版本号。

成功回执包含新制品、源引用到站点引用的映射、目标平台、已核验与新写入对象数。数据库、PHP 及 Web 镜像引用均随制品改写为仓库地址加原摘要。凭据和信任文件留在站点。

## 登记与发布

把回执中的 `bundle.profile` 和同目录的 `bundle.json` 登记到站点连接器。为连接器使用专用的只读仓库账号，并检查项目允许从本站仓库拉取固定摘要镜像。模板所需外部卷仍由站点按模板要求准备。发布和回滚通过控制台预检、独立审批，并保留容器和镜像读回证据。上一个成功版本仍使用其原始固定摘要。 [Compose 站点目录](compose-site-catalog.md) · [统一镜像仓库设置](registry-settings.md)
