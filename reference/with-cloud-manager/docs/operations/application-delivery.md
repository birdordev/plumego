# 应用交付

`site-delivery` 在站点生成只读版本制品和连接器操作请求。现有平台负责受理、审批、租约与回执。运行环境通过站点连接器配置指定的 Compose 二进制、Docker socket 和引擎 ID。

## Compose 应用

`site-delivery catalog` 列出 `web`、`static-site` 和 `web-postgres`。应用 JSON 包含 `name`、`version`、`template`、`image`、`port`、`health_path`。静态网站另外读取 `title`，使用包含 Python 3 的固定摘要镜像，健康路径为 `/readyz`。通用 Web 镜像负责监听指定端口并提供健康路径。镜像在操作前预拉取到指定引擎。

`web-postgres` 另外指定 `database.image`、`database.name`、`database.user` 和 `database.credentials`。其中 credentials 是站点已有的外部 Docker 卷名，卷内包含可供容器读取的 `password` 文件。PostgreSQL 使用独立的数据卷，应用通过 `DB_HOST`、`DB_NAME`、`DB_USER` 和 `DB_PASSWORD_FILE` 读取连接设置。

目标 JSON 包含 `binary`、`socket`、`engine_id` 和 `loopback_port`。制品目录及配置文件需采用当前用户可读的私有权限。站点准备步骤从云管模块目录执行。

```sh
go run ./cmd/site-delivery compose-prepare -app "$app" -target "$target" -root "$versions"
go run ./cmd/site-delivery compose-plan -bundle "$bundle" -action install -id "$operation"
go run ./cmd/site-delivery health -bundle "$bundle"
```

将每个要启用的版本的 `profile.json` 加入站点连接器的 `compose_profiles` 后重载连接器。向该连接器提交第二条命令输出的操作请求，由有权限的用户审批。首次安装会在已存在项目时拒绝，升级用新版本的 `recreate`，回滚用历史版本的 `rollback`。`health` 在站点回环地址探测应用。连接器操作回执和 HTTP 应用健康状态各有独立证据。

## 域名与 HTTPS

使用专门的 Caddy 实例或专用 HTTP server。站点配置包含 `name`、`version`、`admin_socket`、`tls_port`、可选的私有信任文件 `root_ca`，以及 `sites` 数组。每个站点以 `domain` 和对应的 `bundle` 指定唯一域名和 Compose 版本。管理员 socket 所在目录仅允许当前用户访问。Caddy 与站点连接器须在能共享该 socket 并访问应用回环端口的环境运行。

```sh
go run ./cmd/site-delivery gateway-bootstrap -gateway "$gateway" > "$caddy_config"
go run ./cmd/site-delivery gateway-plan -gateway "$gateway" -id "$operation"
```

初次部署时由站点管理员启动配置生成的 Caddy。证书策略、DNS、公网验证入口和证书存储归站点管理员管理。私有证书使用站点信任文件进行握手校验。

将站点配置加入连接器的 `gateway_profiles`，再提交 `gateway-plan` 输出的操作请求审批。连接器核对已批准的路由版本、应用探针和 Caddy 的条件更新标记。若其他人先更改了路由，需重新生成计划。TLS 尚未就绪或写入后的响应丢失时，通过只读对账检查实际路由和 HTTPS；对账不会再次写入。撤销单个站点时提交一个去掉对应域名的新版本，`sites: []` 会清空该专用 server 内由平台管理的路由。
