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
