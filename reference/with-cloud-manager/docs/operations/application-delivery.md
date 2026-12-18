# 应用交付

`site-delivery` 在站点生成只读版本制品和连接器操作请求。现有平台负责受理、审批、租约与回执。运行环境通过站点连接器配置指定的 Compose 二进制、Docker socket 和引擎 ID。

## Compose 应用

已准备的版本可登记到 [Compose 站点目录](compose-site-catalog.md)，由控制台发起部署预检和独立审批。断网环境可通过 OCI 布局将固定摘要镜像和应用版本交付到站点。 [Compose 离线导入](compose-offline-import.md)

`site-delivery catalog` 列出 `web`、`static-site`、`web-postgres` 和 `lnmp`。应用 JSON 包含 `name`、`version`、`template`、`image`、`port`、`health_path`。静态网站另外读取 `title`，使用包含 Python 3 的固定摘要镜像，健康路径为 `/readyz`。通用 Web 镜像负责监听指定端口并提供健康路径。镜像可以预拉取到指定引擎。 [Compose 模板拉取私有镜像](compose-registry-credentials.md)

`web-postgres` 另外指定 `database.image`、`database.name`、`database.user` 和 `database.credentials`。其中 credentials 是站点已有的外部 Docker 卷名，卷内包含可供容器读取的 `password` 文件。PostgreSQL 使用独立的数据卷，应用通过 `DB_HOST`、`DB_NAME`、`DB_USER` 和 `DB_PASSWORD_FILE` 读取连接设置。

目标 JSON 包含 `binary`、`socket`、`engine_id` 和 `loopback_port`。制品目录及配置文件需采用当前用户可读的私有权限。站点准备步骤从云管模块目录执行。

```sh
go run ./cmd/site-delivery compose-preflight -target "$target" -root "$versions"
go run ./cmd/site-delivery compose-prepare -app "$app" -target "$target" -root "$versions"
go run ./cmd/site-delivery compose-plan -bundle "$bundle" -action install -id "$operation"
go run ./cmd/site-delivery health -bundle "$bundle"
```

将每个要启用的版本的 `profile.json` 加入站点连接器的 `compose_profiles` 后重载连接器。向该连接器提交 `compose-plan` 输出的操作请求，由有权限的用户审批。首次安装会在已存在项目时拒绝，升级用新版本的 `recreate`，回滚用历史版本的 `rollback`。`health` 在站点回环地址探测应用。连接器操作回执和 HTTP 应用健康状态各有独立证据。

预检输出 Docker Linux 引擎及架构、当前主机的制品目录可用空间和固定失败代码。默认要求制品目录至少有 256 MiB 可用空间，可通过 `-min-free-bytes` 配置。端口同时检查 Docker 已发布端口和本机回环绑定。预检结果只反映检查时的状态，审批执行仍核对实时引擎和项目状态。

### Podman Compose

站点连接器可通过 Podman 的 Docker 兼容套接字盘点和交付 Compose 应用。 [配置、审批和验收](podman-compose.md)

## Compose LNMP

`lnmp` 使用固定摘要的非 root Nginx Alpine 镜像、PHP-FPM 镜像和与官方镜像接口兼容的 MySQL 镜像。应用的 `port` 为 8080，`health_path` 为 `/readyz`。在现有 `database` 字段之外填写 `lnmp.php_image`、`lnmp.content_volume` 和 `lnmp.root_credentials`。PHP 和 MySQL 版本由每个站点的镜像摘要决定。PHP 应用依赖的扩展由该站点的 PHP 镜像提供。

提前创建站点内容卷、应用数据库凭据卷和 MySQL 管理员凭据卷。内容卷放入应用文件与 `readyz.php`。Nginx 将 `/readyz` 转发给该脚本。两个凭据卷各持有名为 `password` 的文件，仅 MySQL 挂载管理员凭据卷。站点内容以只读方式挂载到 Nginx 和 PHP。MySQL 有独立数据卷和内部网络，PHP 可以通过 `DB_HOST`、`DB_PORT`、`DB_USER`、`DB_NAME` 与 `DB_PASSWORD_FILE` 取得连接信息。

沿用 Compose 预检、制品准备和审批步骤。只发布 Nginx 回环端口。Nginx 启动前验证生成的配置，容器完成条件包含实际 FastCGI 健康响应。升级 PHP 时选新应用版本并保留该站点的 MySQL 摘要。数据库大版本迁移使用独立验证和恢复流程。

设置可选的 `lnmp.access_log_volume` 后，Nginx 会将结构化访问日志写入独立的外部卷 `/var/log/site-access/access.jsonl`。预先建立该卷，并将写权限授予 Nginx 容器运行用户，将只读权限授予同机连接器。通过连接器所在环境可见的路径登记 `nginx` 来源。若 Docker 引擎在虚拟机里，将日志卷以只读方式提供给虚拟机中的连接器。日志轮转由站点配置。 [网站访问统计接入](../inventory/local-connectors.md#网站访问统计)

## 原生 LNMP 交付制品

首次建站可使用[站点 CLI 编排](native-lnmp-provision.md)按审批计划完成装包、数据库初始化和发布。已激活站点可将发布配置、网站文件和 MySQL 数据登记为受保留策略保护的联合恢复点。 [原生 LNMP 恢复说明](native-lnmp-recovery.md)

Ubuntu 24.04 站点可通过 [控制台装包审批](native-lnmp-packages.md) 或 `native-lnmp-package-plan` 和 `native-lnmp-package-apply` 安装固定版本。包配置的 `packages` 逐项固定 Nginx、PHP-FPM、同一包版本的 PHP MySQL 扩展和 MySQL Server，可同时声明多个 PHP 版本。由管理员预先配置 `policy-rc.d`，用 `policy_rc_sha256` 固定摘要，策略须拒绝相关服务的启动、停止、重启和重载请求。计划绑定当前主机、启动代次与 APT 变更，升级工具后须重新生成审批摘要。安装持有本机执行锁，排队后重新校验，检测到未配置完成的 dpkg 包或计划包含移除包时停止。

```sh
site-delivery native-lnmp-package-plan -native-lnmp-packages "$packages"
site-delivery native-lnmp-package-apply -native-lnmp-packages "$packages" -manifest-sha256 "$approved_package_plan_sha"
```

每站使用独立 OS 账号、端口、配置目录、内容目录和 MySQL 数据目录。为数据库预留尚不存在的目录，由 root 持有上级目录。把应用和管理员密码分别存入两个仅各自运行账号可读的文件。站点管理员可使用[带审批摘要的初始化流程](native-lnmp-database-bootstrap.md)，也可直接运行 `native-lnmp-db-init`。私有 bootstrap profile 包含 `site_profile`、固定 SHA-256 的 `mysql_client` 及 `admin_password_file`。初始化在不对外监听的 MySQL 上校验管理员与应用账户，通过本地 Unix socket 验证后发布新数据库目录。应用账号的权限限定在该站点库，已有目标目录会拒绝初始化。

```sh
site-delivery native-lnmp-db-init -native-lnmp-bootstrap "$database_bootstrap"
```

私有 JSON 包含 `name`、`version`、`site_user`、`mysql_service_user`、`config_directory`、`content_directory`、`mysql_data_directory`、`database_password_file`、`database`、`database_user`、`web_port`、`mysql_port`，以及三个二进制对象 `nginx`、`php_fpm`、`mysqld`。各二进制对象提供绝对 `path` 和预先核验的 `sha256`。同主机上的站点须分配不同的运行账号、两个端口和配置、内容、数据目录。

```sh
site-delivery native-lnmp-prepare -native-lnmp "$site_profile" -destination "$new_bundle"
```

制品含三份服务配置、三份 systemd 单元、各服务的二进制及配置摘要清单和 `receipt.json`。配置使用回环监听和站点独占的 PHP-FPM Unix socket。Nginx 从站点目录读取应用，`/readyz` 执行该目录中的 `readyz.php`。PHP 通过 `DB_HOST`、`DB_PORT`、`DB_NAME`、`DB_USER` 和 `DB_PASSWORD_FILE` 找到应用数据库，制品及回执只记录密码文件路径或文件摘要。

### 原生 LNMP 激活、并行运行与回退

为每个版本准备独立的配置目录与网站目录。配置目录由 root 持有，服务账号可以读取。需要并行 PHP 版本时，每个 profile 固定自己的 PHP-FPM 二进制。可选 `php_ini` 包含绝对路径及 SHA-256。配置了专用 INI 时关闭系统默认 INI 扫描目录，由该 INI 加载与当前二进制匹配的扩展。不同站点使用独立的服务单元、运行账号、端口和数据目录。

激活 profile 的 `candidate` 与可选 `current` 各填写 `site_profile`、`bundle`、`receipt_sha256`。首次启动省略 `current`。升级时先准备新版本的制品，在 `current` 记录当前版本。计划校验制品摘要和已安装的 systemd 单元，并绑定当前主机、系统启动代次和现有服务的启动代次。执行以独立审批的计划摘要为准。升级后，使用旧版直执行摘要的待执行计划须重新生成并审批。

```sh
site-delivery native-lnmp-release-plan -native-lnmp-release "$activation"
site-delivery native-lnmp-release-apply -native-lnmp-release "$activation" -manifest-sha256 "$approved_release_sha"
```

激活依次启动 MySQL、PHP-FPM 与 Nginx，在同一次服务启动中验证业务 `/readyz`。新版本失败时，恢复旧单元并重新验证业务探针。显式回退时将旧版本填入 `candidate`，将当前运行版本填入 `current`。该流程需要短暂重启，保持 MySQL 二进制、数据目录、数据库账号和端口一致。MySQL 大版本变更按数据库备份恢复单独验收。Nginx 访问日志与 PHP-FPM 错误日志位于各自运行目录；在生产系统按站点配置日志采集与轮转。

### 原生 Nginx 平滑切换

为站点制品开启 `nginx_reload: true`，先按上述流程激活基线。准备新制品时保持 `config_directory`、运行账号、端口、运行时和数据库配置一致，更新 `version` 与 `content_directory`。两个站点配置都须开启该选项。调用原有的计划与执行命令，在激活 JSON 中绑定两份制品并设置 `reload_nginx: true`。将计划返回的摘要作为执行参数。

站点先以运行账号执行 `nginx -t`，然后更新已核验的 Nginx 配置和校验清单，向当前 systemd 单元的主进程发送 HUP。通过新连接访问 `/readyz`，必须同时读到当前配置版本与业务成功响应。切换前后核对 Nginx、PHP-FPM 和 MySQL 的启动代次。探针失败时恢复原配置并重新验证，回执区分回退成功和失败。若在修改配置文件、校验清单或发送 HUP 后中断，原计划进入执行阶段时会重新核对主机、三个服务的启动代次、两份制品以及现场加载的版本。只有 Nginx 配置和校验清单可以分别匹配批准的两个版本。现场已加载待发布版本但探针失败时，续办仍须通过正式就绪检查，失败则回退。新的计划仍要求当前版本文件一致且业务就绪，连接器只读对账仍要求一份完整的生效状态。若主机重启导致启动校验失败，先按批准制品恢复匹配的配置和校验清单，再验证业务。 [Nginx 平滑重载行为](https://nginx.org/en/docs/control.html)

### 从应用交付审批原生 LNMP 发布

应用迁移 `0408_local_native_lnmp_preflights` 后升级 API、控制台、站点连接器和告警控制器。把站点私有激活配置的绝对路径登记在连接器的 `native_lnmp_releases`，配置 `operation_workers` 和 `operation_journal`，并在已准备的 Linux systemd 主机上以 root 运行连接器。

在要开放给网页的激活配置中增加 `"console_actions": ["deploy"]`。需要开放具有旧版本制品的回滚方案时使用 `["deploy","rollback"]`，也可只登记 `["rollback"]`。首次激活只支持 `deploy`。项目管理员进入「本地资源 → 应用交付 → 原生 LNMP 发布」，选择站点版本和动作，运行预检并提交独立审批。连接器现场读取制品、systemd 单元与业务探针，在写授权返回后重新核对当前版本和运行基线。网页只接收登记的版本标识、摘要和预检结果。连接器目录、操作配置或制品变化时，旧预检计划会在提交、审批或执行时被拒绝。回滚的目标版本需要有该站点成功交付的历史。

在站点通过 CLI 生成的固定计划也可以导入「应用交付」。

```sh
site-delivery native-lnmp-operation-plan -native-lnmp-release "$activation" -action deploy -id "$operation"
```

网页显示目标主机摘要、当前版本和目标版本及两份制品摘要。首次激活与发布使用 `-action deploy`。回退使用 `-action rollback`，将已经成功交付的旧版本填入 `candidate`，当前版本填入 `current`。审批绑定主机、站点、切换方式和已安装基线。服务在审批后更换启动代次、运行单元被改写或存在额外覆盖配置都会拒绝写入。

连接器获得操作租约和写入授权后执行，切换后读回 systemd 状态和业务健康检查。平滑重载还检查新 Nginx 版本标记及三项服务启动代次。探针失败并恢复了旧版本时，回执显示已回退。执行进程退出或回执丢失时，接管者只读核验是否已激活目标版本。无法证明目标状态时保留待对账，现场核对后再以当前状态生成新计划。

在专用 Linux 测试容器中安装 systemd、Nginx、PHP 8.3 FPM 与 MySQL 客户端和服务端后，可使用 `CMP_TEST_NATIVE_LNMP_APPROVAL=1 go test ./app/localruntime -run '^TestLiveNativeLNMPReleaseApproval$' -v` 复跑。让 `TMPDIR` 指向测试容器内供测试服务访问的目录，例如 `/var/lib/lnmpfixture`。若仅安装 MySQL 核心软件包，先建立由 MySQL 服务账号持有的发行版默认目录 `/var/lib/mysql-files`。


## 域名与 HTTPS

原生 LNMP 可使用已激活的发布制品登记 Caddy 域名、接管现有路由和管理证书。 [原生 LNMP 网关操作说明](native-lnmp-gateway.md)

使用专门的 Caddy 实例或专用 HTTP server。站点配置包含 `name`、`version`、`admin_socket`、`tls_port`、可选的私有信任文件 `root_ca`，以及 `sites` 数组。每个站点以 `domain` 和对应的 `bundle` 指定唯一域名和 Compose 版本。管理员 socket 所在目录仅允许当前用户访问。Caddy 与站点连接器须在能共享该 socket 并访问应用回环端口的环境运行。

```sh
go run ./cmd/site-delivery gateway-bootstrap -gateway "$gateway" > "$caddy_config"
go run ./cmd/site-delivery gateway-plan -gateway "$gateway" -id "$operation"
```

初次部署时由站点管理员启动配置生成的 Caddy。证书策略、DNS、公网验证入口和证书存储归站点管理员管理。私有证书使用站点信任文件进行握手校验。

将站点配置加入连接器的 `gateway_profiles`，再提交 `gateway-plan` 输出的操作请求审批。连接器核对已批准的路由版本、应用探针和 Caddy 的条件更新标记。若其他人先更改了路由，需重新生成计划。TLS 尚未就绪或写入后的响应丢失时，通过只读对账检查实际路由和 HTTPS；对账不会再次写入。撤销单个站点时提交一个去掉对应域名的新版本，`sites: []` 会清空该专用 server 内由平台管理的路由。网关和站点可随审批版本发布[访问策略](site-access-policy.md)。

### 现有 Caddy 站点接管与路由退役

接管时新建网关版本，设置 `"lifecycle": "adopt"`，在 `sites` 中绑定现有域名和对应发布制品。执行前核对域名匹配、代理配置和上游地址。路由与平台生成配置一致时，连接器只将原有路由标识换成平台管理标识，并读回 HTTPS 探针。

退役时新建网关版本，设置 `"lifecycle": "retire"` 和 `retire_domains`，并在 `sites` 中列出继续服务的路由。计划检查退役域名确实存在，且其他路由配置逐条保持一致。两种操作均通过 `gateway-plan` 提交审批；退役回执记录域名入口撤销，应用数据和备份仍可用于恢复。

### 按恢复点保护规则退役 Compose 站点

先暂停业务写入并验证[联合恢复点](#站点联合恢复点)，再执行 `site-delivery compose-plan -bundle "$bundle" -action stop -id "$operation"`，保存计划的 `sha256` 和 `artifact_sha256`。为网关退役配置增加 `retirement`，填入 `bundle`、`repository`、`recovery_point`、`recovery_sha256`、`stop_sha256` 和 `stop_artifact_sha256`。`bundle` 指向该站点的组装制品，须与联合恢复点的应用版本、端口和引擎一致。把网关和 Compose profile 分别登记到连接器的 `gateway_profiles` 与 `compose_profiles`。

通过 `gateway-plan` 提交统一审批。执行时，连接器核验恢复点和两份备份，持有备份仓库锁，按现有 Caddy 路由代次摘流量，再核对路由和有效租约，最后停止绑定的 Compose 项目。运行中的项目须匹配审批的完整配置。只有路由已摘除且项目已停止时才返回退役回执。已撤销入口但停应用前丢失租约时，先独立核对，再按当前网关基线生成新审批继续，原操作的只读对账不会调用停机。

可在退役配置中设置 `reclaim_runtime: true`，把容器和网络回收纳入同一审批。连接器先核对所有待回收容器的 Compose 配置代次，再摘流量、停应用。之后按实际资源 ID 回收已停止的容器和站点独占的本地 bridge 网络，并在每次删除前重查路由和租约。部分回收或租约丢失时，原操作保持待核对。需要续做时生成新的审批，连接器根据实际剩余资源继续执行。

可为 `retirement.protect_until` 指定未来的 UTC 时间，精确到秒，例如 `2027-01-12T08:00:00Z`。重新运行 `gateway-plan` 并把计划导入「应用交付」。独立审批人可核对摘除的域名、应用版本、恢复点摘要、保留截止时间和回收范围。计划支持最多 24 个域名，控制台和项目 API 的计划输入上限为 16 KiB。篡改任一保护字段会改变计划摘要，截止时间已过的计划无法获得新审批。应用和连接器以及可以解除恢复点保护的站点 CLI 须升级至支持该字段的版本。

收到写入授权后，连接器在摘流量、停止应用或删除运行资源前，将恢复点的最低保留期限持久化到仓库。后续审批可以延长保护期。计划已到期或仓库无法持久化保护时会阻止相应写入。启用运行资源回收时，预检发现专用网络挂有其他项目或未受管容器会阻止退役。每次删除仍会核对实际资源及租约。

#### 从网页发起站点退役

应用迁移 `0407_local_retirement_preflights` 后，升级 API、控制台、站点连接器和告警控制器。保留已登记的 `retirement` 配置，在其中增加 `console_recovery_points`，填写该站点允许从网页选用的联合恢复点 ID，最多 16 个。原来的 `recovery_point` 和 `recovery_sha256` 供命令行固定计划使用，配置里的 `protect_until` 是网页可选保护期限的下限。修改已审批过的退役配置时，登记新的网关版本。

项目管理员进入「本地资源 → 连接器详情 → 应用交付 → 站点退役」，选择站点版本、活动恢复点和保护日期。日期按所选日的 UTC 23:59:59 计算。连接器在预检时重读备份并核对 Caddy 路由基线、Compose 运行状态和待回收资源归属。网页显示核验后的域名、版本、恢复点摘要、期限和回收范围，提交后由另一位审批人批准。计划最多保留三分钟，站点预检的本地验证预算为 18 秒。预检超时时可检查连接器日志，较大的备份可继续通过站点命令行生成完整验证计划。

站点配置、恢复点摘要或连接器状态变化时，旧计划不能提交或获得新审批。执行前还会基于站点文件及实际资源重新核对。审批页在确认摘流量、停止应用和按配置回收运行资源后显示退役回执。

数据库卷、外部网络和受保护的联合恢复点继续保留。`site-delivery site-recovery-point-retire` 在保护期内拒绝解除保护，保留期届满后由管理员确认业务恢复结果，再按原流程解除保护并执行仓库保留策略。Compose 卷回收使用独立审批。可用 `TestLiveManagedSiteRetirement` 与 `CMP_TEST_RETIRE_RECLAIM=1` 在隔离的 Caddy 和 Docker Compose 环境复跑占用拦截、租约中断、回收和联合恢复读回。

### 原生 LNMP 站点退役

原生站点可从同一退役工作台选择已验证的联合恢复点。连接器先保护三份备份并摘除流量，再分步停止 Nginx、PHP-FPM 和 MySQL。参见[原生 LNMP 站点退役](native-lnmp-retirement.md)。

## Kubernetes PVC 文件级备份与恢复

Local PV、local-path、NFS 等提供 `Filesystem` 模式的 PVC 可通过独立传输 Pod 备份和恢复。备份前暂停应用写入，恢复选择不同 UID 的 PVC，在卷内创建新的目录。快照记录源集群身份、命名空间、PVC 名称和 UID；恢复前校验固定的清单摘要、归档内容和当前 Pod 的卷挂载。快照使用同一仓库的留存策略。源文件可包含隐藏文件。符号链接、设备文件、子挂载和其他非常规条目会导致备份失败。文件按传输容器的身份还原，应用切换前应核验卷的访问权限和应用数据。

将 Linux 版 `site-delivery` 放进固定镜像摘要，在目标命名空间使用独立 Pod 或 Job。容器名为 `site-delivery`，用 Downward API 注入 `POD_NAME=metadata.name` 与 `POD_UID=metadata.uid`。备份作业只读挂载源 PVC，将备份仓库以独立的可写卷挂载。恢复作业挂载目标 PVC，备份仓库可保持只读。源或目标 PVC 需直接挂载在 profile 的 `mount`，挂载时省略 `subPath`。恢复卷根及仓库目录应事先创建为传输账号独占目录。 [Kubernetes Downward API](https://kubernetes.io/docs/concepts/workloads/pods/downward-api/)

私有 profile 填写 `name`、`kubernetes`、`source`、`mount`、`repository` 和 `backup_id`。源与目标结构均包含 `cluster_uid`、`namespace`、`claim`、`uid`。恢复补充 `target`、`manifest_sha256` 和 `new_directory`。`cluster_uid` 对应连接器 Kubernetes 配置的身份锚点 UID。profile 和 kube bearer 文件按 0400 挂载。Kubernetes 角色仅需读取指定的身份锚点命名空间、传输 Pod 以及当前操作的 PVC。容器无需创建 Kubernetes 资源的权限。

```sh
site-delivery pvc-files-backup -pvc-files /profile/profile.json
site-delivery pvc-files-restore -pvc-files /profile/profile.json
```

恢复结束后，通过独立业务进程对新目录读回并验收，再把应用切换到该 PVC。已有目标目录会拒绝覆盖。原 PVC 和仓库中的快照可继续用于回退。定期生成恢复点参见 [PVC 文件级定期备份](pvc-file-backup-schedule.md)。

### PVC 文件级恢复审批与恢复目标

在挂载目标 PVC 的专用传输 Pod 内运行站点连接器。为该连接器登记项目内的独立身份，将私有恢复配置加入 `pvc_recovery_profiles`，并设置 `operation_workers: 1` 及持久化的 `operation_journal`。Pod 仍只需要读取身份锚点、自己的 Pod 和目标 PVC，备份仓库使用只读挂载。配置中的目标目录须尚未创建。

恢复 profile 在原字段之外增加 `recovery`。填写 `recovery_point_at`（业务停写窗口起点）、`failure_at`（故障观测时点）、`max_rpo_ms`、`max_rto_ms`、`sample`（快照内业务样本的相对路径，最多 1 MiB）及 `sample_sha256`。停写起点须早于或等于快照完成时间，故障时间须晚于或等于快照完成时间。样本摘要应在恢复前独立留存。

#### 从控制台发起

应用迁移 `0412_local_pvc_recovery_preflights`，升级 API、站点连接器和控制台。将需要开放给控制台的恢复 profile 设置为 `"console_recovery": true`。项目管理员在「本地资源 → 应用交付 → PVC 文件级恢复」选择已登记的快照及目标目录，点击「检查恢复条件」。

站点预检会核对目标集群、PVC UID、传输 Pod 的实际挂载和目标目录空位，并流式验证整个归档及业务样本，全程只读。控制台请求有效期最长两小时，连接器持续续租，单次校验最多 90 分钟。通过后须在三分钟内提交，由另一位审批人批准。若计划、快照或目标变更，刷新后重新预检。实际恢复时再次核验载荷和样本。站点配置和 Kubernetes 凭据留在连接器。

保留命令行导入入口，供由站点直接生成的恢复计划使用。

```sh
site-delivery pvc-recovery-plan -pvc-files /profile/recovery.json -id restore-files > pvc-recovery-plan.json
```

连接器在暂存前及发布前复核租约、审批和目标挂载。每次写授权后重新核对 PVC 和传输 Pod，拒绝处于终止状态的资源及尚未运行的 Pod。发布前按路径、类型、长度及文件内容重算完整目录摘要，并与从已验证归档提取的摘要比较。复验完成后再次核对授权和租约。初次授权须在审批窗口内完成，已授权任务可在续租期间完成发布。成功后，新目录中的 `data/` 保存恢复的文件，`recovery-report.json` 保存与操作 ID 和计划摘要绑定的证据。目录及回执一次发布，单次执行最多 45 分钟。

RPO 从业务停写算到故障，RTO 从故障算到目标卷完整读回和发布前授权复核完成，两者均向上取整为毫秒。控制台显示实测值和超限项。超限时保留数据和回执供复核，恢复目标判定未通过。回执传输中断后，第 2 版回执的 `tree_sha256` 绑定完整目录内容。连接器在同一 PVC 上重算摘要进行只读对账，原归档离线后也可核对。第 1 版历史回执沿用样本读回。滚动升级时先升级 API 和控制台，再升级站点连接器。恢复和对账期间保持业务停写，待核对回执后再执行独立业务验收和切流。

验收用例 `TestLivePVCRecovery` 在 Linux 传输 Pod 内运行。用 `PLUMEGO_PVC_RECOVERY_PROFILE` 与 `PLUMEGO_PVC_RECOVERY_MOUNT` 指向测试配置和可丢弃目标卷。用例验证授权撤销、读回、只读对账和禁止重复发布，最后会主动改写测试样本以验证漂移拦截。审批到期、续租、回执防篡改及超限结案由 `TestAcceptancePVCRecoveryApproval` 在独立 PostgreSQL 上验证。

`TestLivePVCRecoveryConsoleWorkflow` 在挂载可丢弃目标卷的传输 Pod 中同时启动真实连接器和 API。使用 `PLUMEGO_PVC_CONSOLE_PROFILE` 指向已开放给控制台的恢复配置，并用 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向独立 PostgreSQL。测试执行目录发布、站点预检、独立审批及实际卷写入。首次回执被测试中继拒绝后，连接器重新取得只读任务并对账，测试独立读取目标卷样本确认最终结果。

## PostgreSQL 应用备份和恢复

`web-postgres` 可从指定 Docker 引擎及 Compose 项目备份逻辑数据。站点数据库配置包含 `name`、`version`、`bundle`、`docker_binary`、`backup_root` 和 `backup_id`。备份目录使用私有 POSIX 权限。每次备份使用新的 ID，SQL 文件独立于应用和数据库容器，元数据记录大小与 SHA-256。备份包含业务数据，站点负责复制到加密的站外存储、保留周期和恢复演练。

```sh
go run ./cmd/site-delivery database-backup -database "$source_profile"
go run ./cmd/site-delivery database-restore-plan -database "$recovery_profile" -id "$operation"
```

准备不同的恢复项目及独立数据卷，两端使用同一个 PostgreSQL 镜像摘要。仅把同一受信站点生成的备份交给恢复进程。恢复目标用同一备份 ID，其空数据库不得由 Web 应用提前初始化。把恢复配置加入连接器的 `database_profiles`，提交恢复计划审批。执行时核实容器身份、备份校验和及空库状态，在单事务内恢复数据和写入回执。读回时使用新库的数据库账户检查应用记录，再为站点切换后端。恢复受连接器执行租约约束。文件数据卷、跨 PostgreSQL 镜像版本恢复和按时间点恢复需使用各自的备份流程。

使用 `postgres-stream-backup` 生成上限 64 GiB 的流式快照，可用通用站外仓库传输，再使用匹配的 `postgres-stream-restore-plan` 生成审批计划。`database-backup` 生成上限 64 MiB 的旧格式制品，对应用 `database-restore-plan`。

预计超过旧版执行窗口的 MySQL 或 PostgreSQL 恢复应启用[目标级领取和租约续期](../inventory/local-connectors.md#目标互斥与长时间数据库恢复)。交付详情显示写入获准时间、当前租约期限和总执行上限。恢复是否完成仍以回执和业务数据读回为准。

```sh
site-delivery postgres-stream-backup -database "$source_profile"
site-delivery postgres-stream-restore-plan -database "$recovery_profile" -id "$operation"
```

### PostgreSQL 隔离时间点恢复

#### 从控制台发起 PostgreSQL 或 MySQL 恢复

应用迁移 `0413_local_pitr_preflights` 并升级 API、控制台和站点连接器。在下文对应引擎的私有审批配置中设置 `"console_recovery": true`。将配置加入连接器的 `postgres_pitr_profiles` 或 `mysql_pitr_profiles`，并启用操作 worker 和持久化操作日志。

项目管理员在「本地资源 → 应用交付 → 数据库时间点恢复」选择已登记的方案并发起预检。站点检查隔离目标、执行工具和恢复日志，计划显示数据库、目标目录标识、备份及日志摘要、恢复截止点、业务样本摘要和恢复目标。独立审批通过后，站点执行相应引擎的隔离恢复。控制台继续显示实测 RPO／RTO、回执和终态。

预检请求最长保留两小时，单次站点验证最多 90 分钟，期间凭租约刷新目录。预检就绪后可在三分钟内提交审批。登记变更或撤权时，旧预检和写入授权会被拒绝。发布前再次核对私有配置中的网页授权。已发布的报告仍可凭原计划只读对账。两种引擎均保留站点 CLI 计划导入入口。

#### 持续归档 WAL

用与服务同版本的 `pg_controldata` 取得数据库系统标识。为每个数据库集群准备全新的私有归档目录，写入私有 `archive.json`，字段为 `data_directory`、`archive`、`pg_controldata` 和字符串 `system_identifier`。由 PostgreSQL 运行账号执行归档命令。启用 `archive_mode`，将 `archive_command` 设置为 `/usr/local/bin/site-delivery postgres-wal-archive -postgres-wal-profile /var/lib/plumego/archive.json -wal-file %f`。

命令读取 PostgreSQL 已标记完成的 WAL 文件，通过文件同步和原子发布写入归档。相同文件重试会直接核对源文件和已归档文件，确认文件与归档目录同步后才返回成功。同名不同内容会被拒绝。归档进程重启后，在持有目录锁时清理中断留下的暂存文件，再继续归档。时间点恢复排除可识别的私有归档暂存文件。归档目录首次使用时绑定系统标识和 WAL 段大小。使用托管归档生成恢复目标时，PostgreSQL 17 及更新版本的备份清单须与归档属于同一系统。用 `pg_stat_archiver` 观察归档进度和失败，按业务 RPO 设置归档时限及异地复制。参见 [PostgreSQL 持续归档](https://www.postgresql.org/docs/17/continuous-archiving.html)。 本地巡检可以读取生产实例的归档状态并核对仓库。 [检查 PostgreSQL WAL 归档健康](postgres-wal-health.md)

#### 准备隔离恢复目录

使用同主版本的 `pg_basebackup` 生成 plain 格式物理备份，例如启用流式 WAL 和 SHA-256 清单。保留同一集群在备份结束后覆盖目标时刻的 WAL。将物理备份和归档置于独立私有目录，恢复完成前保持归档可读且内容固定。

```json
{
  "base_backup": "/var/lib/plumego/backups/postgres-base",
  "manifest_sha256": "<backup_manifest 文件的 SHA-256>",
  "wal_archive": "/var/lib/plumego/backups/postgres-wal",
  "destination": "/var/lib/plumego/recovery/site-db",
  "pg_verifybackup": "/usr/bin/pg_verifybackup",
  "recover_until": "2026-12-10T10:54:32Z",
  "max_bytes": 1099511627776
}
```

```sh
site-delivery postgres-pitr-prepare -pitr-profile "$restore_profile"
pg_ctl -D "$destination/data" -l "$destination/postgres.log" -w start
psql -h "$destination/socket" -d postgres -c 'select pg_is_in_recovery(), pg_get_wal_replay_pause_state();'
```

准备命令复制并核验物理备份，写入恢复配置后发布新目录。目标禁用 TCP 监听、使用独立 Unix 套接字，并在到达指定时刻后暂停。通过 SQL 核验目标之前的数据仍在、目标之后的变更未回放，再决定是否提升和切换流量。此入口面向默认表空间和默认实例资源参数。使用额外表空间的备份应在独立运行手册中恢复。

#### 独立审批和实测回执

把物理备份与本次所需 WAL 冻结到独立的私有目录。WAL 目录最多包含 4,096 份归档文件，`max_bytes` 分别限制物理备份和 WAL 副本的大小。使用同主版本的 PostgreSQL 工具。连接器以可通过本机 peer 认证的数据库 OS 用户运行，例如 `postgres`。在连接器配置中设置 `operation_workers`、`operation_journal` 和 `postgres_pitr_profiles`，后者列出私有审批配置文件的绝对路径。

审批配置的 `restore` 字段使用上一节的准备参数，`destination` 指向尚不存在的目录。另填写以下字段。

- `name`、`database`、`role` 指定计划名称、业务库和 peer 认证角色。
- `postgres`、`psql` 填可执行文件的真实路径。用 `postgres_sha256`、`psql_sha256` 和 `pg_verifybackup_sha256` 固定执行工具。
- `witness` 填写 `table`、`key_column`、`before_key`、`after_key`、`column` 和 `sha256`。在 `public` 下选择以整数键标识的两笔业务交易。记录截止时刻之前已提交的第一笔样本，对其文本列的 UTF-8 内容计算摘要，并选取截止时刻之后才提交的第二笔作为排除样本。
- `failure_at` 是现场观测到的故障时刻，须晚于或等于恢复截止时刻。另填写 `max_rpo_ms` 和 `max_rto_ms`。

```sh
site-delivery postgres-pitr-plan -pitr-profile "$approval_profile" -id restore-database > postgres-recovery-plan.json
```

在「应用交付」导入计划，由独立审批人核对目标、基线备份摘要、WAL 集合摘要、截止时刻和恢复指标。连接器复制并复查冻结的 WAL 和物理备份，在私有 Unix 套接字上启动恢复实例，仅在 PostgreSQL 已暂停回放后执行样本查询。样本通过且实例停机后，连接器复核写授权，再重新计算完整恢复摘要。摘要一致后，在核对暂存目录身份与回执并原子发布前再次确认审批与租约仍有效。审批进程需要支持原子禁止覆盖的文件系统。目标保留独立 WAL 副本，可按站点流程复验。一次操作最长 90 分钟。

RPO 从数据库最后一次成功回放的事务时刻算到故障，RTO 从故障算到读回完成。回执在同一目录的 `recovery-report.json` 留存，控制台显示实测值。超出阈值时保留恢复目标与回执，验收判定为未达标。新恢复生成第 2 版回执。摘要覆盖停止后的数据目录与目标内的冻结 WAL 副本，包含业务数据页、控制文件、清单和隔离配置。发布前和回执丢失后的对账都会重算摘要，发现改动则拒绝发布或补报。读取量取决于目标数据和 WAL 的实际大小，摘要输入限制为 `3 × max_bytes + 64 MiB`。第 1 版历史回执沿用控制文件、清单和隔离配置核验。滚动升级时先更新控制台和中心 API，再更新恢复连接器。启动已恢复实例前先完成对账。恢复暂停与提升仍需由站点在独立变更中处理。 [PostgreSQL 恢复目标设置](https://www.postgresql.org/docs/17/runtime-config-wal.html#RUNTIME-CONFIG-WAL-RECOVERY-TARGET)

`TestLivePostgresPITRApproval` 使用实际物理备份、WAL 和截止前后两笔业务交易。在独立 PostgreSQL 测试环境配置 `PLUMEGO_POSTGRES_PITR_PROFILE`、`PLUMEGO_POSTGRES_PITR_TARGETS` 和 `PLUMEGO_POSTGRES_PITR_WAL_DRIFT_FILE`。第三个变量应指向冻结仓库内尚不存在的测试归档文件。用例会在演练中创建、删除该文件，并故意改动目标数据页、WAL 和恢复配置以验证漂移拦截。API 验收 `TestAcceptanceDatabasePITR` 单独验证审批、续租、发布前撤权和回执。

## LNMP MySQL 与网站文件备份

### MySQL 自动归档

这是站点级定时归档。MySQL 使用专用数据目录和二进制日志目录，两者仅服务账号可访问。私有归档配置填写 `data_directory`、`log_directory`、`archive`、`server_uuid`、`first_log`、`mysqlbinlog` 和 `mysqlbinlog_sha256`。二进制日志索引使用默认的同名前缀，例如 `binlog.index`。为当前归档期指定已登记的第一份日志，归档目录初始为空，与 MySQL 源目录分开。

```sh
site-delivery mysql-binlog-archive -mysql-binlog-profile "$archive_profile"
```

部署 `deploy/site-delivery/systemd` 下的同名模板后，可启用 `plumego-mysql-binlog@站点.timer`。默认以 `mysql` 身份读取 `/etc/plumego/site-delivery/mysql-binlog/<站点>.json`，写入预建的私有目录 `/var/lib/plumego/mysql-binlog/<站点>`。每次最多归档 16 份已关闭日志，回执报告正在写入的日志、下一待归档位置和本次实际归档的摘要。归档校验工具使用 profile 固定的可执行文件。归档器发现连续性中断、来源变化或已有文件冲突会停止。定时任务会在持有同一归档目录锁时清理上次中断留下的暂存文件。没有新日志时也会同步归档目录，再报告已经追平。运维侧监控服务失败与 `caught_up=false` 的持续时间。

模板将健康状态保存在独立私有目录 `/var/lib/plumego/mysql-binlog-status/<站点>`。每次归档尝试原子更新检查时间、最后追平时间和已观测积压起点。归档失败立即反映为服务失败，连续积压达到五分钟时归档后的健康检查也会使服务失败。可在归档任务之外定期执行以下只读检查，发现超过五分钟没有完成检查的站点。更换归档期或配置时使用独立状态目录，原状态不会被新配置覆盖。

```sh
site-delivery mysql-binlog-health -mysql-binlog-profile "$archive_profile" \
  -mysql-binlog-status-directory "$status_directory"
```

检查输出 `healthy`、`lagging`、`stale` 或 `failed`，后三种返回非零退出码。两项时限可用 `-mysql-binlog-max-status-age` 和 `-mysql-binlog-max-backlog-age` 调整。积压以已关闭且尚未归档的日志为准，计时从首次发现积压开始。 [连接器归档状态采集](mysql-binlog-monitor.md)

按 RPO 规划数据库日志轮转和源保留期。定时器归档由 MySQL 关闭的日志，低写入量时可由独立数据库管理员定时轮转。每个归档期最多 4,096 份日志，开始下一归档期前先验证新基线。使用自动归档目录恢复时，恢复配置也须填写对应的 `server_uuid`，并提供经验证的日志范围及摘要。 [MySQL 二进制日志文档](https://dev.mysql.com/doc/refman/8.4/en/binary-log.html)

### MySQL 按日志位置恢复

对专用 MySQL 实例使用 `mysqldump --single-transaction --source-data=2` 取得带二进制日志起点的快照，在站点归档对应的连续日志。恢复终点使用业务核对过的事务边界位置。准备配置包含 `dump`、`dump_sha256`、`log_directory`、按顺序排列的 `logs`（每项含 `name` 和 `sha256`）、`stop_position`、`destination`、`mysqlbinlog` 和 `max_bytes`。转储、日志和目标父目录需保持私有权限。

```sh
site-delivery mysql-pitr-prepare -mysql-pitr-profile "$restore_profile"
mysql -h "$isolated_host" -u "$recovery_user" < "$destination/restore.sql"
```

准备命令核对快照起点、日志顺序和 SHA-256，使用同版本的 `mysqlbinlog` 验证日志校验和，在新目录生成单连接可回放的 SQL。输入日志和输出 SQL 分别受大小上限约束。回放目标使用隔离的空实例，站点操作员核对数据后安排流量切换。

#### 独立审批、回放和实测回执

为 Linux 连接器准备与源库同主版本的 `mysqld`、`mysql` 和 `mysqlbinlog`。连接器使用普通 OS 账号，目标父目录权限为 0700。设置 `operation_workers`、`operation_journal` 和 `mysql_pitr_profiles`，后者列出私有审批配置的绝对路径。

审批配置的 `restore` 字段使用上一节的准备参数。转储使用受信的单库 InnoDB 快照，指定 `--single-transaction --source-data=2 --no-tablespaces --set-gtid-purged=OFF`。提交连续的行格式日志。截止位置须等于未压缩 XID 提交事件的末尾字节位置，即下一事件起点。工具从该事件读取秒级 UTC 时间，计算恢复目标时保留这一精度。

另填写 `name`、`database`、`mysqld`、`mysql`、`mysqld_sha256`、`mysql_sha256` 和 `mysqlbinlog_sha256`。使用 `witness.table`、`key_column`、`before_key`、`after_key`、`column` 和 `sha256` 固定一笔截止前已提交的样本及一笔截止后才提交的排除样本。键须为整数，摘要使用前一笔样本文本列的 UTF-8 内容。填写故障观测时刻 `failure_at` 与阈值 `max_rpo_ms`、`max_rto_ms`。

```sh
site-delivery mysql-pitr-plan -mysql-pitr-profile "$approval_profile" -id restore-mysql > mysql-recovery-plan.json
```

在「应用交付」导入计划。独立审批人核对源转储摘要、日志集合摘要、截止位置和恢复目标。连接器验证批准的字节和日志校验和，在只有私有套接字的临时数据库中，用受限账号和同一连接回放转储与日志。两笔样本核对通过后删除回放账号并停机。写授权通过后重新计算完整恢复摘要。摘要一致后，再次复核审批与租约，核对暂存目录身份及回执，并通过文件系统的原子禁止覆盖操作发布。发布目录包括 `data/`、只启用本地套接字的 `my.cnf`、`replay-receipt.json` 和 `recovery-report.json`。新恢复生成第 2 版回执。摘要包含停止后的完整数据目录、回放回执和隔离配置。发布前和回执丢失后的只读对账都会重算摘要，源转储和日志离线后仍可核对。摘要输入限制为 `3 × max_bytes + 256 MiB`，预留 InnoDB 系统空间和回放后的数据增长。第 1 版历史回执沿用原有的配置、回放回执和系统文件核验。滚动升级时先更新控制台与中心 API，再更新连接器。启动已发布的隔离实例复验前，先完成只读对账。生产启用前另行配置账号和接入策略。 [MySQL 日志位置恢复](https://dev.mysql.com/doc/refman/8.4/en/point-in-time-recovery-positions.html)

RPO 从已回放的截止事务时刻算到故障，RTO 从故障算到样本读回完成。控制台显示实测值及超限项。超限时保留恢复目录和回执，验收判定未达标。用 `PLUMEGO_MYSQL_PITR_PROFILE` 指向可丢弃环境的审批配置可运行 `TestLiveMySQLPITRApproval`，核对跨日志回放、拒绝事务中截断、撤权、源文件离线和 InnoDB 表内容改动拦截。


MySQL 使用与 PostgreSQL 相同的数据库 profile 字段，`bundle` 指向 LNMP 制品。备份以 InnoDB 为范围，通过容器内的专用数据库账户读取。执行期间应暂停网站的数据库结构变更。快照写入本机受保护仓库，每份制品包含流式生成的 SQL、源镜像摘要、大小和内容校验和。

```sh
site-delivery mysql-backup -database "$source_profile"
site-delivery mysql-restore-plan -database "$recovery_profile" -id "$operation"
```

恢复使用不同站点的独立空库，两端固定相同 MySQL 摘要和数据库名。恢复期间目标 Compose 项目只运行数据库。将恢复配置加入连接器的 `database_profiles`，提交计划独立审批。恢复记录绑定已核验的容器身份及快照摘要。应用实际数据读回后再启动 Web 层。MySQL DDL 可能部分提交，失败后的非空目标须由操作员核验并新建独立恢复目标，连接器不会原地重放。

对 Linux 主机上由站点拥有的目录，用 `website-backup` 生成并校验站点文件归档。私有 JSON 包含 `name`、`root`、`repository` 和 `backup_id`。备份窗口内暂停文件写入以取得同一恢复点。目录快照只接收可见的常规文件和目录。恢复可在源目录已不存在时进行，先写入隔离暂存目录，校验整个制品后原子发布。建议复核权限和实际页面后再启用新目录。

```sh
site-delivery website-backup -website-backup-profile "$files_profile"
site-delivery website-restore -website-backup-profile "$files_profile" -destination "$new_site_root"
```

### 站点联合恢复点

在业务停写窗口内，把 `website-backup` 和 `mysql-backup` 或 `postgres-stream-backup` 的制品放到同一个私有仓库。站点文件备份配置的名称应与 Compose 应用名称一致。登记时校验两个制品的完整性、站点和数据库身份、窗口时间以及 Compose 版本。恢复点保留应用配置和凭据引用，凭据内容继续由站点单独管理。

私有恢复点配置示例如下。

```json
{
  "id": "before-release",
  "repository": "/absolute/private/repository",
  "bundle": "/absolute/private/bundles/website--v1/bundle.json",
  "files_backup_id": "files-before-release",
  "database_backup_id": "database-before-release",
  "window_start": "2026-01-01T03:00:00Z",
  "window_end": "2026-01-01T03:05:00Z"
}
```

```sh
site-delivery site-recovery-point-record -site-recovery-profile "$recovery_profile"
site-delivery site-recovery-point-verify -repository "$repository" -id "$point" -manifest-sha256 "$digest"
site-delivery site-recovery-point-retire -repository "$repository" -id "$point" -manifest-sha256 "$digest"
```

#### 联合恢复审批与 RPO／RTO 证据

准备一套隔离的 PostgreSQL 或 LNMP／MySQL 目标。只启动目标数据库容器，数据库须为空且未发布宿主机端口。断开数据库容器的网络，或使用只连接该容器的内部 bridge 网络。目标使用同名数据库和同一镜像摘要，恢复配置引用已登记联合恢复点中的数据库快照。为恢复目录准备一个仅站点账号可访问的父目录，目录本身由连接器创建。将联合恢复配置加入站点连接器的 `site_recovery_drills`，并启用 `operation_workers`。联合恢复独占该连接器的操作执行槽，防止并发的部署或数据库写入操作。

在私有配置中填写目标 `name`、`version`、`repository`、`point_id`、`point_sha256`、`database_profile` 与新 `destination`。以现场探针记录的故障时间填写 `failure_at`，使用 UTC 时间。填写 `max_rpo_ms`、`max_rto_ms`，以及准备好的两份业务样本。

- `file_sample` 是快照内的可见文件相对路径，限 1 MiB。`file_sha256` 是恢复前留存的样本摘要。
- `database_sample` 包含 `table`、`key_column`、整数 `key`、文本 `column` 和 `sha256`。连接器从恢复后的数据库中按键读取一条业务记录，按 UTF-8 文本核对摘要。PostgreSQL 读取 `public` 中的表。回执只记录摘要。

```sh
site-delivery site-recovery-drill-plan -site-recovery-profile "$drill" -id "$operation" > restore-plan.json
site-delivery site-recovery-drill-report -site-recovery-profile "$drill" -id "$operation" -manifest-sha256 "$approved_plan_sha"
```

先在控制台「应用交付」导入 `restore-plan.json`。独立审批人在同一张恢复单上核对恢复点摘要、故障时间、目标和两项阈值。连接器先从快照恢复并校验暂存的站点文件，在有效租约和审批下恢复数据库，再核对数据库业务记录和网站目录的完整摘要。对于 Compose，连接器从已批准的归档生成预期摘要，在文件发布前复验完整目录，并核对审批与租约。文件目录和 `recovery-report.json` 同时发布到批准的目标路径。先升级 API 和控制台，再升级连接器。新版连接器把验证过的报告写入原操作回执，项目成员可在该操作详情页查看实测 RPO／RTO、超限项、读回时间和样本摘要。旧回执继续显示原始结果，站点 CLI 可复查现场样本和已保存的报告。

RPO 从联合停写窗口起点算到故障观测时间，Compose 的 RTO 从故障观测时间算到网站目录完整读回和数据库样本核对完成，均向上取整为毫秒。回执记录实测值与阈值。任一指标超限时验收判定未通过，控制台显示「已恢复，未达到恢复目标」，已恢复的数据和报告可继续核对。此处测量止于隔离目标的数据读回。生产流量切换与外部业务探针有各自的现场验收。若数据库已恢复但文件目录未发布，操作会保留待核对状态，接管者仅做只读核验。

登记返回恢复点摘要。源配置目录迁走后，仍可用摘要复核两份制品并取回已登记的应用配置。使用 `website-restore` 恢复到新目录，并沿用对应的数据库审批恢复流程恢复到隔离空库。联合清单核对了制品属于声明的窗口，实际停写和业务读回由站点验收。活跃恢复点引用的制品受仓库保留策略保护。退役会归档清单并解除此保护，制品回收继续走原有的保留预览和执行流程。

## Redis 和 Valkey 的 RDB 快照

`cache-backup` 对绑定到固定镜像摘要的 Docker 容器执行 RDB 全量快照。只读核对引擎 ID、容器 ID、进程启动时间、数据库类型和 standalone 主节点角色。私有 profile 包含 `name`、`engine`（`redis` 或 `valkey`）、`engine_id`、`engine_socket`、`docker_binary`、`container_id`、`image`、`repository` 和 `backup_id`。备份客户端连接容器回环端口 `6379`。认证可填写容器内预挂载的密码 `auth_file` 及可选 ACL `username`，该用户须有读取 `INFO` 和发起同步的权限。全量同步会增加源实例负载，应安排备份窗口。

```sh
site-delivery cache-backup -cache "$cache_profile"
site-delivery cache-stage-restore -cache "$cache_profile" -destination "$new_cache_directory"
```

恢复在独立目录校验制品并生成 `dump.rdb`，已有目录会被拒绝。将文件交给使用相同镜像摘要的独立实例，核对键数、类型、TTL 和业务键值，再由操作员切换客户端。实例启动时应只加载本次 RDB，目标数据目录须独立并且没有旧 AOF。

### Redis 和 Valkey 的多段 AOF 恢复

`cache-aof-stage-restore -cache-aof "$profile" -destination "$new_cache_directory"` 将多段 AOF 恢复制品暂存到全新的数据目录。可用[离线采集命令](cache-aof-backup.md)从同一恢复点的冻结目录自动生成恢复配置和摘要，也可在可信环境中自行制备。私有 profile 填写 `recovery_point`、`engine`、原镜像摘要 `image`、总量上限 `max_bytes` 和 `shards` 数组。每项包含 `name`、私有 `directory`、`manifest_sha256` 和 `files`（各活动文件名到 SHA-256 的映射）。采用默认的 `appendonly.aof.manifest` 文件名。输入只包含清单中的活动基础文件和增量文件，所有文件和目录权限必须仅允许执行账号访问。

Standalone 使用一个分片且省略 `slots`。集群为每个分片提供 `slots`，每段使用闭区间 `{"first":0,"last":5460}`。所有 16384 个槽须恰好覆盖一次。命令核对清单顺序、文件摘要、容量和槽位，原子输出 `<分片>/appendonlydir` 和 `restore-receipt.json`。任一分片不符时拒绝整个恢复集。

用同一镜像摘要在隔离环境启动新实例，开启 `appendonly` 并关闭 `aof-load-truncated`，按回执检验各分片的键、类型和 TTL。集群恢复须另行建立新拓扑、分配批准的槽位并验证路由。恢复制品不包含旧集群的 `nodes.conf`，命令不自动采集 AOF 或切换客户端。

#### 审批执行与原生槽位恢复

使用 `cache-aof-restore-plan` 将同一恢复点的全部分片作为一个操作提交。它沿用上述私有 AOF 制品配置，并增加恢复目标 `name`、`engine_id`、`engine_socket`、`docker_binary` 和私有持久 `report_directory`。镜像须已按摘要安装在指定 Docker 引擎。配置 `window_start`、`window_end`、`failure_at`、`max_rpo_ms`、`max_rto_ms`，记录停写窗口、故障时间和恢复目标。

单节点恢复使用 Docker `none` 网络。集群恢复至少包含三个主分片，`slots` 必须无重叠地覆盖 0–16383。预先在现场建立仅供本次恢复使用的 IPv4 内部桥接网络 `--internal --opt com.docker.network.bridge.gateway_mode_ipv4=isolated`，加上 `dev.plumego.cache-aof.destination=<name>` 标签，并把完整网络 ID 填入 `network_id`。每个恢复容器使用全新的 Docker 数据卷。集群仅在这个桥接网内互通，容器没有公开端口。 [Redis Cluster 拓扑与槽位](https://redis.io/docs/latest/operate/oss_and_stack/reference/cluster-spec/) · [Docker 内部网络](https://docs.docker.com/reference/cli/docker/network/create/)

在私有配置的 `checks` 中按分片名指定 DB 0 的 `keys` 计数，以及最多 16 个 `witnesses`。样本包括 `key`、`type`、`dump_sha1` 和 `expiry_ms`，分别对应键、键类型、在同版本服务器上计算的 `redis.sha1hex(DUMP)`、以及 `PEXPIRETIME` 的绝对毫秒时间。永久键填写 `-1`。选择在恢复窗口内仍有效、原生序列化稳定的样本。连接器在上传前校验全部未启动分片的制品及各文件 SHA-256，关闭截断 AOF 容错，再核验所有槽位所有权、分片键数、样本与跨节点路由。审批预览和回执只显示摘要与计数，样本键及绝对路径仅保存在连接器配置中。

```sh
site-delivery cache-aof-restore-plan -cache-aof "$approval_profile" -id restore-cache > restore-cache.json
```

将私有配置路径加入连接器 `cache_aof_restore_profiles`，启用 `operation_workers` 与 `operation_journal`。在「应用交付」导入计划，由另一位审批人核对恢复点和摘要。创建容器、上传制品、启动及调整槽位时，连接器在授权返回后重新检查 Docker 引擎、隔离网络和目标身份。集群命令还核对原生节点 ID。最终授权后重新核验槽位与数据样本，再记录 RPO／RTO。撤权或命令失败后，核对旧操作再重新审批。新审批复用绑定一致的容器，继续未完成的加载或槽位重建。已运行分片可以下线其源归档，重试不会向这些分片重新上传。已创建但尚未启动的节点仍须校验并上传其源 AOF。已退出的容器需要现场对账。接入客户端和切换流量仍需独立业务审批。

#### 从控制台发起 Redis 或 Valkey AOF 恢复

在连接器已登记的审批 profile 中加入 `"console_recovery": true`。同一连接器中，登记给浏览器的恢复目标名称须唯一。升级中心服务并应用迁移后，运行启用了操作 Worker 和持久日志的连接器。

1. 项目管理员打开「应用交付」中的 Redis／Valkey AOF 恢复，选择引擎、恢复点和目标。目录展示分片数，制品路径、套接字和业务样本保存在站点配置中。
2. 连接器验证 Docker 引擎、镜像摘要、目标隔离，以及尚未启动分片的清单、活动基础文件和增量文件。长预检会续租，按 profile 的 `max_bytes` 限制本次待加载制品的总字节数。制品、目标或登记条件不满足时，可在修正后重新预检。
3. 使用预检结果提交，另一位项目管理员核对恢复点、制品摘要、分片和目标后审批。登记代次随计划固定，停用登记或修改配置会使已有计划失效。登记到网页的计划须从预检结果提交。
4. 连接器恢复到隔离实例，读回样本和槽位后记录实测 RPO／RTO。若中心未收到回执，即使源 AOF 目录已离线，连接器也可只读核对已启动的实例并补回原回执。停用网页登记后，已执行的恢复仍可对账，连接器须保留审批所绑定的恢复配置和现场回执。未启动分片缺少源 AOF 时，预检和执行都会在新写入前停止。已经启动的分片仍须通过最终数据及拓扑读回。客户端切换由单独的业务审批控制。

单机快照与 AOF 恢复读回均校验主节点角色和配置引擎。Valkey 必须提供 `valkey_version`，兼容 `server_mode` 和旧版 `redis_mode`，两者同时出现时必须一致。真实运行时与控制台审批的验证方法见[本地 AOF 恢复续办验收](../acceptance/local-recovery.md#redis-与-valkey-的-aof-恢复续办)。

## ClickHouse 原生全量快照

`clickhouse-backup` 对单台 ClickHouse 的业务数据库或指定表调用原生 `BACKUP`。私有 profile 包含 `name`、`database`、可选 `table`、`engine_id`、`engine_socket`、`docker_binary`、`container_id`、固定镜像 `image`、`backup_path`、`repository` 和 `backup_id`。`backup_path` 是容器内 ClickHouse 允许写入的专用备份目录，留足本地暂存空间。可选 `client_config` 指向容器中已挂载的私有客户端配置。多表业务应在备份窗口暂停跨表写入，以取得一致的应用恢复点。

```sh
site-delivery clickhouse-backup -clickhouse "$clickhouse_profile"
site-delivery clickhouse-stage-restore -clickhouse "$clickhouse_profile" -destination "$new_clickhouse_directory"
```

在独立目标上把校验后生成的 `backup.zip` 放入 ClickHouse 允许读取的备份目录，再执行对应的 `RESTORE DATABASE … AS …` 或 `RESTORE TABLE … AS …`。用业务查询核对记录、表结构与分区。

### 同一恢复点的分片

在业务暂停写入的窗口内为每个分片生成全量快照，分别记录实际分片编号和已校验的 `manifest.json` SHA-256。独立分片应使用不同的快照源名称。组恢复配置填写 `recovery_point`、共同的 `database`、可选的 `table`、固定镜像 `image`、RFC 3339 格式的 `window_start` 和 `window_end`、`shard_count` 和整个制品集的 `max_bytes`。从 1 起按序填写完整的 `shards`，每项包含 `number`、`source`、`repository`、`backup_id` 和 `manifest_sha256`。

```sh
site-delivery clickhouse-shards-stage-restore -clickhouse-shards "$shards_profile" -destination "$new_restore_directory"
```

命令核对全部清单、快照完成时间、表或库、镜像和制品哈希，任一分片失败时不会公开部分结果。成功后使用 `restore-receipt.json` 对照 `shard-NN/backup.zip` 逐分片加载到独立空目标，验证数据、分区及跨分片合计，再安排切流。窗口校验用于约束制品集合，跨分片业务一致性依赖备份期间的停写。该入口支持全量快照，增量链和 Keeper 拓扑另行恢复。

### ClickHouse 增量链

`clickhouse-chain-backup` 使用同一份 ClickHouse 源配置。第一次用新的 `backup_id` 建全量。随后指定新的 `backup_id`、上次链制品的 `base_id` 和 `base_manifest_sha256`。制品在备份前会核对上次链的全部片段，将所需基准备份临时放到 ClickHouse 容器内，再由 ClickHouse 执行带 `base_backup` 的原生备份。容器内的 `backup_path` 应已添加到允许目录并由 ClickHouse 运行账号写入。每条链最多 12 个片段，链制品自包含，保留末端制品即可独立暂存整条链。

```sh
site-delivery clickhouse-chain-backup -clickhouse "$source_profile"
site-delivery clickhouse-chain-stage-restore -clickhouse "$restore_profile" -destination "$new_directory" -manifest-sha256 "$manifest_sha"
```

在隔离的同镜像实例中，按回执 `chain.native_root` 创建专用目录，将所有 ZIP 放入该目录并授予 ClickHouse 读取权限。依赖引用使用固定的容器内路径。对最后一个 ZIP 执行原生 `RESTORE`，随后核验分区、行数和业务查询。发布新链需要仓库同时容纳上一链和新制品。 [ClickHouse 原生备份语法](https://presentations.clickhouse.com/2022-meetup60/new_features/)

### 全量与增量分片的统一审批恢复

项目管理员可在「本地资源 → 应用交付 → ClickHouse 恢复」选择分片备份或 Keeper 方案。应用迁移 `0414_local_clickhouse_preflights` 并升级 API、控制台和站点连接器。将现有私有审批配置登记到对应的连接器配置项，并设置 `"console_recovery": true`。选中方案发起预检后，站点读取固定的恢复点与目标。备份预检核验待恢复分片的全量载荷、增量链索引和逐段校验和。Keeper 预检验证实际连接端点、预期副本和数据基线。通过后须在三分钟内提交，由另一位审批人批准。控制台显示每个分片或副本的恢复范围及最终 RPO／RTO。

长预检续租并检查登记代次。撤销网页登记或变更配置会阻止旧方案取得新的写入授权。已有执行结果仍可只读对账。控制台目录只显示方案名称和数据库对象，连接器私有配置路径以及数据制品保留在站点。审批计划继续显示供审批人核对的 Keeper 路径、端点和副本。

为每个分片准备同镜像摘要的独立 ClickHouse 目标容器，Docker 网络模式使用 `none`，由连接器通过容器内的本地客户端执行。恢复整库时目标库须尚未创建。恢复单表时先创建目标库，目标表须为空位。各目标允许 ClickHouse 读写对应的私有备份目录。增量分片的 `backup_path` 与生成增量链时一致，以便读取原生备份中引用的基线文件。

在连接器上启用 `operation_workers` 和 `operation_journal`，将私有配置绝对路径加入 `clickhouse_restore_profiles`。配置填写 `name`、`recovery_point`、`database`、`target_database` 和受保护的持久 `report_directory`。单表恢复同时填写 `table` 与 `target_table`。用 `window_start`、`window_end` 约束本次停写备份窗口，填写故障时间 `failure_at`、`max_rpo_ms`、`max_rto_ms` 和制品总量上限 `max_bytes`。

`shards` 从 1 顺序编号，每项提供 `number`、`source`、`repository`、`backup_id`、`manifest_sha256`、`backup_path` 和 `target`。目标填写引擎、套接字、Docker 二进制、容器 ID 及固定镜像。分片的 `mode` 可为 `full` 或 `incremental`，同一计划可混用。增量项使用链末端制品。可选 `client_config` 指向容器内私有 ClickHouse 客户端配置。用 `witnesses` 为每个业务验收表登记 `table`、`rows`、`checksum` 和 `partitions`。后三项为十进制字符串，在停写窗口内根据源表的行数、`sum(cityHash64(tuple(*)))` 和活跃分区去重计数记录。目标表改名时在样本中填写目标表名。

```sh
site-delivery clickhouse-restore-plan -clickhouse-restore "$approval_profile" -id restore-clickhouse > restore-clickhouse.json
```

CLI 生成的计划也可在「应用交付」导入。由另一位审批人核对恢复点、目标和每个分片的制品。连接器先校验全部待恢复分片。逐分片取得上传与恢复授权后，重新检查隔离实例、目标空位和原生任务状态。派发前再比对该分片容器内全量 ZIP 或增量链所有 ZIP 的摘要。部分恢复后，可在管理员核对旧操作并关闭后重新审批。新请求以固定原生任务 ID 复用已有完成证据，只继续尚未发送的分片。任务状态不明确时保留请求记录及暂存制品供对账。最终授权返回后，重新读回所有分片的任务状态和业务样本，再发布统一回执。RPO 从停写窗口起点算到故障，RTO 从故障算到全组数据核验完成。回执复读沿用原测量时点。 [ClickHouse 备份和恢复](https://clickhouse.com/docs/operations/backup)

连接器失败日志记录操作 ID 和失败阶段。文件关闭和清理失败会随主错误一并返回。若原生执行响应丢失，连接器在私有回执目录保留未确认记录，随后以原生任务状态和业务样本核验结果记录对账结果。已完成的分片可在源备份仓库离线后继续只读对账。请保留原审批绑定的配置、目标容器及回执目录。续办时，已完成分片须在同一目标运行代次读回原生任务及业务样本，可以省去该分片的源归档。所有待派发分片仍须提供各自的归档，并在首个新派发前全部核验。暂存配额按本次待派发的归档合计。

在可丢弃环境用 `PLUMEGO_CLICKHOUSE_RESTORE` 指定全量和增量各一项的单表配置，运行 `TestLiveClickHouseRestore` 验收混合恢复、撤权后续作和制品损坏拦截。`PLUMEGO_CLICKHOUSE_RESTORE_WRITE_DRIFT=1` 会改写已上传的测试 ZIP，`PLUMEGO_CLICKHOUSE_RESTORE_READBACK_DRIFT=1` 会临时改名已恢复的测试表。用 `PLUMEGO_CLICKHOUSE_RESTORE_DATABASE` 指定隔离目标的整库配置，运行 `TestLiveClickHouseDatabaseRestore` 验收整库恢复与只读对账。

在隔离的 ClickHouse 25.8.33.6 上复验了混合分片续办。撤下待恢复分片的仓库后，预检和执行均拒绝继续，执行未取得新写入授权。恢复该仓库后，撤下已完成分片的仓库，控制台预检沿用原计划绑定，重新审批后仅处理余下分片。全部源仓库离线后，仍可通过原生任务和业务样本只读对账。

### 从存活副本重建 Keeper 元数据

在隔离环境启动新的 Keeper 集群，将保留本地数据的 ClickHouse 副本指向新集群，确认复制表进入只读。配置填写 `name`、`database`、`table`、`replicas`。每个副本提供容器和镜像身份、`keeper_path`、`keeper_name`、`replica`、`minimum_rows`，可选 `client_config`。分片由 Keeper 路径区分。停止业务写入后运行计划并核对回执。

```sh
site-delivery clickhouse-keeper-plan -clickhouse-keeper "$topology"
site-delivery clickhouse-keeper-restore -clickhouse-keeper "$topology" -manifest-sha256 "$approved_plan_sha"
```

执行只对匹配基线的只读副本运行 `SYSTEM RESTORE REPLICA`。回执要求复制队列排空、副本成员与配置齐全、同分片副本的行数和校验一致。该流程从存活的复制表本地数据重建其 Keeper 元数据。Keeper 集群部署、ACL 和其他应用协调数据的恢复由站点另行完成。 [ClickHouse 复制表系统命令](https://clickhouse.com/docs/sql-reference/statements/system#restore-replica)

#### 统一审批与分片验收

连接器启用 `operation_workers` 和 `operation_journal`，在 `clickhouse_keeper_approvals` 登记私有审批配置文件。审批配置的 `topology` 使用上一节的副本清单。用 `keeper_endpoints` 为每个 Keeper 逻辑名称登记目标集群的 `host:port` 列表，并准备权限为 0700 的持久 `report_directory`。配置 `recovery_point_at`（最后一次已核验业务数据的时间）、`failure_at`、`max_rpo_ms` 和 `max_rto_ms`。所有副本须停止业务写入。ClickHouse 执行账号须能读取目标表、`system.replicas`、`system.zookeeper` 和 `system.zookeeper_connection`，以及对目标表执行 `SYSTEM RESTORE REPLICA`。

```sh
site-delivery clickhouse-keeper-approval-plan -clickhouse-keeper-approval "$approval_profile" -id restore-keeper > keeper-approval.json
```

CLI 生成的计划也可在「应用交付」导入。独立审批人核对预览中的分片、路径、端点、副本容器以及行数和校验值。获得写授权后，连接器重读 Keeper 端点、容器启动代次、副本状态和数据基线，再发出重启或恢复命令。授权期间发生变化时，旧审批无法派发。已经恢复的副本可继续参与验证。收到不明确的执行结果时，先只读核对副本状态。若部分副本恢复后租约结束，由独立管理员核对现场并关闭旧操作，再提交新计划审批，已恢复副本只参与核验。

如果替换 Keeper 时 ClickHouse 副本仍在运行，可在私有审批配置中设置 `"restart_read_only_replicas": true`，将原生 `SYSTEM RESTART REPLICA` 纳入审批。执行账号需要相应权限。连接器只为确认已丢失 Keeper 节点登记的只读副本重建会话。恢复前重新检查端点、只读状态、数据行数和校验值，再次确认恢复命令的写入授权。审批预览会标明这一步。 [ClickHouse 副本恢复命令](https://clickhouse.com/docs/reference/statements/system#system-restore-replica)

全部预期副本恢复读写、成员一致且队列排空后，再复查原行数和校验值。RPO 从最后一次已核验业务数据的时间算到故障，RTO 从故障算到此次读回完成。回执写入私有报告目录，返回传输丢失后可通过只读对账取回。恢复目标未达标时保留已恢复集群及报告，现场复核完成后再恢复业务写入。 [ClickHouse Keeper 会话表](https://clickhouse.com/docs/reference/system-tables/zookeeper_connection)

`TestLiveKeeperApproval` 使用可丢弃的复制表和空 Keeper。设置 `PLUMEGO_KEEPER_APPROVAL` 指向审批配置，此用例使用 `restart_read_only_replicas: false`。启用 `PLUMEGO_KEEPER_REQUIRE_MULTISHARD=1` 要求两分片各两副本且行数不同，启用 `PLUMEGO_KEEPER_RESTART_DURING_AUTHORIZATION=1` 会在授权回调中重启首个测试容器。用例覆盖旧审批拒发、首副本恢复后撤权、只读检查及重新审批剩余副本。使用另一套空 Keeper 和启用 `console_recovery` 的配置运行 `TestLiveClickHouseConsoleWorkflow/keeper`，验证控制台审批和回执丢失后的对账。该配置可启用会话重建。


## 站外仓库和每日备份

`snapshot-upload` 与 `snapshot-fetch` 处理流式网站、MySQL、PostgreSQL、ClickHouse、Redis 和 Valkey 制品。准备仅执行账号可读的 rclone 配置，配置一个 `crypt` remote 及其对应的 S3、SFTP 或 WebDAV 后端。生产环境应校验 HTTPS 证书或固定 SFTP 主机公钥。传输 profile 填写 `repository`、`backup_id`、`rclone`、`config`、`remote`、`backend` 和项目独占的 `prefix`。上传先写加密载荷并回读核对，再发布清单。取回时指定成功回执中的 `manifest_sha256`，校验清单和载荷后再提交本地快照。

```sh
site-delivery snapshot-upload -snapshot-transfer "$transfer"
site-delivery snapshot-fetch -snapshot-transfer "$recovery_transfer" -manifest-sha256 "$digest"
```

Linux 和 macOS 使用仓库内的私有暂存目录保存已下载的字节。中断后用相同备份 ID 和 `manifest_sha256` 重新运行 `snapshot-fetch`，从现有位置继续读取。完整核对长度和 SHA-256 后才发布到恢复目录，回执的 `resumed_bytes` 记录复用的下载长度。若已发布同一份校验通过的制品，重复请求返回原有结果。要释放弃用的部分下载，可用 `snapshot-discard-fetch` 和同一份传输配置、清单摘要清理。已发布的快照不受影响。

上传重试会核验并复用已写到远端的有效载荷，再发布清单。回执丢失后可按仓库前缀[查找清单并只读验证载荷](remote-snapshot-catalog.md)。传输配置可设置 `bandwidth_bytes_per_second`，为 rclone 每次传输指定速率上限，省略或设为零使用默认速度。[rclone 速率单位](https://rclone.org/docs/#bwlimit-bwtimetable)

`protection-tick` 每日计划包含 `name`、IANA `timezone`、`at`（24 小时制 `HH:MM`）、`missed`（`latest` 或 `skip`）、`source`（`website-files`、`mysql`、`postgresql`、`clickhouse`、`redis`、`valkey`、`cloud-manager-panel` 或 `site-recovery-bundle`）和 `source_profile`。配置 `transfer_profile` 可在本地制品完成后加密上传。由站点定时器每五分钟串行触发，`skip` 只在计划时间后五分钟内运行，`latest` 可补最近一次计划。每天生成一个稳定的快照 ID，重复执行复用同日制品，复用远端回执前核对当前清单和载荷是否存在。 [定时复制联合恢复点](remote-snapshot-catalog.md#定时复制联合恢复点) · [站外备份对账](remote-snapshot-catalog.md#定时备份回执对账)

```sh
site-delivery protection-tick -schedule "$protection_schedule"
```

### 本地仓库配额与保留

Linux 和 macOS 站点可在已有私有仓库根目录放置仅所有者可读的 `.snapshot-policy.json`。启用前更新访问该仓库的所有 `site-delivery` 进程。仓库须位于支持文件锁和原子改名的文件系统上。

```json
{
  "version": 1,
  "max_bytes": 107374182400,
  "max_snapshots": 40,
  "retain_days": 14,
  "retain_last": 2
}
```

`max_bytes` 按仓库中制品载荷的逻辑字节数计量，包含中断后留存的暂存和待回收载荷。`max_snapshots` 限制已发布的制品数。两项为零时分别表示不限额。设有 `retain_days` 时，每组至少保留 `retain_last` 份通过校验的恢复点。分组按引擎、源实例、数据源、数据库和镜像确定。保留计划按 UTC 日期执行，保留窗口内的制品不受份数影响。可选 `retain_weekly`（0–520）和 `retain_monthly`（0–120）在相应数量的已结束 UTC 自然周和自然月内，为每组逐期保留最新且通过校验的恢复点。自然周从周一开始。同一份制品可同时满足周、月和日龄规则，空档不补选。损坏或不识别的制品保留供人工处理。启用保留策略后，可在 `protected` 数组中用 `id` 和 `manifest_sha256` 固定恢复基线，摘要取预览中的清单摘要。找不到制品、摘要不符或载荷验证失败时，编号列入 `unverified`，该编号已有的数据保留且不计入最低份数。若同一清单已移入待回收目录，新保护会暂停回收并由管理员核查，制品仍处于退役状态。活动联合恢复点或项目数据保护项核验失败时会阻止整批回收。手工保护项可通过 `require_verified_protection` 启用相同行为，详见[保护项核验](snapshot-reclaim.md#保护项核验)。

```sh
site-delivery snapshot-repository-status -repository "$repository"
site-delivery snapshot-retention-plan -repository "$repository"
site-delivery snapshot-retention-apply -repository "$repository" -retention-sha256 "$reviewed_plan_digest"
```

达到配额会拒绝新快照，定时备份不会自动删除数据。应用保留计划时会重新校验受保护的恢复点和候选，仓库制品、策略或日期变化时重新生成计划。文件先原子移出恢复目录，再回收空间。回收中断后，重新生成计划可继续处理待回收项。遇到 `blocked_reclaim` 时参照[本地快照回收核查](snapshot-reclaim.md)。该策略适用于本地仓库，包括旧格式 PostgreSQL 制品。远端 S3、SFTP 和 WebDAV 可单独[预览和执行保留策略](remote-snapshot-catalog.md#站外保留与回收)。

## 私网 Kubernetes 和 k3s 首次安装

在集群网络内部署现有的[私网站点连接器](../inventory/local-connectors.md#纳管私网-kubernetesk3s)。将应用安装配置文件加入连接器的 `kubernetes_installs`。配置包含 `site`、`writer_profile` 和 `install`。install 包含 `application`、`namespace` 和 `replicas`，可选择以下引用。

| 字段 | 目标 |
| --- | --- |
| `config_map` / `secret` | 同一命名空间内已有的 ConfigMap 或 Secret |
| `storage` | `storage_class`、`size` 和 `mount`。创建 RWO PVC，持久应用使用单副本及 Recreate 策略，挂载路径在 `/data` 下 |
| `ingress` | `class`、`host`、`tls_secret`，引用已有的 Ingress Controller 和 TLS Secret |
| `database_host` | `web-postgres` 引用同命名空间已有的 PostgreSQL Service。密码来自 `application.database.credentials` 对应 Secret 的 `password` 键 |

模板使用非 root UID 10001、禁止提升权限且不挂载 ServiceAccount 令牌。镜像应支持该 UID，并在 1024 及以上端口监听。计划绑定集群和工作负载命名空间的 UID、站点身份、读取及写入账号、镜像摘要、端口、存储和入口。读取账号须能读取两个身份命名空间及指定 Deployment、Service、PVC、Ingress。独立写入账号只在目标命名空间拥有对应资源的 `create`，另需读取两个命名空间及执行 SelfSubjectReview。若命名空间跨租户共享，使用独立命名空间限制该账号可创建资源的范围。

```sh
go run ./cmd/site-delivery kubernetes-install-plan -collector "$connector" -name "$app" -version "$version" -id "$operation"
```

提交操作并审批后，连接器使用 API dry-run 校验所有缺失资源，在每次创建前重新核对授权。完成回执要求应用 Deployment 就绪、PVC 已绑定且批准的对象已存在。Ingress 配置就绪后，还需从实际入口验证 DNS、证书和服务路径。

### 从 CSI 快照恢复到新卷

在新应用的 `storage` 下增加 `snapshot: {"name":"site-snapshot","uid":"<volume-snapshot-uid>"}`。快照与目标应用在同一命名空间。目标 `storage_class` 的 CSI 驱动须与快照内容一致，`size` 须至少达到快照的恢复容量。使用新的应用名以创建独立的 PVC 和 Deployment。已有同名资源按安装归属和配置检查，源 PVC 不参与写入。

安装计划绑定快照 UID、快照内容 UID、存储类 UID、驱动和快照后端句柄的摘要。连接器核验快照与内容双向绑定且都为就绪。目标 PVC 的写授权返回后、提交创建请求前，再核对快照与存储类。身份或就绪状态变化时拒绝派发，并在连接器日志中记录 `install_snapshot` 阶段。读取账号另需 `get` 目标命名空间的 `volumesnapshots` 和指定的集群级 `volumesnapshotcontents`、`storageclasses`。执行账号沿用安装的权限。需要支持快照恢复的 CSI 驱动、Snapshot CRD 及控制器，k3s 默认 local-path 存储不提供此能力。

Kubernetes 的 PVC 数据源按快照名称引用。应限制快照删除和替换权限，并保留源快照至目标读取数据和对账完成。回执检查卷是否绑定和应用是否就绪。流量切换前核对应用实际数据，并记录恢复点及恢复耗时。

执行中断后，连接器只读检查已落地的对象。若一部分资源尚未创建，待租约过期并核对现场后，由独立管理员结束旧的待对账操作，再提交同一配置的新操作 ID。新操作仅创建缺失项。任何同名对象缺少匹配的安装标识或配置已变化时都会阻止写入。

初次安装完成后，以同一镜像执行一次[发布](../inventory/local-connectors.md#发布和回滚私网-kubernetes-应用)，把初始版本登记为可回滚版本。后续发布及回滚按镜像摘要执行，使用此模板的容器名 `web`。

## 控制台提交、审批和对账

在「本地连接器」打开站点快照，再选择「应用交付」。操作员粘贴站点命令输出的操作请求 JSON，审批人检查目标、版本、操作和计划摘要后处理。管理员可取消未执行的操作，或在租约结束并核对现场后关闭待对账操作。交付页可以查看最新回执，并从同一站点快照进入容器／Pod 监控，查看实际工作负载、日志诊断与告警。站点应用目录按项目读取连接器最近一次观测到的环境。操作员可填写 LNMP 版本、镜像摘要和卷引用，下载应用 JSON，再由站点命令预检、生成制品和提交审批。

## 静态文件、站点诊断和计划备份

静态网站从专用文件目录生成可重复构建的 OCI 上下文。目录必须包含 `index.html`，最多 4096 个常规文件、总计 64 MiB。打包会拒绝隐藏项和符号链接，运行镜像内的服务以非 root 用户启动并关闭目录浏览。构建新镜像时，使用按 SHA-256 摘要固定且自带 `node` 的 Node.js 24 基础镜像。通过站点已有的容器镜像仓库发布并记录摘要，然后使用 `web` 模板、端口 `8080` 和就绪路径 `/readyz` 安装或升级。

```sh
umask 077
site-delivery static-pack -source "$site_directory" -base-image "$pinned_node" > "$context_tar"
docker build --network=none -t "$site_tag" - < "$context_tar"
site-delivery diagnose -bundle "$bundle" -database "$database_profile"
```

诊断以只读方式检查回环 HTTP 和可选 PostgreSQL 连通性，分别报告 Web 与数据层结果。应用日志、历史用量与告警通过容器或 Pod 监控查看。站点文件的历史版本按 OCI 摘要回滚，PostgreSQL 数据用独立恢复操作保护。

计划备份配置含 `name`、`database_profile` 和 `interval_minutes`。使用操作系统定时器定期运行 `site-delivery backup-schedule-tick -schedule "$schedule"`。有效间隔为 5 到 10080 分钟，按 UTC 固定间隔生成快照 ID，同一时段重复调用会复查已有快照。站点定时器应串行运行该命令。停机跨越多个时段时只补当前时段；由站点定时器记录退出状态，并在失败后重新运行。异地存储及保留策略仍由站点的备份存储负责。

## 与站点运行环境联动

运行在 Colima Docker 后端或 Lima 虚拟机内的 Compose 应用，使用对应引擎的 socket、引擎 ID 和站点连接器。连接器及 Caddy 应当从应用回环端口可达的同一侧运行。VM 启停沿用[本地连接器的独立审批](../inventory/local-connectors.md)，应用启停使用 Compose 的 `start`／`stop`。Colima 的 containerd 工作负载使用[容器监控](../resources/container-monitor.md)。对运行在 Colima Kubernetes 或其他可访问的私网测试集群中的应用，使用对应集群的 Kubernetes 安装配置。

## Linux 主机服务与限定目录

将命令安装到站点执行账号可访问的位置。对于计划备份，可把 [systemd 用户单元](../../deploy/site-delivery/systemd)安装到站点用户的 systemd 配置目录，将二进制安装到 `/usr/local/bin/site-delivery`。将私有计划保存为 `~/.config/plumego-site/backup/<名称>.json`，用 `systemctl --user enable --now plumego-site-backup@<名称>.timer` 启用。站点账号需要能访问对应 Docker 引擎和备份目录。

主机服务配置包含 `name`、`version`、`unit`、`systemctl`、`host_sha256` 和 `fragment_sha256`。只接受放在 `/etc/systemd/system` 的站点专用 `plumego-site-*.service`，直接固定单元文件摘要，并拒绝额外 drop-in 及待 reload 的配置。站点管理员负责安装单元，并给连接器和其运行账号授予必要的单元权限。平台通过独立审批执行启停或重启。回执核对批准主机及该次开机上的服务状态。服务执行账号的权限不会凭操作获批而扩大。 [网页审批与对账](host-service-control.md)

```sh
site-delivery service-host-id
site-delivery service-status -service "$service_profile"
site-delivery service-plan -service "$service_profile" -action restart -id "$operation"
```

把配置加入连接器的 `service_profiles` 后提交计划。站点服务以持续运行的进程为验收对象。外部管理员也应通过同一操作链变更单元，避免与已审批操作并发写入。

### 原生项目发布与回滚

连接器可开启[原生项目网页发布](project-release-console.md)，直接在项目详情发起预检、发布和回滚审批。

每个可发布的版本保留独立的项目描述和制品。为该版本创建私有发布描述，各版本共用同一个权限为 0700 的 `journal` 目录。

```json
{
  "name": "billing",
  "version": "v2",
  "host_sha256": "<service-host-id 输出的主机摘要>",
  "project_profile": "/var/lib/plumego/billing/v2/project.json",
  "systemctl": "/usr/bin/systemctl",
  "systemd_analyze": "/usr/bin/systemd-analyze",
  "journal": "/var/lib/plumego/billing/release-journal",
  "readiness_url": "http://127.0.0.1:8080/readyz"
}
```

将各版本的发布描述登记到站点连接器的 `project_release_profiles`，启用操作 worker。通过 `site-delivery project-release-plan -project-release "$profile" -action deploy -id "$operation"` 生成审批单，选用曾成功发布的版本并将动作设为 `rollback` 可发起回滚。

站点验证制品摘要和候选单元，核对审批时的主机、单元和运行代次，先保存旧单元，再原子更新并重启指定服务。新的 systemd 调用必须连续保持运行才记为成功。接管外部单元应先完成现场核验，发布入口只接收以该项目名生成的单元。

可选的 `readiness_url` 随制品绑定到审批摘要。使用项目独占的回环 HTTP 端口和无副作用的就绪路径，可以在就绪处理器检查数据库等业务依赖。只接受回环 IP 和显式端口，不使用代理、重定向或凭据。启动后最多等待 12 秒取得一次 2xx，并确认 systemd 运行代次未变，才记录就绪回执。无法启动、超时或探针失败时恢复旧单元和先前的运行状态。若进程中断且就绪回执未落盘，操作保持待对账，由管理员核对实际版本及服务状态。需要核对实际响应的版本时，可启用[版本化就绪探针](project-release-console.md#版本化就绪探针)。

在站点连接器的「应用交付 → 原生项目列表」选择项目，可查看主机观测、已登记版本的 systemd 单元摘要和发布／回滚记录。详情可导入本项目的发布或回滚计划，并打开原审批单及回执。发布记录按申请时间倒序分页，保留只有历史记录的项目，能继续回查审批及回滚结果。

连接器按登记的候选单元全文和 systemd 实际状态识别运行版本。单元未部署、已停止或内容偏离候选配置时，详情分别显示对应状态。主机离线或快照超过 90 秒会标记观测过期。发布回执和主机观测各自保留，制品内容完整性与 HTTP 就绪性由发布流程验证。部署时先让新版 API 完成迁移 `0405_local_native_project_history` 并就绪，再升级控制台和站点连接器。

限定目录的文件配置包含 `name`、`version`、`root`、`destination` 和 `source`。根路径及目标父目录须为用户私有目录，目标是相对路径，源文件为已有的私有常规文件。每次审批可原子发布一个不超过 4 MiB 的新文件。文件列表只输出相对路径及大小。发布使用操作专属工作区，不覆盖已有文件。站点更新时，把新版本文件用于静态构建流程。

```sh
site-delivery files-list -files "$files_profile"
site-delivery files-publish-plan -files "$files_profile" -id "$operation"
```

把文件配置加入连接器的 `file_profiles`。操作只提交绑定目标和内容摘要的计划，文件正文保留在站点。

## 站点文件工作区命令

### 控制台浏览

先应用迁移 `0396_local_workspace_reads`，再更新 API、告警控制器和站点连接器。Linux 或 macOS 连接器在私有配置中通过 `workspaces` 显式登记名称和工作区配置路径。单个连接器最多登记 16 个工作区。每份工作区配置仍使用 `{"root":"/absolute/private/site"}`，根目录由工作区服务账号独占。

```json
{
  "token_file": "/absolute/private/connector-token",
  "workspaces": [
    {"name": "site-files", "profile": "/absolute/private/site-workspace.json"}
  ]
}
```

项目管理员在「基础设施 → 本地资源 → 连接器详情 → 站点文件」选择工作区，分页浏览可见目录和常规文件，并预览最大 128 KiB 的 UTF-8 文本。浏览器以纯文本显示内容。隐藏路径和符号链接不会出现在列表中。连接器不上传本地根目录绝对路径。站点读取结果用每次请求的浏览器临时密钥密封，页面内解密，中心仅暂存密文以及请求所需的目录、文件及任务元数据。读取任务仅供请求人访问，三分钟后过期，过期任务由告警控制器清理。每个项目最多同时保留 32 个未过期读取任务。

工作区路径导航可返回任意上级目录。筛选按不区分大小写的名称片段匹配当前目录，名称排序按文件名的 UTF-8 字节顺序进行，筛选和排序都在站点生成分页前执行。变更条件后从第一页开始，进入其他目录时清除旧筛选。API 和连接器需要一起升级才能处理目录筛选及倒序。原有浏览请求继续使用现有格式。

控制台仅在登记根目录所属的挂载内列目录、预览和编辑。嵌套挂载不会出现在控制台列表中。需要纳管的挂载应单独登记为工作区。Linux 连接器通过 `/proc/self/fdinfo` 读取实际文件描述符的挂载身份，同一设备上的 bind mount 也会被隔离。macOS 使用文件描述符所属的文件系统身份。

发布环境使用 HTTPS 保持浏览器安全上下文。目录、配置文件、挂载或角色发生变更时，刷新工作区列表后重新读取。站点可配置[文件写入权限](workspace-write-permissions.md)，项目管理员可在工作区查看[文件操作记录](workspace-operation-history.md)。

### 控制台文件下载
[批量下载 ZIP 与中断恢复](workspace-zip-download.md)
应用迁移 `0404_local_workspace_transfer_limit`，并同步升级 API、站点连接器和控制台。项目管理员可下载工作区内最多 256 MiB 的常规文件，包含二进制和空文件。连接器以 128 KiB 为一段读取，将文件代次和偏移绑定到加密回执。浏览器拿到文件代次后最多并行申请四段，按偏移顺序接收。中心仅暂存密文。浏览器读完或取消一段后释放任务，断联残留按三分钟过期规则清理。

暂停、网络中断或刷新后，可在同一浏览器登录会话的其他标签页打开工作区的「下载续传」，查看文件、已缓存字节、进度和到期时间，并继续或清除断点。列表随当前读取范围切换。打开下载面板时只解密进度索引，开始续传后在文件锁内重新校验缓存分段和源文件版本。文件大小与选中记录不符时需关闭下载并刷新目录后重新选择。若旧断点仍存在，请先清除该断点或从头下载。清除断点同时移除浏览器保存的分段。旧版断点先通过打开原文件恢复，新写入的分段会进入列表。依赖旧标签页密钥的断点需在原标签页完成迁移。同一文件的传输在标签页之间串行执行。连续读取时，连接器交付分段后等待 150 毫秒再取任务，无后续分段时依次等待 300 和 600 毫秒，然后回到常规两秒轮询。每批重新读取凭据与挂载配置。浏览器对携带文件版本的分段请求先等 300 毫秒再查询结果，仍未就绪时退至 600、900 毫秒。浏览器加密暂存已校验的分段，保留一小时，总量约 512 MiB。源文件变更后需重新下载。64 MiB 以内在浏览器组装后保存。更大的文件需要支持直接保存文件的浏览器，先选择目标，浏览器分段写入并在全部通过校验后保存，暂停或失败时放弃本次未完成的写入。浏览器存储空间不足时会提示，仍可继续写入本次目标。

### 控制台文件上传

应用迁移 `0422_local_workspace_stream_upload_limit`，并同步升级 API、站点连接器和控制台。为工作区设置 `"allow_upload": true`，使用已有的 `edit_key_file` 和带租约的操作 worker。项目管理员可上传最多 256 MiB 的文件。浏览器以最多 1 MiB 每次读取来计算整文件 SHA-256，再按 128 KiB 分段加密。默认每项目最多四份有效待处理上传，按声明大小合计预留最多 256 MiB。草稿一小时后过期，已过期或终态上传的密文清理后释放剩余预留。超过 16 MiB 的上传审批后支持续租，站点执行窗口最多 15 分钟，同时受审批和草稿有效期约束。 [配置项目上传配额](workspace-upload-quota.md)

暂停、断网、离开面板或刷新后，可在同一浏览器登录会话的其他标签页重新打开该工作区的上传。浏览器只保存加密的草稿元数据。未传完时重新选择名称和内容一致的原文件，浏览器查询服务端后从已确认的偏移继续。上传、提交和撤销在标签页之间串行执行。换账号或重新登录会得到独立的缓存范围。同一账号重新登录后，可从[找回上传草稿](workspace-upload-batch.md#找回上传草稿)恢复仍有效的服务端断点。升级前已有上传断点时，先在原标签页打开上传面板完成迁移。浏览器存储或 Web Locks 不可用时，可在打开的面板内续传。

在文件工作台打开「上传草稿」，可以按路径和原操作编号找到同一工作区的多个草稿。打开列表或点击「刷新上传进度」会重新读取本地加密草稿，并以最多三个并发请求核对服务端已收字节、到期时间和提交状态。服务端没有记录时可能尚未开始或已过期，已尝试提交的草稿须核对原申请。可按传输状态快速勾选文件。跨标签页续传需要同一浏览器和登录会话，重新选择原文件后按服务端确认的偏移继续。选择已有草稿后可续传、提交审批或撤销，也可返回列表创建新上传。每次只操作所选编号；切换草稿时会保留其他断点。项目制品选择器继续使用其制品目录专属的草稿范围。

「批量上传」支持一次选择最多 20 个不同名称的文件。上传草稿可批量续传、申请审批或撤销。详见[工作区批量上传与撤销](workspace-upload-batch.md)。

上传完成后提交审批，审批人在「应用交付」核对路径、文件大小和内容摘要。连接器按分段写入站点暂存文件并计算摘要，通过校验和写入授权后原子发布，随后读回大小和 SHA-256。目标已有同名文件时保留现有内容。「关闭上传」保留草稿，「撤销上传草稿」删除尚未提交的草稿。已提交的审批单在「应用交付」处理。

提交响应丢失时，申请人可在同一浏览器登录会话重新打开上传面板。浏览器为已尝试提交的草稿保留加密的回执查找信息，最长 24 小时。暂存清理后，原编号的 GET 查询仍可返回 `submitted: true` 和已上传的完整字节数，响应省略草稿过期时间。控制台确认提交状态后清除本机断点和查找信息。若浏览器持有旧草稿并尝试撤销已经提交的上传，API 返回 409，控制台同样通过只读查询恢复原操作编号。API 客户端仍可用原编号重试提交以取回同一操作单。部署时先更新 API，再更新控制台。

从项目发布的制品选择器重新打开上传面板时，恢复的原操作编号会自动填入制品候选项。项目发布仍须等待站点写入成功并校验制品回执。

### 控制台文本编辑

应用迁移 `0397_local_workspace_edits`。在站点目录之外生成私有 P-256 PKCS#8 密钥，例如执行 `(umask 077 && openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$edit_key")`。连接器配置须与登记的站点账号、工作区和私有操作日志目录匹配。

```json
{
  "token_file": "/absolute/private/connector-token",
  "operation_workers": 1,
  "operation_journal": "/absolute/private/operation-journal",
  "workspaces": [
    {
      "name": "site-files",
      "profile": "/absolute/private/site-workspace.json",
      "edit_key_file": "/absolute/private/workspace-edit.pem"
    }
  ]
}
```

项目管理员打开已有的 UTF-8 文件，编辑最多 128 KiB 的内容并提交审批。浏览器用该工作区公钥加密内容，申请同时绑定项目、连接器、工作区代次、相对路径和新旧 SHA-256 摘要。审批人在「应用交付」核对路径与摘要后批准。中心最多保留每项目 32 份有效密文，密文一小时后失效，终态和过期密文由告警控制器清理。密钥轮换或工作区身份变化后需重新预览并提交。

编辑者可在提交前展开「预览差异」，按原文件和拟提交文件的行号查看增删，并核对行尾换行。大范围变更可直接查看两个完整版本。统一使用 CRLF 或 CR 的原文件会保留对应行尾，混合换行的改稿使用 LF，并在预览中显示变化。差异在当前浏览器内计算。

站点连接器使用租约提取密文，确认项目权限、有效审批和文件原摘要后，保留原版本并原子替换文件。控制台通过「应用交付」查看写入授权与版本确认回执。原摘要不符时操作拒绝写入。连接器在回执不确定时复查目标摘要，已生效的编辑可补回执，否则交由管理员核对。站点账号应独占工作区，外部发布工具和站点命令应与浏览器编辑串行运行。

### 控制台批量复制

应用迁移 `0400_local_workspace_copy` 后，可在指定工作区设置 `allow_copy: true` 并启用带租约的操作 worker。项目管理员可选当前目录中最多 20 个常规文件，每份最多 256 MiB。填写同一工作区内的已有目标目录，使用 `.` 指向工作区根目录。预检读取源文件大小和摘要，审批单逐项显示源路径、目标路径和大小。

同一批次在事务中一次登记，重试沿用原审批单 ID。站点执行时重新核对文件大小、摘要、挂载和写授权，文件字节只在站点内分段复制。同名文件保留，其他批准的项可独立完成。执行回执丢失时，连接器按获准的目标路径、大小和摘要对账。超过 16 MiB 的操作使用可续期的执行租约。升级 API、控制台和连接器即可使用新的上限，无需追加迁移。旧审批单或 API 未提供 `size` 的申请继续使用 16 MiB 上限。

### 控制台批量移动和重命名

应用迁移 `0402_local_workspace_move` 并为工作区设置 `allow_move: true`。启用带租约的操作 worker。移动操作填写同一工作区内的已有目标目录，重命名为每份所选文件填写新的文件名。每批最多 20 个常规文件，每份最多 256 MiB，所有项目独立审批。源路径、目标路径、文件大小和内容摘要随计划绑定。续租与旧审批兼容规则和复制相同。

站点先确认目标不存在并写入操作记录，再发布指向同一文件的目标条目。在源文件移除前再次核对文件身份和执行租约。若执行中断且两个路径都存在，保留两个路径和操作记录，控制台显示待对账。管理员核对文件后，用独立审批处理多余条目。同名目标始终保留。已移动但回执丢失时，连接器只读核对目标文件身份和摘要。

### 工作区 ZIP 归档与解压

应用迁移 `0403_local_workspace_archive`，并为指定工作区配置 `"allow_archive": true` 及带租约的操作 worker。项目管理员可将同一目录中选中的最多 20 个常规文件归档到一个新的 `.zip`，也可将单个 ZIP 解压到新目录。目标父目录必须已存在，目标必须位于同一工作区。归档保留文件的工作区相对路径。连接器核验每个源文件的 SHA-256，审批页展示源清单、目标和计划摘要。

带源文件大小的计划支持单文件和压缩包最多 256 MiB，展开总量最多 512 MiB。连接器在私有暂存目录校验内容，持有效租约和独立审批的写授权发布新目录。文件系统支持时整目录一次公开，连接器按目录身份与内容摘要对账。 [归档、解压和中断处理](workspace-archives.md)

### 控制台批量回收与恢复

控制台批量回收需要迁移 `0398_local_workspace_recycle`。升级 API、连接器和控制台后，在工作区设置 `"allow_recycle": true` 并启用带租约的操作 worker。项目管理员可勾选最多 20 个常规文件，每个文件最多 256 MiB。浏览器展示站点核验的路径、大小和摘要，每个文件独立审批，同批申请在同一事务登记。缺少 `size` 的旧申请使用 16 MiB 上限，超过 16 MiB 的新申请使用可续期租约。

审批人在「应用交付」分别批准文件回收。执行时重新核对文件大小和摘要，再将匹配的文件移入站点私有回收站。可从成功的回收单申请恢复，恢复单绑定原回收编号、路径、大小和摘要，并需独立审批。连接器校验回收副本，在正式发布前再次核对写授权。目标已有不同内容时保留现有文件和回收副本。操作列表按文件显示终态，回执丢失后可据实对账。

复制、移动、重命名、回收和恢复的提交响应丢失时，可重新打开「站点文件」的「文件操作提交回执」按原编号只读查询。原面板仍可用同一草稿重试，API 按请求顺序返回已登记且逐项计划匹配的原操作单。 [跨页面查找回执](workspace-operation-history.md#跨页面查找提交回执)

### 站点命令

将现有私有站点目录写入只含 `root` 的私有工作区配置。文件工作区在站点执行账号下运行，支持目录分页、建立子目录、UTF-8 文本读取、基于内容摘要的原子编辑、文件移入回收站和恢复到原位置。单次编辑最多 1 MiB，需先通过读取取得当前摘要。旧版本以私有文件保存在同一目录。回收恢复保留原始副本，目标已存在时拒绝覆盖。工作区与外部部署工具应串行写入同一站点目录。

```sh
site-delivery workspace-list -workspace "$workspace" -path .
site-delivery workspace-read -workspace "$workspace" -path index.html
site-delivery workspace-edit -workspace "$workspace" -path index.html -revision "$digest" -edit-source "$edited"
site-delivery workspace-trash -workspace "$workspace" -path index.html
site-delivery workspace-restore -workspace "$workspace" -path "$trash_id"
```

在 Linux 和 macOS 上，可用 `workspace-batch -workspace "$workspace" -batch-plan "$plan"` 批量复制、移入回收站或恢复。私有计划的 `action` 为 `copy`、`trash` 或 `restore`，每批最多 50 项。每项指定 `target` 和预先取得的 `sha256`（64 位小写十六进制）。复制另外指定 `source`。回收使用 `target` 指向原文件，每项提供一个独立的 `trash_id`（随机生成的 32 个小写十六进制字符，例如 `openssl rand -hex 16`）。恢复时使用回收回执中的 `trash_id`，目标须与原路径一致。每项只接受不超过 1 GiB 的常规文件，父目录须已存在且受私有权限保护。

每项先验证内容摘要，再改变文件状态。复制或恢复时，目标已存在且摘要相同则返回 `already_present`。不同内容、符号链接或版本变化时返回 `conflict` 并保留现场数据。批内其他项目继续处理，输出按计划顺序记录结果。任何项目未完成时，命令仍输出 JSON 回执并以非零状态退出。批量恢复会保留回收站中的原始副本。

回收成功的项目返回 `trashed` 和 `trash_id`。使用同一计划重试时，站点核对回收副本的摘要，返回 `already_present` 并保留后来在原路径创建的文件。回收批次写入的 SHA-256 也用于单项恢复，能发现尺寸相同的内容变动。文件与回收目录需位于同一文件系统，以便通过原子重命名移动。

## Docker、Podman 和原生项目

### Podman 镜像、网络和卷

使用专用的 rootless Podman Unix socket，并用 `container-engine-id -engine-runtime podman -engine-socket "$socket"` 取得引擎标识。私有资源 profile 包含 `name`、`socket`、`engine_id`，以及按逻辑名登记的 `images`、`networks` 和 `volumes`。镜像填写完整仓库地址与 SHA-256 摘要，网络填写 `name` 和 `internal`，卷填写实际 Podman 卷名。每个 profile 最多登记 32 项。 [私有镜像仓库认证](docker-resource-console.md#私有镜像仓库认证)

把 profile 加入连接器的 `podman_resource_profiles`。控制台的本地资源清单会显示登记且已存在的资源，连接器不上传目录路径、卷挂载点或仓库凭据。打开连接器快照可按镜像、网络、卷等资源类型和状态筛选，也可按名称、ID 或所属引擎及其他上级资源搜索。筛选覆盖整份快照，切换条件时返回第一页。

应用迁移 `0406_local_podman_preflights` 后升级 API、控制台、告警控制器和站点连接器。项目管理员进入「本地资源 → 连接器详情 → 应用交付 → Podman 资源」，可选择当前连接器登记的引擎、动作和资源名，包括尚未创建的资源。连接器读取当前引擎身份、对象状态、归属和容器引用，再返回绑定 profile 摘要及资源基线的计划。预检只读，每个项目最多保留 32 个有效请求，每个请求有效期三分钟。

在预检结果中核对资源和摘要后提交。使用另一位审批人的账号在同一连接器的「应用交付」批准。执行器写入前重验资源和配置，完成后读回并登记回执。配置或归属变化、资源正在使用、连接器离线及过期请求会显示失败状态。使用同一预检重复提交会复用原操作。过期后可从「应用交付」查看已登记的操作。

也可按以下命令生成站点计划，在浏览器导入后提交独立审批。

```sh
site-delivery podman-resources -podman-resources "$profile"
site-delivery podman-resource-plan -podman-resources "$profile" -action create-network -resource "$logical_name" -id "$operation"
```

动作包括 `pull-image`、`remove-image`、`create-network`、`remove-network`、`create-volume` 和 `remove-volume`。执行器核对引擎和资源当前状态，按范围打标创建本地 bridge 网络和本地卷，并在写入后读回。移除禁止强制执行，有容器引用或外部标签的镜像以及未标记的网络和卷均会被拦截。镜像由目标 Podman 发起拉取，使用站点既有的仓库认证和证书。 [Podman 服务与套接字](https://docs.podman.io/en/stable/markdown/podman-system-service.1.html)

Podman HTTP 错误、拉取流错误和回包读取错误都有执行阶段记录。若回包失败但读回证实变更已完成，操作仍能提交成功回执。连接器日志省略仓库诊断原文。移除前读取包括尚未启动和已停止容器在内的引用。Linux 下可用专用套接字、可拉取的摘要镜像和测试数据库运行 `TestAcceptancePodmanResources`。同时设置 `CLOUD_MANAGER_TEST_PODMAN_BINARY` 时，用例还会核验容器引用镜像、网络或卷期间移除请求会被拦截。


容器 profile 包含 `name`、`version`、`runtime`、`socket`、`engine_id`、完整容器 ID `container` 及不可变镜像 ID `image_id`。站点执行账号只接触登记的 Unix socket。先用 `container-engine-id` 得到该引擎的标识。Podman 标识绑定本机身份和存储根目录。将 profile 加入连接器的 `managed_containers` 后，可提交启停、重启、暂停和恢复运行计划。暂停需要容器具备实际 cgroup。执行核验容器、镜像、运行状态和批准的代次后才调用原生引擎。启停等操作目标是已经创建的容器。

```sh
site-delivery container-engine-id -engine-runtime podman -engine-socket "$socket"
site-delivery container-status -container "$container_profile"
site-delivery container-plan -container "$container_profile" -action restart -id "$operation"
```

### 单容器创建与退役

独立的 Docker 或 Podman 容器可以通过应用交付审批创建和退役。站点管理员准备 0600 的 JSON profile。配置示例使用已存在的本地 bridge 网络与命名卷。

```json
{
  "name": "billing",
  "version": "v1",
  "runtime": "podman",
  "socket": "/run/user/1000/podman/podman.sock",
  "engine_id": "<engine-id>",
  "container_name": "billing-service",
  "image_id": "sha256:<local-image-id>",
  "network_id": "<full-network-id>",
  "volumes": [
    { "name": "billing-data", "destination": "/data", "read_only": false }
  ]
}
```

省略 `network_id` 时使用无网络模式。镜像须预先存在于所选引擎，安装计划使用本地镜像 ID。可选 `command` 数组覆盖镜像默认命令。命名卷须预先创建，镜像声明的卷路径都要显式绑定。此入口支持命名卷，不开放宿主机路径绑定、端口发布或特权设置。需要组合网络、端口和多个服务时可使用 Compose。 [Docker Engine 容器创建](https://docs.docker.com/reference/api/engine/version/v1.57/operations/ContainerCreate/) · [Podman API 服务](https://docs.podman.io/en/latest/markdown/podman-system-service.1.html)

将 profile 加入站点连接器的 `container_lifecycle_profiles`，启用 `operation_workers` 和持久化 `operation_journal`。管理员可[在浏览器预检并提交](container-lifecycle-console.md)，也可在「应用交付」导入命令行计划。独立审批人核对目标名、镜像、网络、卷及依赖摘要。连接器在实际写入前重新核对引擎身份、容器状态和依赖。

```sh
site-delivery container-lifecycle-plan -container "$profile" -action create -id "$operation"
site-delivery container-lifecycle-status -container "$profile"
site-delivery container-lifecycle-plan -container "$profile" -action start -id "$start_operation"
site-delivery container-lifecycle-plan -container "$profile" -action retire -id "$retire_operation"
```

创建回执包含完整容器 ID，容器保持未启动。可用同一配置预检和申请 `start`、`stop`、`restart`、`pause`、`resume`，计划绑定完整容器 ID 和预检状态。`container-lifecycle-status` 仍会输出 `managed_container`，供已采用 `managed_containers` 的站点继续登记。退役前先停机，使用创建时的同一容器配置生成退役计划。退役按批准的完整 ID 删除，保留所有卷和网络。容器可写层随容器删除，持久数据应放在挂载卷。回执丢失后接管者只读回引擎状态。若同名对象已被替换、依赖已变化或无法验证结果，操作保持待对账。

在隔离 Docker 或 Podman 引擎上使用一次性 profile，可通过 `CMP_TEST_CONTAINER_LIFECYCLE_PROFILE="$profile" go test ./app/localruntime -run '^TestLiveContainerLifecycle$' -v` 复跑创建、启动、重启、暂停、恢复、停止、退役和同名替换验收。测试需要可持续运行的镜像默认进程或 `command`。

### 准备原生项目

`project-runtimes` 列出 Go、Java、Node.js、PHP、Python、.NET 和通用进程的原生启动模板。`project-prepare` 校验工作目录下制品及解释器的 SHA-256，输出 systemd 单元正文和文件摘要。站点须提前建好项目专属服务账号和状态目录。将候选单元交给 `systemd-analyze verify`，由站点管理员安装单元，再按现有主机服务流程提交启停审批。

### 安装独立版本的语言运行时

在 Linux amd64 或 arm64 主机上，站点管理员按供应商发布记录核验可信的可迁移 `.tar.gz` 制品。Go、Java、Node.js、PHP、Python 和 .NET 可使用同一安装流程。制品须包含目标架构的 ELF 启动程序。依赖系统库或发行版软件包的运行时应由站点先准备相应依赖。安装不会执行归档中的脚本、修改系统 PATH 或重启现有进程。

先创建 root 所有、允许项目账号遍历的运行时根目录，例如 `/opt/plumego/runtimes`，并准备单独的受保护制品目录。用 `site-delivery service-host-id` 取得目标主机摘要。以下 profile 按 0600 权限保存，其中 `archive_prefix` 是要剥离的归档顶层目录，直接包含 `bin/` 等条目的归档可以省略该字段。

```json
{
  "kind": "nodejs",
  "version": "24.24.0",
  "arch": "arm64",
  "host_sha256": "<target-host-sha256>",
  "root": "/opt/plumego/runtimes",
  "archive": "/srv/plumego/artifacts/node-v24.24.0-linux-arm64.tar.gz",
  "archive_sha256": "<verified-archive-sha256>",
  "archive_prefix": "node-v24.24.0-linux-arm64",
  "binary": "bin/node"
}
```

```sh
site-delivery project-runtime-install-plan -project-runtime "$profile"
site-delivery project-runtime-install -project-runtime "$profile" -runtime-plan-sha256 "$approved_plan_sha"
```

预检校验归档 SHA-256，计划绑定主机、版本、归档摘要和安装路径。安装只接受核准的计划摘要，并再次校验解包时读取的字节。每份归档上限 1 GiB、解压数据上限 2 GiB、文件树上限 100,000 项。接受普通文件、目录和最终指向同一版本树的相对符号链接。拒绝路径穿越、设备文件、硬链接和特权位。校验通过后一次性发布到 `<root>/<kind>/<version>/runtime`。版本目录的 `receipt.json` 保存计划摘要、入口程序摘要和文件树摘要。重复执行核对已安装内容，同版本出现差异时拒绝覆盖。

通过控制台审批安装时，先把 profile 的绝对路径加入目标 Linux 连接器的 `project_runtime_profiles`，开启 `operation_workers` 并配置私有 `operation_journal`。站点执行器须能以 root 身份操作预先准备的受保护目录。控制台只取得经过校验的计划、主机身份摘要、安装目标和制品摘要。制品及 profile 的来源路径留在站点。

```sh
site-delivery project-runtime-install-plan -project-runtime "$profile" -id "$operation" > runtime-plan.json
```

项目管理员在「应用交付」导入计划，由独立审批人核对目标主机、版本、架构、入口路径和制品摘要。连接器在私有目录完成解包，发布新版本前重新校验租约和权限。项目成员可在交付详情页查看已安装入口和文件树的摘要。执行回执丢失后，接管者只核对已发布版本；若账本确认发布从未获得授权，旧操作以未发布结束。该版本的下一次执行会在主机锁内清理中断留下的暂存目录。发布已获授权但目标无法核验时，由管理员处理待核对操作。单机也可使用上面的本地核准命令。

把入口路径和入口程序摘要填进解释型项目的 `runtime_binary` 和 `runtime_sha256`，再走既有项目发布、业务探针和回滚流程。Go 项目用指定版本的工具链构建后，照常发布编译制品。保留仍被项目引用的旧版本，回滚项目时重新使用旧 profile。 [Go 安装说明](https://go.dev/doc/install) · [Node.js 发布制品](https://nodejs.org/download/release/latest/)

在隔离的 Linux systemd 主机上，可通过 `CMP_TEST_PROJECT_RUNTIME_OLD` 和 `CMP_TEST_PROJECT_RUNTIME_NEW` 传入两版已安装的 Node.js 回执路径，再执行 `go test ./app/delivery -run '^TestLiveProjectReleaseWithInstalledRuntime$' -v`。测试会部署临时项目，通过真实 HTTP 响应核对旧版运行、升级和回滚。

#### Java、PHP、Python 和 .NET 实机验收

在隔离的 Linux systemd 主机准备四份通过发布来源校验的归档，使用仅 root 可读的 JSON 数组登记。每项填 `kind`、`version`、归档绝对路径 `archive`、`archive_sha256`、`binary`，有包装目录时填 `archive_prefix`。测试依据实际主机补全架构、主机身份和临时安装根目录。可用下表的 Linux arm64 制品复现。

| 类型 | 已验收制品 | `binary` | `archive_prefix` |
| --- | --- | --- | --- |
| `java` | Microsoft OpenJDK 21.0.13.1-1，使用发布页的 SHA-256 | `bin/java` | `jdk-21.0.13.1+2` |
| `php` | Ubuntu 24.04 的 `php8.3-cli` 8.3.6-0ubuntu0.24.04.14，经签名软件源安装后将 `/usr/bin/php8.3` 打包，目标机从同一软件源准备 PHP 配置和动态库 | `bin/php` | 省略 |
| `python` | Astral CPython 3.13.18 的 `install_only_stripped` 归档，核对发布资产摘要 | `bin/python3.13` | `python` |
| `dotnet` | Microsoft .NET SDK 10.0.405，核对发布元数据的 SHA-512 后计算安装计划使用的 SHA-256 | `dotnet` | 省略 |

制品校验依据见 [Microsoft OpenJDK 发布页](https://learn.microsoft.com/en-us/java/openjdk/download)、[Ubuntu PHP 软件包](https://packages.ubuntu.com/noble/php8.3-cli)、[Astral Python 发布制品](https://github.com/astral-sh/python-build-standalone/releases/tag/20261211) 和 [.NET 归档安装与校验](https://learn.microsoft.com/en-us/dotnet/core/install/linux-scripted-manual)。

构建使用非特权账号和可写的独立工作目录，避免将 SDK 生成的状态写入已验收的运行时树。对 .NET 构建进程设置该账号独占的 `DOTNET_CLI_HOME`、`XDG_DATA_HOME` 和 `XDG_RUNTIME_DIR`。使用命名互斥锁的 .NET 服务可通过私有项目 `environment_file` 将 `XDG_RUNTIME_DIR` 指向服务账号拥有的 0700 状态目录，该目录应位于 `data_dir` 内或直接使用 `data_dir`。 [.NET Linux 命名互斥锁说明](https://github.com/dotnet/runtime/issues/135726)

```sh
CMP_TEST_PROJECT_RUNTIME_MATRIX=/absolute/private/runtime-matrix.json \
  go test ./app/delivery -run '^TestLiveProjectRuntimeMatrix$' -timeout 3m -v
```

验收执行安装、重复执行回执核对、两个应用版本的发布和回滚。每次切换验证 HTTP 业务响应和 systemd 观测，最后复核安装树摘要。

审批链路使用 `go test ./app/integration/api -run '^TestAcceptanceProjectRuntimeApprovalAndLostReceipt$' -v` 验收。准备独立 PostgreSQL 实例并设置 `CLOUD_MANAGER_TEST_DATABASE_URL`，在隔离 Linux 主机上设置 `CMP_TEST_RUNTIME_NODE_ARCHIVE`、`CMP_TEST_RUNTIME_NODE_VERSION` 和 `CMP_TEST_RUNTIME_NODE_SHA256`。测试启动真实站点连接器，覆盖回执丢失后的只读核验、发布前中断和未授权回执拒绝。

## 站点文件与目录完整性检查

`integrity-baseline` 使用私有 JSON 中的 `root`、`baseline` 和相对路径数组 `paths`。可选的 `directories` 递归检查明确指定的目录，可与 `paths` 一起使用。基线保存在站点目录之外。`integrity-check` 只读报告新增、修改、缺失或无法验证，并以非零状态报告偏差。 [站点完整性范围与限制](site-integrity.md)

## HTTPS 证书检查

Caddy 管理自动 HTTPS 站点的签发及续期。已有 PEM 证书的站点可走[证书导入与审批绑定](site-certificate-binding.md)。应用迁移 `0409_local_website_certificates` 后升级 API、控制台、告警控制器和站点连接器。在连接器 JSON 中登记 `website_certificates`，每项指定独立的来源名、站点私有网关配置的绝对路径和可选的临期阈值。

```json
{
  "website_certificates": [
    {"name": "front-door", "profile": "/etc/plumego/sites/gateway.json", "minimum_hours": 168}
  ]
}
```

一个连接器最多登记八个来源，每个网关最多检查 24 个已配置域名。阈值可以设为 1 到 2160 小时，默认 168 小时。执行器在一次检查结束后间隔一分钟再检查，通过 Caddy 的本地 HTTPS 监听器验证站点域名和健康路径，私有 CA 使用站点配置信任文件。可以在「本地资源 → 站点证书」查看最近尝试、最近完整检查、TLS 状态、HTTP 状态、证书到期时间和叶证书 SHA-256。也可在站点运行 `site-delivery gateway-check -gateway "$gateway" -minimum-cert-validity 168h` 做即时检查。

项目告警规则为 `website_tls_health`，可加入通知组。告警详情可直接打开对应连接器的证书监控源。告警分别标识临期、TLS 握手失败、HTTPS 探针失败和监控源不可用。连接器心跳超过 90 秒、来源采样超过四分钟或来源配置无法读取时，旧站点结果和站点告警会保留。新检查确认恢复后会自动关闭对应告警。从已成功读取的网关配置撤下域名、撤销连接器或监控源七天没有任何上报时，会以停止监控结案。


使用普通账号运行续期故障演练。测试使用回环监听、独立 Caddy 存储和有效期三分钟的内部 CA 叶证书。测试将该域的证书存储设为只读，等 Caddy 报告续期写入失败，核对旧证书仍受信且站点成功响应，同时临期检查失败。恢复写入后，核对自动重试换发了新的证书、站点持续可用且临期检查通过。现场使用实际 CA 时，还须验证站点自己的 DNS 或 HTTP 挑战、CA 连接与证书存储权限。 [Caddy 自动 HTTPS](https://caddyserver.com/docs/automatic-https)

```sh
cd reference/with-cloud-manager
CMP_TEST_DELIVERY_CADDY=/path/to/caddy go test ./app/delivery -run '^TestLiveCaddyCertificateRenewalFailure$' -timeout 145s -v
```

## Linux 防火墙盘点与预检

在 Linux 目标主机运行 `site-delivery service-host-id` 获取 `host_sha256`。将它填入私有防火墙配置的 `host_id`，同时填写 `nft` 的绝对路径、`protected_tcp` 和可选的 `protected_udp` 管理端口。`block` 中每条规则填写网络 CIDR `source`、`protocol`（`tcp` 或 `udp`）和目标 `port`。至少声明一个受保护 TCP 端口，保护范围内的拦截规则会被拒绝。

```sh
site-delivery firewall-inventory -firewall "$firewall_profile"
site-delivery firewall-preview -firewall "$firewall_profile"
```

### 防火墙确认与定时回滚

变更只替换 `inet plumego_panel` 管理表。预览拒绝占用同名的外部表，也拒绝阻断配置中声明的管理端口。站点先分配一个长期保存、权限为 0700 的状态目录，使用预览返回的 `plan_sha256` 执行。每台主机或命名网络命名空间只使用一个状态目录。

```json
{
  "state_dir": "/var/lib/plumego/firewall",
  "systemd_run": "/usr/bin/systemd-run",
  "rollback_seconds": 90
}
```

```sh
site-delivery firewall-apply -firewall "$firewall_profile" -firewall-guard "$guard" -firewall-plan-sha256 "$preview_sha"
site-delivery firewall-change-status -firewall-state "$state"
site-delivery firewall-confirm -firewall-state "$state" -id "$attempt" -firewall-applied-sha256 "$applied_sha"
```

执行端持久化旧规则，并在应用前注册独立的 systemd 计时器。配置的确认窗口为 30 到 300 秒。请从独立管理通道核验连接后，以回执中的 `attempt` 和 `applied_sha256` 确认。计时器到期时恢复已保存的管理表，首次安装则移除候选表。外部表保持独立。若管理表被外部改写，回滚任务报告冲突并保留现场。确认和回滚需要在原网络命名空间执行。对于单独登记的命名空间，在防火墙保护配置中填写 `network_namespace`，值为 `/run/netns/<名称>`。

此流程管理内核运行时规则。由系统启动时加载的持久化 nftables 配置应经站点自己的发布流程维护。

#### 在控制台审批防火墙变更

项目管理员可以从[防火墙规则工作台](firewall-console.md)对已登记的站点规则发起预检并跟踪确认或回滚。

在站点准备私有审批配置，填写 `name`、`version`、`rules` 和 `guard`。`rules` 与 `guard` 分别指向规则和定时回滚配置。用 `rollback_executable` 和 `rollback_executable_sha256` 固定运行回滚命令的 `site-delivery` 二进制。将审批配置登记到连接器的 `firewall_change_profiles`，开启带租约的执行 worker。

在目标网络命名空间运行 `site-delivery firewall-operation-plan -firewall-approval "$approval" -id "$operation"`。项目管理员将请求导入「应用交付」，另一位审批人核对当前规则与变更摘要后批准。连接器在启动回滚计时器前和应用候选规则前分别核验有效审批。回执记录规则已在自动回滚保护下应用。请继续通过独立管理通道核验，并在站点使用 `firewall-change-status` 与 `firewall-confirm` 确认。临时应用回执与永久确认分别记录。站点在执行回执丢失时按操作 ID 核对应用或回滚状态。

### 站点扫描信号

在防火墙配置中填写 `scan_scope` 和至少三个 `scan_ports`。站点规则对这些端口的新 TCP SYN 做限量审计，审计规则只写日志。站点若维护多套规则，为每套规则使用独立的作用域。按防火墙计划预览和应用后，使用私有配置读取该作用域的内核日志。

```json
{
  "host_id": "<service-host-id 输出的主机摘要>",
  "scope": "public-web",
  "journalctl": "/usr/bin/journalctl",
  "window_seconds": 120,
  "min_targets": 5,
  "ignore_sources": ["192.0.2.0/24"]
}
```

```sh
site-delivery firewall-scan -firewall-scan-profile "$scan_profile"
```

结果按来源地址合并窗口内的不同目标地址和端口，重复报文计入报文数。达到阈值时产生扫描信号，并标明样本数、无效记录数以及是否达到扫描窗口的读取上限。业务探针和已授权的审计来源可通过 `ignore_sources` 排除。

应用迁移 `0401_local_firewall_scan_alerts` 后，可将这些私有配置的路径加入 Linux 站点连接器的 `firewall_scan_profiles`，每个连接器最多八个作用域。连接器每 20 秒上报窗口时间和检测结果，来源地址和日志正文留在站点。项目告警按连接器和作用域合并，旧窗口和重复上报不会重复触发。只有更新且完整的无信号窗口会记录恢复，读取失败和截断都保留当前告警。

在项目的告警通知组选择「防火墙发现扫描信号」，关联现有 SMTP 或 Webhook 接收者，即可接收打开和恢复事件。通过站点 `firewall-scan` 命令核对告警范围内的来源地址与样本。 多站点的部署与查询见[跨站点扫描关联](firewall-scan-correlation.md)。

盘点返回各表的家族、名称及链和规则数量。预检只为 `inet plumego_panel` 生成候选并由本机 `nft --check` 验证，输出当前状态和计划摘要。遇到同名外部表时拒绝预检。这两个命令均为只读，要求目标账号拥有查看 nftables 规则的权限。审批写入及管理通道回滚需独立接入。
