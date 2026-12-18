# 多云资源管理

本目录是独立的 PostgreSQL 产品模块。目前提供项目与云账号授权、可恢复的多云盘点、具备审批和对账的资源操作，以及项目操作查询。

自有 KVM 的宿主机登记、容量上报与预留见[站点与宿主机放置](docs/virtualization/kvm.md#自有-kvm-站点与宿主机放置)。

项目管理员可在控制台预约或提前结束[告警维护窗口](docs/operations/alert-maintenance.md)，按规则暂缓新通知并继续查看告警记录。
同一页面支持[回查告警投递失败与重投历史](docs/operations/alert-delivery.md)。

## 工程结构

| 目录 | 职责 |
| --- | --- |
| [cmd/cloud-manager](cmd/cloud-manager) | 进程入口、信号和退出状态 |
| [app](app) | 启动、命令分发和依赖装配 |
| [app/routers](app/routers) | HTTP 路由注册、探针与 OpenAPI 装配 |
| [app/handlers](app/handlers) | 账号、资产、账单、控制台、治理和资源操作的 HTTP 处理 |
| [app/handlers/console/web](app/handlers/console/web) | React、Vite 和 Zod 控制台源码，业务页面位于 `src/features` |
| [app/services](app/services) | 云适配器装配、控制器、Worker、告警、账单导入和事件投递 |
| [app/kvm](app/kvm) | 自有虚拟化的 HTTP 接口、命令和宿主机代理 |
| [app/commands](app/commands) · [app/clients](app/clients) | 命令参数解析、请求构造和项目 API 客户端 |
| [app/models](app/models) | 应用入口共用的标识符规则 |
| [app/integration](app/integration) | 按场景运行的集成测试和共用夹具 |
| [internal](internal) · [migrations/sql](migrations/sql) | 可供应用复用的领域模型、存储实现和 SQL 源文件 |

原 `cmd/cloud-manager/console` 的 React 工程已迁入 [app/handlers/console/web](app/handlers/console/web)。生产入口仍为 `/console`。[Go 控制台处理器](app/handlers/console/console.go)在编译时嵌入 Vite 生成的 `web/_embedded` 产物。

从仓库根目录构建及启动前端开发服务。

```sh
make cloud-manager-console
npm --prefix reference/with-cloud-manager/app/handlers/console/web run dev
```

开发入口为 `/console/`。连接开发后端及配置网关登录请参阅[前端开发](docs/operations/console.md#前端开发)。

## PostgreSQL 本地验证

首次检出和更新控制台源码后，用 Node.js 22.12 或更新版本在仓库根目录运行 `make cloud-manager-console`，生成 Go 编译所需的控制台嵌入资源。仓库的 `make reference-vet` 和 `make reference-test` 会执行这一步。若前端清单或锁文件缺失，检查会直接报告文件路径。

在当前目录运行。应用迁移使用专用数据库；测试使用有建 schema 权限的一次性数据库连接，并为每个测试创建及清理独立 schema。

```sh
go run ./cmd/cloud-manager migrate
go run ./cmd/cloud-manager api
```

迁移读取 `CLOUD_MANAGER_DATABASE_URL`。同一数据库可重复执行迁移。API 默认监听 `127.0.0.1:8096`，可用 `CLOUD_MANAGER_LISTEN_ADDR` 设置。`/healthz` 报告进程状态，`/readyz` 同时检查迁移、主库角色和当前连接的读写状态。

在仓库根目录运行 `make cloud-manager-postgres-check`，通过 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向专用测试库。完整测试并行创建和清理独立 schema。CI 的临时 PostgreSQL 将 `max_locks_per_transaction` 设置为 `384`，以覆盖测试期间同时锁定的大量迁移对象。Go 测试按包限时 65 分钟，覆盖包含数百项用例的云管集成包。验收要求租户授权、资产盘点、操作池、历史账本及三云容量签名五组测试确实通过。缺少数据库连接串或任一指定用例被跳过都会失败。可设置 `CLOUD_MANAGER_POSTGRES_TEST_REPORT` 将原始 Go 测试 JSON Lines 保存到指定文件。依赖目标云、物理备库或真实集群的演练继续按各自验收文档运行。

使用私有文件交付主库连接串时，将 `CLOUD_MANAGER_DATABASE_URL_FILE` 设为文件路径。每个连接只设置直接变量或 `_FILE` 变量之一。文件须为采用 POSIX 私有权限的常规文件，例如 `0400` 或 `0600`，由运行用户读取。文件最多 16 KiB，内容为单行 PostgreSQL 连接串，可带一个末尾换行。应用会拒绝 URI 中无法解析的查询参数，避免静默忽略 TLS 等连接选项。应用在进程启动时读取，更新文件后重启对应进程以应用新连接。文件异常或两个来源同时设置都会阻止启动。

模块的 SQL 源文件集中在 [migrations/sql](migrations/sql)。编号文件用于版本化迁移，`queue.sql` 随操作迁移执行，其余命名文件由各业务组件用于运行时查询。SQL 随二进制嵌入，部署只需运行原有迁移命令。

高可用部署可使用写入端点，或在连接串中列出候选节点并设置 `target_session_attrs=read-write`。提升备库前先隔离旧主。发布前可执行 [PostgreSQL 同步备库提升演练](docs/acceptance/local-recovery.md#postgresql-同步备库提升演练) 和 [PostgreSQL 时间点恢复演练](docs/acceptance/local-recovery.md#postgresql-时间点恢复演练)。[PostgreSQL 连接属性](https://www.postgresql.org/docs/current/libpq-connect.html)

API 可通过 `CLOUD_MANAGER_OPERATION_STANDBY_DATABASE_URL` 或 `CLOUD_MANAGER_OPERATION_STANDBY_DATABASE_URL_FILE` 启用操作受理和批量审批的备库核验。连接串指向操作主库的物理备库，可列出主备候选节点。备库须保持恢复状态并启用 `fsync`。备库角色需要读取 `cmp_instance_operations`、`cmp_operation_batches`、`cmp_operation_batch_items` 和 `cmp_operation_approval_batches`。已有部署先在主库应用 `0311_operation_approval_batches` 并补齐授权，等待备库重放后再升级 API。启用后，`/readyz` 检查备库角色、持久化设置和四张表的读取权限。

操作账本的单笔、服务目录发起和批次受理须从备库核对项目范围、操作标识、账号、地域、资源类型、动作、受理时间及目标云盘后才返回 `202`。回执已包含资产 ID 时，备库也必须确认该 ID。创建时尚未分配资产 ID 的回执允许备库已重放后续的分配结果。批次还须核对整批成员及顺序。备库未追平、记录不一致或备库不可用时，API 返回 `503`，主库可能已经提交并开始执行。保留原请求与 `Idempotency-Key` 重试即可继续取得同一回执。未配置此连接时沿用现有主库提交规则。[操作受理备库核验演练](docs/acceptance/local-recovery.md#操作受理备库核验)

通过备库核验的 `202` 带有 `X-Cloud-Manager-Operation-Receipt-Assurance: postgres-standby-v1`。受理接口从干净的版本工作区构建时，还返回 `X-Cloud-Manager-Build-Revision`。独立采集器在核对响应正文后，将证明标记和版本记入对应的客户端样本。

发布候选 API 时，可用独立构建的基线与候选二进制在同一临时 PostgreSQL 上验证迁移、共存和应用回退。Linux 演练可启动两个版本各自的 Worker，覆盖三家优先云协议夹具中的只读冻结及任务接续。[API 滚动升级与回退演练](docs/acceptance/local-recovery.md#api-滚动升级与回退演练)

面板逻辑备份可将控制平面数据库与选定部署配置打成同一个恢复点，再在独立 PostgreSQL 读回资产。 [面板的隔离恢复](docs/operations/panel-recovery.md)

## 容器构建与进程角色

从仓库根目录用 Git 和启用 BuildKit 的 Docker 构建镜像。脚本使用当前 `HEAD` 的浅克隆作为上下文，构建前端和 Go 二进制，并核对二进制中的干净 Git 提交与 OCI 版本标签一致。构建完成后清理临时克隆。提交候选源码后再运行脚本。[构建入口](deploy/container/build-image.sh)

```sh
image="cloud-manager:$(git rev-parse --short HEAD)"
sh reference/with-cloud-manager/deploy/container/build-image.sh "$image"
```

构建环境可通过 `CLOUD_MANAGER_NODE_IMAGE`、`CLOUD_MANAGER_GO_IMAGE` 指定受信镜像仓库或固定摘要。Go 模块可使用构建环境指定的 `GOPROXY`，继续执行校验和检查。

镜像默认以 UID/GID `65532:65532` 运行 API，监听容器的 `8096`。运行时通过部署平台注入各进程自己的数据库连接和私有配置。文件型配置须对容器运行用户可读，并满足其权限检查。将同一镜像作为不同工作负载运行。

| 角色 | 镜像参数 | 装配 |
| --- | --- | --- |
| 数据库迁移 | `migrate` | 使用安装角色的 `CLOUD_MANAGER_DATABASE_URL`，作为独立任务先执行 |
| API | `api` | 使用 API 运行角色连接串，使用 `/healthz` 与 `/readyz` 进行探测 |
| 盘点控制器 | `controller` | 挂载独立的只读云凭据配置，并设置 `CLOUD_MANAGER_CONTROLLER_PROFILES` |
| 操作 Worker | `worker` | 挂载操作凭据配置，并设置 `CLOUD_MANAGER_WORKER_PROFILES`，可用 `CLOUD_MANAGER_WORKER_POOL` 分离长短任务 |

入口进程直接接收容器停止信号。发布时按环境分配连接预算、TLS 和外部 PostgreSQL，先迁移，再部署 API 与后台角色。启用浏览器控制台时，按[控制台身份和入口配置](docs/operations/console.md#浏览器控制台)挂载证书及代理信任，并使用 HTTPS 入口。发布归档记录实际镜像摘要和 Git 提交。

### 使用 Docker Compose 部署

使用 Docker Compose 2.30 或更新版本。准备同一外部 PostgreSQL 的安装角色和各进程运行角色，按表配置五组文件。`CLOUD_MANAGER_ENV_DIR` 是 Compose 客户端读取的环境文件目录。`CLOUD_MANAGER_RUNTIME_DIR` 是 Docker 守护进程可读取的配置目录，同机部署可以指向同一根目录。

| 角色 | 环境文件 | 挂载目录内的配置 |
| --- | --- | --- |
| 迁移 | `migrate.env` | `migrate/` 中放数据库 TLS CA 等安装配置 |
| API | `api.env` | `api/` 中放数据库 TLS CA、控制台证书和代理信任 |
| 盘点控制器 | `controller.env` | `controller/profiles.json` 及对应的只读厂商配置 |
| 短操作 Worker | `worker-short.env` | `worker-short/profiles.json` 及对应的厂商配置 |
| 长操作 Worker | `worker-long.env` | `worker-long/profiles.json` 及对应的厂商配置 |

各配置目录须预先创建，在对应容器内挂载为 `/run/cloud-manager`。将该角色的连接串放在其私有目录中的 `database-url` 文件，再在对应环境文件中添加 `CLOUD_MANAGER_DATABASE_URL_FILE=/run/cloud-manager/database-url`。连接串文件、私有 JSON 及其引用文件须由容器 UID `65532` 读取，文件权限设为 `0600`。映射中应引用挂载后的路径，例如 `/run/cloud-manager/tencent-reader.json`。

环境文件按原样读取，使用无引号的 `KEY=value` 行，限制主机读取权限，并可设置该角色的连接池、TLS 或 Worker 模式。现有部署也可继续直接设置 `CLOUD_MANAGER_DATABASE_URL`。选择文件方式后，容器环境只含连接串路径。

从仓库根目录运行，使用与部署清单同一提交构建的镜像或获批的镜像摘要。

```sh
export CLOUD_MANAGER_IMAGE=cloud-manager:候选标签
export CLOUD_MANAGER_ENV_DIR=/srv/cloud-manager/env
export CLOUD_MANAGER_RUNTIME_DIR=/srv/cloud-manager/config
compose=reference/with-cloud-manager/deploy/container/compose.yaml

docker compose -f "$compose" config --quiet
docker compose -f "$compose" up -d --wait --scale controller=2 --scale worker-short=2
```

四个运行角色只在迁移服务成功退出后启动。基础清单通过 Compose 网络提供 `api:8096`，可在同一网络中接入反向代理并扩容 API。[Compose 依赖启动顺序](https://docs.docker.com/compose/how-tos/startup-order/)

需要在本机访问多个 API 副本时，叠加 API 入口清单。

```sh
ingress=reference/with-cloud-manager/deploy/container/compose.ingress.yaml
docker compose -f "$compose" -f "$ingress" up -d --wait --scale api=2
```

入口使用镜像中的 `cloud-manager ingress`，监听主机回环地址 `127.0.0.1`，端口由 `CLOUD_MANAGER_API_PORT` 指定，默认 8096。它每 5 秒查询 Compose 中 `api` 服务的 DNS 记录，后端地址须通过 `/readyz` 才接收流量。入口自己的 `/healthz` 检查进程存活，Compose 的 `--wait` 通过入口的 `/readyz` 等待首次可导流。没有就绪副本时，API 请求收到 503。停机时入口先停止接收请求，再最多等待 10 秒排空。

该清单用于 Bearer API、`/openapi.json` 和健康探针。客户端可通过同一入口续读操作事件流。转发时会移除浏览器 Cookie 和客户端提交的代理身份头。上游默认是 Compose 私有网络上的 `http://api:8096`。如需加密上游，在入口服务环境中设置 `CLOUD_MANAGER_INGRESS_UPSTREAM=https://api:8096`，让 API 证书包含 DNS 名 `api`，并在使用私有 CA 时挂载 PEM 文件及设置 `CLOUD_MANAGER_INGRESS_UPSTREAM_CA`。跨主机访问时，在回环入口前配置受信任的 HTTPS 反向代理。浏览器控制台及 OIDC 登录沿用[控制台身份和入口配置](docs/operations/console.md#浏览器控制台)里的 mTLS 链路。

访问单个 API 副本时，也可以使用直接绑定主机回环端口的清单。两个覆盖清单各自占用同一个主机端口。

```sh
loopback=reference/with-cloud-manager/deploy/container/compose.loopback.yaml
docker compose -f "$compose" -f "$loopback" up -d --wait --scale api=1
```

API 容器使用镜像里的 `cloud-manager probe ready` 检查 `/readyz`，`up --wait` 等待就绪。排查进程存活可运行 `docker compose -f "$compose" exec api /bin/cloud-manager probe live`。探测只访问容器回环地址，以 HTTP 200 为成功。启用控制台 TLS 后，使用 `CLOUD_MANAGER_CONSOLE_CERT` 的首张叶证书校验 HTTPS。证书更新后重启 API，使探测和服务端使用同一份证书。[Compose 等待选项](https://docs.docker.com/reference/cli/docker/compose/up/#options)

导流时使用 `/readyz` 核对数据库和迁移状态。首发容量、滚动发布和数据库切换按[目标环境验收](acceptance.md)核对。

## 控制台工作区

登录后进入项目总览。页内并行读取资产盘点覆盖、最近五条操作和最近五条未恢复告警。可从盘点统计进入对应筛选，或直接打开操作与告警详情。三个区域独立报告加载和查询失败，刷新总览会重新读取当前项目。

总览中的「机房与本地集群」打开站点盘点报表，统一查看 Redfish 裸金属和自建 Kubernetes / K3s 的集群、节点、持久卷、服务、入口路由、命名空间配额与限额，以及工作负载快照、HPA 和 PDB 策略快照及订阅计划。 [站点盘点报表与 CLI](docs/inventory/discovery.md#盘点新鲜度)

侧栏按资源、运维、治理和费用分组，入口随当前项目角色变化。桌面端可折叠侧栏，窄屏可用导航按钮展开。主题可跟随系统或手动切换。

页面标题旁可复制当前项目、页面和已提交筛选的链接。接收者用自己的账号访问，页面根据其项目权限显示。列表页的「刷新列表」会保留已提交筛选并重新读取第一页。资源明细和操作表单在侧边面板中打开，可用关闭按钮或 Esc 返回列表。

## 业务文档

- **资产与盘点** [资产盘点和厂商接入](docs/inventory/discovery.md)、[项目资产与盘点控制器](docs/inventory/project-assets.md)
- **身份、费用与治理** [组织、项目和云账号](docs/governance/access.md)、[账单、预算与资源合规](docs/governance/cost-and-compliance.md)、[外部工单与 CMDB 同步](docs/governance/integrations.md)
- **资源管理** [对象存储、托管数据库和缓存](docs/resources/object-storage-and-databases.md)、[Kubernetes 集群、节点池、存储、服务、入口和工作负载](docs/resources/kubernetes.md)、[公网 DNS、负载均衡和弹性公网 IP](docs/resources/public-networking.md)、[云盘、快照和镜像](docs/resources/block-storage-and-images.md)、[实例和网络资源变更](docs/resources/instance-and-network-changes.md)
- **Pod 监控** [接入与使用](docs/resources/pod-monitor.md)、[私网和容量验收](docs/acceptance/pod-monitor.md)
- **容器监控** [Docker Compose、独立容器及 Colima 的 Docker／containerd 接入](docs/resources/container-monitor.md)
- **Kiri 站点** [实验性接入、容器运维、开发环境与 Git 预览](docs/operations/kiri.md)
- **容器运维** [Docker、Podman 和 Colima 的分运行时工作台](docs/resources/container-operations.md)
- **Docker 资源审批** [镜像、网络和卷的登记、预检与回执](docs/operations/docker-resource-console.md)
- **独立容器操作** [Docker／Podman 容器的网页预检、状态变更审批和回执](docs/operations/container-lifecycle-console.md)
- **操作与恢复** [项目操作、审计、服务目录和告警](docs/operations/project-operations.md)、[浏览器和云厂商控制台](docs/operations/console.md)、[操作执行、故障恢复和事件投递](docs/operations/recovery-and-events.md)
- **应用交付** [版本化应用、Compose 与 k3s 安装、域名 HTTPS 和数据恢复](docs/operations/application-delivery.md)、[原生项目运行时安装](docs/operations/project-runtime-console.md)、[Compose 私有镜像仓库](docs/operations/compose-registry-credentials.md)、[Compose 离线镜像导入](docs/operations/compose-offline-import.md)、[统一镜像仓库设置](docs/operations/registry-settings.md)
- **站点恢复台账** [跨连接器恢复审批与 RPO／RTO 回执](docs/operations/recovery-ledger.md)
- **站点诊断** [连接器、主机服务、机房节点、容器、Pod、操作和告警的诊断时间线](docs/operations/diagnostic-timeline.md)
- **本地连接器** [登记、盘点、审批执行和应用交付](docs/inventory/local-connectors.md)
- **混合资源容量** [利用率采样与容量验收](docs/acceptance/hybrid-runtime.md)
- **私有云与裸金属** [Redfish 裸金属管理](docs/virtualization/bare-metal.md)、[自有 KVM 站点和虚拟机管理](docs/virtualization/kvm.md)、[20 台裸机 k3s 交付与运维](docs/operations/k3s-fleet.md)
- **验收** [验收合同、发布门禁与演练](acceptance.md)
