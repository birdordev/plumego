# 机房裸机 k3s 交付

`k3s-fleet` 是机房侧命令。使用 `go build ./cmd/k3s-fleet` 构建。控制端继续保管项目审批和安装回执，站点保留镜像、安装配置和凭据。

## 计划与批量装机

计划是 JSON 对象。填写 `id`、`tenant`、`project`、`site`、固定 HTTPS `endpoint`（端口 6443）、`pod_cidr`、`service_cidr`、`version`（完整 k3s 版本）、`binary_sha256`、`os_id`、`os_version`、`ssh_user` 和 `nodes`。首三台的角色必须为 `server`，后续为 `agent`，最多 20 台。每台包含 `name`、`role`、`address`（管理 IPv4）、`system_id`（小写 Redfish 系统 UUID）、`account` 和 `ownership_revision`。统一部署前先用 3–5 台机器演练。

空盘节点另加 `pxe`，填写引导网卡 `mac`、目标整盘的 `/dev/disk/by-id/…` 路径 `disk`、安装镜像的 `image_sha256` 和项目安装器主体 `installer`。站点的 PXE／安装服务应只响应受批的网卡，在清盘前核对 Redfish UUID、现场磁盘、镜像摘要和部署 ID。平台通过既有接口绑定安装器，接收其安装收据。已装统一 Linux 的节点省略 `pxe`，跳过重装。

```sh
k3s-fleet plan -plan fleet.json
k3s-fleet preflight -plan fleet.json
k3s-fleet pxe -plan fleet.json -approve APPROVED_SHA256 -nodes server-01
```

预检使用项目内最新 15 分钟的 Redfish 资产快照，检查当前归属、UUID 和硬件健康。首次 PXE 还要求资产报告已关机。BMC 的实际 PXE 支持和条件写入由既有 Worker 派发前核验。

每批选 1–4 台。调用 `pxe` 后，使用另一个有审批权限的身份处理「一次性 PXE」操作。操作成功后重跑命令，平台在同一事务登记开机申请与安装部署。安装器拿到部署 ID 后，按[安装回执协议](../virtualization/bare-metal.md#裸金属部署与安装收据)提交 `installed` 或 `failed`。再次调用可读取安装进度；同一计划 ID、设备、资产归属版本和阶段只产生一个申请。失败／过期／待复核交由现场检查后再提交新的计划。避免并行扩大首批范围。

站点安装器可以运行以下命令，读取部署绑定的 MAC、目标盘、镜像摘要与过期时间。只为待安装的部署生成 PXE 应答。安装并从目标盘重启后，以指定安装器主体调用 `install-confirm`。它实际对介质文件计算 SHA-256，并通过带指纹的 SSH 校验目标机的 DMI UUID、系统版本、网卡和根盘，再提交安装回执。保留所返回的 `evidence` 原件与摘要供现场审阅。启动脚本、网络和 OS 安装继续由站点的 PXE 服务执行。

```sh
k3s-fleet install-spec -plan fleet.json -approve APPROVED_SHA256 -nodes server-01 -deployment DEPLOYMENT_ID
k3s-fleet install-confirm -plan fleet.json -approve APPROVED_SHA256 -nodes server-01 -deployment DEPLOYMENT_ID \
  -media /approved/os-image.iso -known-hosts /secure/known_hosts \
  -record-attempt /secure/install-attempt.json
```

使用 `-record-attempt` 时，命令先以 0600 权限创建并同步本地证据，再向平台提交回执。每次尝试使用新的文件路径。若提交响应中断、超时或返回服务端错误，`install-confirm` 先只读核对平台记录。核对通过时输出 `receipt_source: "readback"`、原始 `recorded_at` 及关联的 PXE 和开机操作 ID。明确被拒绝的请求仍返回原错误。

若无法立即读回或安装器进程中断，用已同步的尝试文件做只读对账。也可输入先前 `install-confirm` 输出中含有原始 `evidence` 和摘要的完整 JSON 对象。

```sh
k3s-fleet install-reconcile -plan fleet.json -approve APPROVED_SHA256 -nodes server-01 -deployment DEPLOYMENT_ID \
  < /secure/install-attempt.json
```

对账使用有权读取部署记录的项目身份，仅发出读取部署记录的 GET 请求，核对原始计划、节点、镜像摘要、证据摘要、PXE 与开机操作以及回执入账窗口。回执待入账、读取失败或证据不一致时，命令返回失败。现场保留中断前的尝试文件、恢复报告和对应 BMC 操作记录。

隔离回归使用真实 PostgreSQL 和 Redfish TLS 夹具。开机响应中断后，Worker 只读确认了开机结果。随后平台提交安装回执事务，测试断开返回安装器的 TLS 连接，并让首次读回失败。恢复时使用原尝试文件确认了同一回执、入账时间和证据摘要。PXE、开机与安装回执在测试中各写入一次。

通过 `CLOUD_MANAGER_API_URL`、`CLOUD_MANAGER_API_TOKEN` 配置独立的站点操作主体，申请者和审批者需要分离。完整盘点、只读验收、BMC 凭据配置见[裸金属管理](../virtualization/bare-metal.md)。

## 引导集群与纳管

准备统一、启动后可通过带指纹 SSH 访问的 Linux 镜像。自动配置使用 systemd、cgroups v2、正确的时间同步及关闭 swap。站点的 SSH 主体需要经审批获得无交互 sudo，仅从专用管理网访问。准备官方 k3s Linux 二进制，将 SHA-256 写入计划。离线站点须提前在节点准备配套镜像和私有仓库。固定 API 地址和负载均衡由站点侧配置。

将两个不同的初始密码保存到独立、仅所有者可读的文件。首次引导使用 Server 密码，后续节点从已固定 SSH 身份的首台 Server 读取带当前 CA 指纹的对应令牌。凭据通过 SSH 标准输入写入文件。机器身份或配置漂移、已有非托管 k3s 安装、以及未知 SSH 主机密钥会阻塞写入。

```sh
k3s-fleet hosts -plan fleet.json -known-hosts /secure/known_hosts
k3s-fleet join -plan fleet.json -approve APPROVED_SHA256 \
  -known-hosts /secure/known_hosts -binary /approved/k3s \
  -server-token /secure/server-password -agent-token /secure/agent-password \
  -nodes server-01
k3s-fleet verify -plan fleet.json -known-hosts /secure/known_hosts
```

依次加入其余两台 Server，再以每批最多四台的方式加入 Agent。空盘节点须已有对应安装成功回执。重复运行使用同一计划和制品。每批服务启动后允许 kubelet 注册，重新执行 `verify` 查看每台状态。交付门槛核对固定地址的 API 和 etcd 就绪、Server 和 Agent 角色、节点名、硬件 UUID、内网 IP、kubelet 版本及 Ready 状态。站点还需实测跨节点网络、DNS、入口、存储和业务读取。

如需自动纳管，在计划添加 `enrollment`，填写独立的 `namespace`、`connector`、已登记为项目 viewer 的服务主体 `principal`、带摘要的官方云管镜像 `image`、已存在的 `workload_namespaces` 和可选 `logs`。执行 `k3s-fleet enroll -plan fleet.json -approve APPROVED_SHA256 -known-hosts /secure/known_hosts -connector-token /secure/connector-token`。管理员使用独立的 `CLOUD_MANAGER_API_TOKEN`，中央 API 必须支持站点可达的 HTTPS。重复运行会检查实际连接器和 Pod 监控绑定并等待首份完整快照。更换观察范围时先撤销旧连接器、删除原站点授权，再在新专用命名空间登记。

连接器使用短期投射 ServiceAccount 令牌，中央 token 走专用 Secret，k3s 初始配置启用 Secrets Encryption。连接器运行使用 UID 0 读取 Kubernetes 投射的 `0400` 文件，明确禁用提权，丢弃 Linux capabilities，并启用只读根文件系统和 RuntimeDefault seccomp。专用命名空间需要允许此工作负载。Pod 详情、历史查询及告警入口沿用现有[监控工作台](../resources/pod-monitor.md)。

## 机房运行观测

`k3s-fleet observe -plan fleet.json -known-hosts /secure/known_hosts` 读取各层健康和少量有界主机指标。它查询固定地址的 API 就绪状态，并通过各 Server 的本地 API 判断 etcd 就绪。主机检查采集 k3s systemd 状态、数据盘空间和 inode、CPU／内存、磁盘 I/O、聚合网卡收发与丢包。日志诊断只显示最近五分钟的 TLS、磁盘、etcd、超时警告计数。证书监控追踪固定的 Server CA、管理员及 etcd 客户端证书。源不可用时报告未知或缺测。

将 `-format prometheus` 输出定时原子写入站点的 Prometheus textfile collector，加载 `deploy/k3s-fleet/alerts.yml`，并用站点现有 Alertmanager 管理通知和计划维护静默。配置基于采集目标 `up` 的现有规则检测整个 textfile exporter 失联。历史保留和站点告警传递由 Prometheus 提供。Pod、节点现有项目告警及 Redfish 健康仍从云管控制台查看。

## 快照、滚动升级与隔离恢复

### 快照

`backup` 从经过身份验证且 etcd 就绪的 Server 按需生成原生快照，经管理网 SSH 流式导出。目录必须位于预先保护的异机备份卷且尚不存在，父目录权限为 `0700`。产物包括 `snapshot` 与 `manifest.json`，文件权限为 `0600`。清单记录实际集群身份、k3s 版本、来源、采集时间、大小和 SHA-256。调度、加密备份卷及异地保留由站点负责。用 `-escrow-token-out` 可将恢复所需的 Server token 写入另一套 owner-only 托管目录，也可以由既有密钥管理流程单独托管。令牌从 SSH 文件上传下载，命令行和报告均不携带其值。

```sh
k3s-fleet backup -plan fleet.json -approve FLEET_SHA256 -known-hosts /secure/known_hosts \
  -nodes server-02 -backup-dir /protected/backups/site-20261210 \
  -escrow-token-out /separate/escrow/site-20261210.token
```

### 滚动升级

升级前在云管启用并分别审批禁用调度和驱逐。站点 Worker 需要现有 `kubernetes-site` 账号及对应读写授权。完成驱逐后，用 `upgrade-plan` 生成待批准的变更摘要，绑定一个节点、驱逐回执、快照和新版本制品。仅支持向前升级到后续补丁、build 或下一次版本。先逐台升级 Server，再升级 Agent。本站应预先验收业务探针、停机窗口、发行说明和应用兼容性。

```sh
k3s-fleet upgrade-plan -plan fleet.json -nodes server-01 -drain-operation OPERATION_ID \
  -backup-dir /protected/backups/site-20261210 -target-version TARGET_VERSION -binary-sha256 BINARY_SHA256
k3s-fleet upgrade -plan fleet.json -nodes server-01 -drain-operation OPERATION_ID \
  -backup-dir /protected/backups/site-20261210 -target-version TARGET_VERSION -binary-sha256 BINARY_SHA256 \
  -binary /approved/k3s-next -known-hosts /secure/known_hosts -approve-change CHANGE_SHA256
```

发送前核对近 24 小时经过摘要校验的快照、集群锚点、节点 UID、成功驱逐收据、当前 Pod、其他节点的 Ready 和 etcd 状态。一次只容许一个节点禁用调度。流程核对远端二进制版本与摘要，用 systemd 切换制品并等同一节点报告目标版本。返回 `ready_for_scheduling_approval` 后，在云管刷新站点快照，单独批准恢复调度，并确认应用探针及副本正常后继续下一台。升级异常保留节点的禁用调度状态，检查现场日志并走批准的恢复流程。

### 隔离恢复

准备闲置同架构 Linux 节点及阻断到生产网的恢复网络。确保它有供 k3s 选址的路由，并预装 Netcat。恢复入口要求目标地址和 DMI UUID 都不属于源集群，远端执行前检查无法连接原 Server 和 API 地址。站点仍须核对网络隔离与源集群停止接收写入的策略。使用与原快照版本相同且经批准的 k3s 制品。

```sh
k3s-fleet restore-plan -plan fleet.json -backup-dir /protected/backups/site-20261210 \
  -recovery-address RECOVERY_IPV4 -recovery-system-id RECOVERY_UUID -binary-sha256 BINARY_SHA256
k3s-fleet restore -plan fleet.json -backup-dir /protected/backups/site-20261210 \
  -recovery-address RECOVERY_IPV4 -recovery-system-id RECOVERY_UUID -binary-sha256 BINARY_SHA256 \
  -binary /approved/k3s -server-token /separate/escrow/site-20261210.token \
  -known-hosts /secure/known_hosts -approve-change CHANGE_SHA256
```

恢复在专用数据目录重建单成员 etcd，再启动只监听本机且禁用 Agent 与调度器的验证服务。核对还原后的 `kube-system` UID，记录采集与读回时间。隔离服务不接管生产流量。验收还需读回已批准的业务对象和数据，单独验证 PVC 及数据库备份，记录故障时刻和可接受的 RPO／RTO，再按现场恢复方案审批切换。

## 现场验收

先验 1 台真实 BMC 与空盘安装，再验 3 Server + 2 Agent，最后扩大到 20 台。保留全批预检、安装镜像与回执、20/20 Ready、跨节点网络／DNS／入口／存储、单 Server 故障、真实告警送达、滚动升级与隔离读回证据。仓库测试可使用 `CMP_FLEET_LAB` 和 `CMP_FLEET_RECOVERY_LAB` 指向隔离容器运行 `go test -v ./app/fleet`。三 Server 验证了 etcd Ready、真实 RBAC 与已有 Pod 阻止维护，另在无外部网络的 k3s 容器中完成真实 etcd 快照恢复、ConfigMap 和源集群 UID 读回。

### 工作负载交付门槛

为待验集群预先建立独立命名空间和两个标有 `cloud-manager.birdordev.com/fleet-proof=<计划 id>` 的专用 Pod，分别放到两台机器。两 Pod 都使用同一份带摘要的探针镜像，镜像提供 `nslookup`、`wget`、`sha256sum` 和常用 shell 工具。用固定内容准备 `/ready` HTTP 响应和独立 RWX 测试卷内的 `ready` 文件。将该卷挂在两个 Pod 的 `/fleet-proof`。配置可经 Ingress 控制器 Service 和指定 Host 到达的测试路由。

在计划的 `acceptance` 填写 `namespace`、`client`、`peer`、`container`、`image`、`peer_port`、`service`、`service_port`、`ingress`、`ingress_service`、`ingress_host`、`ingress_port`、`claim` 和 `content_sha256`。更新审批摘要后执行 `k3s-fleet accept -plan fleet.json -approve SHA256 -known-hosts /secure/known_hosts`。它验证全部计划节点和 Kubernetes 对象身份，再检查镜像已运行、DNS、跨节点 Pod 网络、Service、带 Host 的 Ingress 路由，以及独立卷的跨节点写入和读回。卷探针只在专用卷创建独立随机文件，并在读回后清理。报告保存各项结果和集群 UID。外部用户经机房负载均衡和 TLS 到达应用的路径仍需从外部探针验收。

### 容量与单节点维护余量

`k3s-fleet capacity -plan fleet.json -known-hosts /secure/known_hosts` 输出物理主机可见容量、Kubernetes 可分配量、Pod requests 和声明的 limits。同步检查集群身份和 Pod 分页版本。对每个 Agent 计算下线后其他 Ready 且可调度 Agent 的剩余量，与迁移需求比较，并单列本地数据卷、PVC、亲和性和拓扑分布等放置约束。另显示尚未调度的 Pod 数量。该报告是总量检查，现场仍需通过驱逐预检与实际调度核验 PDB、污点、GPU 等资源及每个 Pod 的落点。实时主机使用量由 `observe` 展示，两个口径独立。

### 退役和替换

先以独立审批完成节点禁用调度与驱逐，再对同一台裸机执行审批关机并刷新完整 Redfish 盘点。准备六项绑定输入：原计划、原节点名、原 Node UID、驱逐操作、关机操作和最近 24 小时内的当前版本快照。运行 `retire-plan -plan FILE -nodes NODE -node-uid UID -drain-operation ID -shutdown-operation ID -backup-dir DIR` 生成变更摘要。用同样的参数执行 `retire`，并提供 `-approve-change SHA256 -known-hosts FILE`。

退役检查其他节点与 etcd 就绪、原硬件确实关机、当前驱逐回执、对象 UID 及资源版本。Server 退役还要从幸存 Server 读取 etcd，确认两名投票成员的地址。幸存 Server 须安装 `/usr/local/bin/etcdctl`。当 etcd 成员尚未收敛时保留待复核结果，经只读重查确认后再接入替换机。恢复第三个 Server 时把任一健康的幸存 Server 放在更新计划的首位，以现有集群的 HTTPS 注册地址执行新节点 `join`。Agent 按新硬件 UUID 与资产归属更新计划后重新加入。扩容与替换结束后刷新台账和核对新的集群清单。

计划带有工作负载验收配置时，滚动升级在写入前和节点恢复 Ready 后均核验 Service 和 Ingress 探针。探针 Client 必须运行在维护目标之外。业务探针失败会保留暂停调度状态。

### 云管机房工作台

按本地连接器登记流程创建一个专用于机房观测的 viewer 服务主体和连接器。它与集群内的 Pod 连接器分别上报，避免互相覆盖。计划中可为每台机器填写 `rack`。在站点执行器周期运行 `k3s-fleet publish -plan FILE -approve SHA256 -known-hosts FILE -fleet-connector ID -connector-token FILE`，由该项目的 Redfish 盘点和站点实测生成一份整批快照。

打开「本地资源」并查看该连接器，按机架检查 BMC 电源、硬件健康、主机、k3s 服务、Kubernetes 节点与 etcd 状态，并查看最近八条状态变化。可从资产、Pod 监控、项目告警和操作记录继续排查。磁盘、网络和近期诊断计数显示在同一列表，完整时序仍由 Prometheus 保留。Redfish 数据过期或无权读取时，工作台标记为未知，并保留连接器自己的观测时间。

机房快照的集群记录携带已审批计划的 `plan_sha256`。Redfish 读取出错时，发布命令仍尝试上报带未知硬件状态的快照，并返回失败供站点定时任务记录。完成 20 台物理机交付后，用该快照和私网 k3s 快照运行[机房与三云联合验收](../acceptance/hybrid-runtime.md#20-节点机房与三云联合验收)。

### 网络、交付进度和故障见证

可在计划加入 `network`。填写 `management_cidr`、`bmc_cidr`、`pxe_cidr`、`registration_ipv4` 数组和已有路由 `existing_cidrs`。执行 `network-check -plan FILE` 核对网段互斥、各节点管理地址、注册 DNS 解析结果及已标注的控制面机架。配置后，`preflight` 和 `pxe` 同样核对该结果。网络定义仍需与实际交换机、DHCP 和 VIP 配置核对。

`progress -plan FILE -known-hosts FILE` 只读聚合每台机器的 PXE 操作、开机、安装回执和入群状态。操作中心仍负责独立审批。重试时从已提交记录前进；更换目标后必须更新清单和审批摘要。

现场分别在注入前、故障时及恢复后执行 `drill-capture -plan FILE -known-hosts FILE`，将三份输出保存到证据目录。执行 `drill-check -plan FILE -scenario server-loss -nodes NODE -baseline BEFORE.json -failure DURING.json -recovered AFTER.json -max-recovery 5m -max-api-read-ms 3000 -require-20` 生成验收结论。还支持 `agent-loss`、`api-failover`、`pdb-block` 和 `connector-loss`，连接器演练省略 `-nodes`。工具检查同一集群、同一批准清单、节点 UID、其他节点健康、固定 API 可用及指定的故障和恢复。报告里的耗时基于离散观测点。告警送达、控制台 P95 和 BMC 回执丢失分别保留原始验证材料。

连接器断联演练的三次采证均指定同一个 `-fleet-connector ID`，在发布快照的同一站点执行器采证，使用具有项目只读权限的中央 API 身份。站点与中央数据库的时间校验允许最多 30 秒时钟偏差。先发布绑定当前计划摘要的机房快照并采集在线基线，再暂停机房连接器上报。等待中央 API 将其标为离线，采证结束后再恢复上报，最后采集重连结果。断联期间保持站点执行器到 k3s 与中央 API 的读取路径可用。

校验会核对原快照在离线时的入库时间和完整内容摘要，以及重连后快照的计划与 20 台机器身份。恢复快照必须在离线采证结束后重新采集并入库。仅恢复心跳或重放旧采样都会失败。报告保存离线保留和恢复快照的摘要，恢复耗时从离线采证开始计到恢复采证读取完成。旧版只含连接器状态的证据需重新采集。

#### 节点失联与恢复通知回执

在机房所属项目启用 Kubernetes 节点盘点和该项目的 Webhook 告警订阅。同步站点、中央数据库和接收端时钟。接收端先验签，按 `X-Webhook-Delivery` 持久化签名绑定的原始正文 SHA-256 和入库时间，再返回 2xx。开启与恢复必须来自同一个告警 ID。试点可选 3 Server + 2 Agent，20 节点交付验收须设置 `require_20: true`。

为 `cloud-manager event-verify-node-alert SINK < manifest.json` 准备以下字段。使用 `CLOUD_MANAGER_EVENT_PROFILES` 中已登记的同一条 Webhook 配置，从 PostgreSQL 主库执行只读核对。

| 字段 | 取值 |
|---|---|
| `plan`、`plan_sha256` | 已批准清单和 `k3s-fleet plan` 输出的 SHA-256 |
| `scenario`、`node` | `server-loss`、`agent-loss` 或 `api-failover`，以及目标节点名 |
| `require_20`、`maximum_recovery_ms`、`maximum_api_read_ms` | 节点规模要求、恢复预算和固定 API 读取延迟预算 |
| `baseline`、`failure`、`recovered` | 故障前、故障中和恢复后的三份 `drill-capture` JSON |
| `delivery.sink`、`delivery.tenant`、`delivery.project` | 告警投递目标和项目 |
| `delivery.account`、`delivery.site`、`delivery.cluster_id` | Kubernetes 盘点账号、站点和盘点对象 ID。盘点使用的命名空间锚点 UID 可能与 `kube-system` UID 不同 |
| `delivery.alert_id`、`delivery.deadline`、`delivery.maximum_delay_ms` | 告警 ID、证据截止时间和告警生成至投递结算的最长耗时 |
| `delivery.opened`、`delivery.resolved` | 两条独立接收记录。每条含 `delivery_id`、小写十六进制 `body_sha256` 和 `received_at` |

在截止时间之后运行。报告核对同一 Node UID、告警版本顺序、开启与恢复事件的原始正文摘要、2xx 结算和耗时，差异以非零退出码和 `delivery.issue` 标识。恢复原因为 `monitoring_ended` 的记录无法通过。将报告与接收端导出分别保存。Prometheus 与 SMTP 的送达需要各自留存证据。

#### 固定 API 入口切换

使用 [专用探针 RBAC](../../deploy/k3s-fleet/api-probe-rbac.yaml)，为短期服务账户令牌授权读取 `kube-system`。在各 Server 的现有审计策略前部添加以下规则，保留 `ResponseComplete` 阶段。三台 Server 应采用相同审计策略、时钟同步和阻塞式 JSON 审计日志，日志路径为 `/var/lib/rancher/k3s/server/logs/audit.log`。采证通过现有主机指纹固定的 SSH 通道读取每台健康 Server 最近 1 MiB 的日志，只提取匹配请求的记录。 [K3s 审计配置](https://docs.k3s.io/security/hardening-guide) · [Kubernetes 审计策略](https://kubernetes.io/docs/tasks/debug/debug-cluster/audit/)

```yaml
- level: Metadata
  users: ["system:serviceaccount:kube-system:cloud-manager-api-probe"]
  verbs: ["get"]
  resources:
    - group: ""
      resources: ["namespaces"]
```

三次 `drill-capture` 都传 `-api-probe-ca /secure/server-ca.crt -api-probe-token /secure/api-probe-token`。把集群 CA 和短期令牌分别保存在仅文件所有者可访问的普通文件中。探针通过计划中的固定 HTTPS 入口读取命名空间 UID，从响应取得审计 ID，并在健康 Server 的本地日志核对成功事件。先采基线，确认 `api_probe.backend` 是拟停用的 Server，再按现场演练流程停用该 Server、采集故障时证据，最后恢复并采集第三份证据。

```sh
k3s-fleet drill-check -plan fleet.json -scenario api-failover -nodes SERVER \
  -baseline before.json -failure during.json -recovered after.json \
  -max-recovery 5m -max-api-read-ms 3000 -require-20
```

报告列出三个阶段实际处理请求的 Server，以及通过固定入口直接读取的最大延迟。故障阶段必须观察到原 Server 失去就绪状态，且审计记录显示由其他健康 Server 响应。第三次请求可由任一已批准且健康的 Server 处理。三次请求各用不同审计 ID，恢复耗时从故障采证开始计到恢复请求完成。该结果证明采样时固定入口切换成功。持续可用性与业务请求的中断时长另由现场连续探针记录。

隔离环境使用三台 K3s v1.34.11 Server 和一个 TCP 转发入口实测。首台 Server 停用后，另一台接管探针请求。重启原 Server 并确认原 Node UID 后完成恢复采样，验收通过。三次直接读取的最大延迟为 8 毫秒，故障采证开始至恢复请求完成为 9.329 秒。机房入口的时延与可用性以现场记录为准。

#### PDB 阻塞演练

将[专用演练清单](../../deploy/k3s-fleet/pdb-drill.yaml)部署到演练命名空间。将 Pod 标签和 PDB 选择器中的 `lab` 同步改为机房计划的 `id`，并将测试 Pod 放到计划中的待验 Node。用该清单的示例名称时，在计划填写 `"pdb_drill":{"namespace":"fleet-pdb-drill","pod":"pdb-probe","budget":"pdb-probe"}`，重新审批计划摘要。探针身份读取 `kube-system`、指定 Pod 和指定 PDB，并有权限请求该 Pod 的 Eviction 子资源。Kubernetes 对干运行和实际请求使用相同的授权检查，短期令牌只分配给本次演练。 [Kubernetes 服务端干运行授权](https://kubernetes.io/docs/reference/using-api/api-concepts/#dry-run-authorization)

每次运行 `drill-capture` 时都传 `-approve SHA256 -api-probe-ca /secure/server-ca.crt -pdb-probe-token /secure/pdb-probe-token`。探针在 URL 和删除选项中都指定 `dryRun=All`，携带 Pod UID 和资源版本，并在请求后重读 Pod 及 PDB 确认本次采样期间未变更。基线使用 `minAvailable: 0`，将预算收紧为 `1` 后采集阻塞证据，再改回 `0` 并采集恢复。每次采集前等待 PDB 控制器报告当前代次，且测试 Pod 保持 Ready。HTTP 429 只有带有 `DisruptionBudget` 原因时才算预算拒绝。 [Kubernetes Eviction 响应语义](https://kubernetes.io/docs/concepts/scheduling-eviction/api-eviction/)

```sh
k3s-fleet drill-check -plan fleet.json -scenario pdb-block -nodes NODE \
  -baseline before.json -failure during.json -recovered after.json \
  -max-recovery 5m -max-api-read-ms 3000 -require-20
```

结果记录三次预算代次以及同一 Pod 和 PDB 的 UID。故障阶段外，干运行都应通过。实际生产驱逐仍通过云管的审批和执行流程。

在隔离 K3s v1.34.11 环境中，测试 Pod 保持 Ready。预算代次 1、2、3 分别返回 HTTP 201、带有 `DisruptionBudget` 原因的 429、以及 201。三次探针均核对了 Pod 与 PDB 的前后资源版本。

`restore-plan` 与 `restore` 可同时指定 `-probe-namespace`、`-probe-name`、`-probe-key`、`-probe-sha256`。恢复后只读指定 ConfigMap 文本值并核对摘要。结果返回校验状态，应用数据原文留在隔离恢复环境。这项检查与业务 PVC 和数据库的独立数据恢复相配合。

### 滚动重启操作系统

在指定节点完成独立审批和驱逐后，用 `boot-id -plan FILE -nodes NODE -known-hosts FILE` 读取当前启动代次。再运行 `reboot-plan -plan FILE -nodes NODE -node-uid UID -drain-operation ID -backup-dir DIR -boot-id ID`。执行 `reboot` 时提供同样的参数和 `-approve-change SHA256 -known-hosts FILE`。每个主机启动代次只登记一次重启。SSH 在重启期间断开后，按新启动代次、原 Node UID、集群和业务探针重新核验。通过后仍由独立审批恢复调度。

### 定时备份与保留

部署目录 `deploy/k3s-fleet/systemd` 包含每天运行一次的备份定时器、服务和包装脚本。将 CLI 安装为 `/usr/local/bin/k3s-fleet`，包装脚本安装为 `/usr/local/lib/cloud-manager-fleet/backup.sh`，以独立站点执行用户运行。通过 `/etc/cloud-manager/fleet-backup.env` 设置 `FLEET_PLAN`、`FLEET_APPROVED_SHA256`、`FLEET_KNOWN_HOSTS`、`FLEET_BACKUP_SERVER`、`FLEET_BACKUP_ROOT` 和 `FLEET_ESCROW_ROOT`。备份卷应位于集群之外，令牌托管目录应和快照目录隔离。站点按自己的保留和异地复制策略保存快照。验收应包含断连补跑和还原演练。

## 交付与运维逐项复核

| 批次 | 可执行检查 | 现场证据 |
|---|---|---|
| 1. 清单与预检 | `plan`、`preflight`、`network-check` | 核对管理网、BMC、PXE、机架和硬件清单与现场一致 |
| 2. 两条装机入口 | `hosts`、`pxe`、`install-spec`、`install-confirm`、`install-reconcile` | 验证 Linux 基线、空盘安装和装机回执中断后的原记录 |
| 3. 分批编排 | 限定批次，使用 `progress` 复核原操作及回执 | 重试同一单机，核对相关 BMC 派发记录 |
| 4. k3s 引导 | `join`、`verify` | 核对 3 Server、17 Agent 和固定入口 |
| 5. 纳管与身份 | `enroll`、`publish` | 比较 Redfish UUID、操作系统和 Kubernetes Node UID |
| 6. 交付验收 | `accept` | 验证跨节点网络、入口、DNS、镜像及专用共享卷 |
| 7. 机房工作台 | 本地资源中的机房连接器视图 | 核对机架、实体资产和 Pod 入口 |
| 8. 监控 | `observe`、`publish`、Prometheus | 核对指标新鲜度和真实告警送达 |
| 9. 跨层诊断 | 最近状态变化、诊断计数、活动告警与操作入口 | 在维护窗口演练告警静默和恢复通知 |
| 10. 滚动维护 | `upgrade`、`reboot` 和独立恢复调度 | 验证实际跨版本升级及业务探针 |
| 11. 单机替换、退役与扩容 | `retire`、更新计划后 `join` | 核对旧机隔离、PV 迁移及 etcd 成员收敛 |
| 12. 容量余量 | `capacity`、`observe` | 让最大工作节点退出，验证业务重新调度 |
| 13. 凭据执行 | 独立安装器、SSH 主体、镜像及节点运维身份 | 演练轮换、撤权、重启和发出请求后的只读对账 |
| 14. 恢复 | 定时 `backup`、隔离 `restore` 和摘要读回 | 单独验证生产 PVC、数据库与业务 RPO／RTO |
| 15. 实机分批验收 | 1 台、3 Server + 2 Agent、20 台分批运行 `progress` 和 `accept` | 记录每批实测时长、失败位置及回退结果 |
| 16. 故障联验 | `drill-capture`、`drill-check -require-20` | 保存固定入口切换和 PDB 拒绝恢复报告，以及 BMC 回执丢失、告警送达、控制台 P95 的现场证据 |
