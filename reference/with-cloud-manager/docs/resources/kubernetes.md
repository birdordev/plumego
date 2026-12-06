# Kubernetes 集群、节点池和工作负载

[返回云管文档目录](../../README.md)

## 自建 Kubernetes 和 K3s

云管可把本地开发集群作为 `kubernetes-site` 账号纳入项目。集群和已授权命名空间的工作负载使用同一资源清单、拓扑、变更历史、导出和盘点状态入口。机房服务器通过独立 Redfish 账号接入，并可放入同一项目。 [裸金属机房接入](../virtualization/bare-metal.md)

执行 `cloud-manager migrate` 应用 `0313_kubernetes_site_identity` 后，在「云账号」登记厂商「自建 Kubernetes / K3s」，凭据引用示例为 `sites/dev-k3s`。部署者在控制器可到达的管理网选择 HTTPS API Server 地址、可信 CA、一个专用采集 ServiceAccount，以及预先核对的锚点命名空间 UID。以项目为单位选择允许采集的业务命名空间。K3s 客户端地址需与 API Server 证书匹配。 [K3s 集群访问](https://docs.k3s.io/cluster-access) · [Kubernetes 对象 UID](https://kubernetes.io/docs/concepts/overview/working-with-objects/names/)

私有 JSON 配置使用绝对路径并设为仅文件所有者可读。`credential_revision` 填入核验通过后的凭据版本。账号处于待校验时填写当前版本加一，新账号从版本 `1` 开始，因此配置填 `2`。已就绪账号使用当前版本。`site` 是盘点计划和资产查询的站点标识，`identity_uid` 同时用作集群资产 ID。核验绑定站点及 UID，同租户的同一锚点只能关联一个账号。轮换凭据后按待校验规则更新配置，再重新核验。

```json
{
  "credential_ref": "sites/dev-k3s",
  "credential_revision": 2,
  "site": "dev-local",
  "name": "开发集群",
  "endpoint": "https://k3s.dev.example:6443",
  "allowed_endpoint_cidrs": ["10.24.18.0/24"],
  "ca_pem": "<API Server CA PEM>",
  "bearer_token": "<专用采集凭据>",
  "identity_namespace": "cloud-manager-anchor",
  "identity_uid": "<已核对的命名空间 UID>",
  "namespaces": ["dev", "test"]
}
```

| 授权范围 | 需要的读取权限 |
|---|---|
| 控制面 | 非资源路径 `/version` 的 `get` |
| 锚点 | `namespaces` 的 `get`，`resourceNames` 限定到锚点名称 |
| 每个采集命名空间 | `apps` 的 `deployments`、`statefulsets`、`daemonsets`，以及 `batch` 的 `jobs`、`cronjobs`，授权 `list` 和 `watch` |

可填写 `allowed_endpoint_cidrs`，将站点采集和操作限制在部署批准的 API Server 管理网。每次新建连接核对所有解析结果，范围外的任一地址都会使连接被拒绝。实际拨号使用本次检查过的数值地址，证书仍匹配原始主机名。独立节点凭据沿用站点网段。单独配置的扩缩容与重启凭据须填写和采集配置等价的网段，修改网段后订阅会重新列举。 [网段填写规则](../virtualization/bare-metal.md#redfish-裸金属只读盘点)

资源权限使用命名空间内的 RoleBinding。建议为采集身份使用短时 TokenRequest 凭据。私有配置可填写 `bearer_token`，也可改用绝对路径 `bearer_token_file`，例如将 Pod 中 `serviceAccountToken` 投射卷内的令牌路径配置给控制器。两种字段择一，令牌须为仅文件所有者可读的常规文件。投射卷应以目录挂载，`subPath` 单文件挂载无法接收更新。支持挂载目录内的符号链接更新，机房外的控制器也可由站点凭据代理原子替换私有令牌文件。 [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/) · [Kubernetes 投射令牌](https://kubernetes.io/docs/concepts/storage/projected-volumes/#serviceaccounttoken-projected-volumes)

CLI、控制器和 Worker 在每轮创建 Kubernetes 客户端时读取一次令牌。文件不存在、权限过宽或内容无效时，该轮以失败结束。下一轮读取更新后的文件。同一 ServiceAccount 在原有授权范围内自动续签时，无须改写 JSON 或推进平台凭据版本。撤销旧权限、变更服务身份或调整采集范围时，仍按账号凭据轮换流程执行。

独立节点读取、节点调度、驱逐预检、驱逐执行、扩缩容和重启配置也可使用 `bearer_token_file`。各角色继续使用独立 ServiceAccount 和文件。云管在出站前核对实际令牌，并拒绝把已读取的同一令牌文件作为另一角色的凭据。

Kubernetes 1.28 及以上建议在站点及各角色的私有配置中填写 `"service_account": {"namespace":"cloud-manager","name":"inventory-reader","uid":"<ServiceAccount UID>"}`。用 `kubectl -n cloud-manager get serviceaccount inventory-reader -o jsonpath='{.metadata.uid}'` 获取 UID。云管用本轮令牌调用 `authentication.k8s.io/v1` 的 `SelfSubjectReview`，同时核对 API Server 识别的名称和 UID，再检查集群锚点。该接口通常由 Kubernetes 的 `system:basic-user` ClusterRole 授权，请求计入身份读取预算。 [Kubernetes 客户端身份查询](https://kubernetes.io/docs/reference/access-authn-authz/authentication/#api-access-to-authentication-information-for-a-client)

启用后，与站点或读者配对的角色也须配置自己的 ServiceAccount。两份由同一 ServiceAccount 签发的令牌不能分别作为读写凭据。令牌误换成另一账户或 ServiceAccount 被同名重建时，采集保留上轮完整快照，写任务无法通过派发校验。同一对象的令牌续签可以继续热轮换。更改绑定会让工作负载订阅重新列举。

```sh
export CLOUD_MANAGER_KUBERNETES_SITE_PROFILE=/run/secrets/cloud-manager/dev-k3s.json
cloud-manager verify-kubernetes-site TENANT dev-k3s
cloud-manager scan-kubernetes-site TENANT dev-k3s dev-local kubernetes-cluster
```

在 `CLOUD_MANAGER_CONTROLLER_PROFILES` 里把 `sites/dev-k3s` 映射到同一私有文件。进入「云账号 → 盘点计划」，登记 `kubernetes-cluster`，并为已盘点集群选择 `kubernetes-workloads` 或 `kubernetes-workload-watch`。集群盘点和工作负载快照由普通控制器执行，持续订阅由 `workload-controller` 执行。调度计划中的地域须匹配 `site`，工作负载计划的目标须匹配锚点 UID。网络故障、授权失效及 UID 不符会记录失败并保留最近的完整记录。控制台显示集群版本和工作负载状态。

集群、节点、工作负载快照和持续订阅可共享站点读取预算。升级普通控制器及持续订阅控制器前应用 `0325_kubernetes_site_read_budgets`。 [站点预算配置](../inventory/project-assets.md#自建-kubernetes-与-k3s-定时采集读取预算)

上线前可用项目只读预检核对站点版本、采集命名空间和实际列举或订阅权限。账号所属项目还可在启用专项计划前验证各独立读取身份，并将脱敏结果纳入签名发布材料。 [自建站点项目预检](../acceptance/inventory-and-capacity.md#自建-kubernetes-和-k3s-的项目预检) · [专项盘点预检](../acceptance/inventory-and-capacity.md#专项盘点预检)

### 查看自建集群节点

执行 `cloud-manager migrate` 应用 `0315_kubernetes_site_nodes`，升级 API 和普通 `controller`。先核验账号并盘点父集群，再为节点采集创建独立的只读 ServiceAccount。通过 ClusterRole 授予核心 API 组中 `nodes` 的 `list`，以及 `namespaces` 的 `get`，后者用 `resourceNames` 限定为锚点名称。节点采集复用站点 HTTPS 端点和 CA，前后都复核锚点 UID。 [Node API](https://kubernetes.io/docs/reference/kubernetes-api/core/node-v1/) · [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/)

在站点私有配置里添加 `"node_reader": "/run/secrets/cloud-manager/dev-k3s-nodes.json"`。节点凭据文件只允许所有者读取，`cloud_identity` 绑定已经核验的锚点及站点，`credential_revision` 与站点文件及账号版本一致。使用该独立 ServiceAccount 的令牌，轮换后同步更新配置。

```json
{
  "cloud_identity": "kubernetes-site:<锚点 UID>:dev-local",
  "credential_revision": 2,
  "bearer_token": "<节点读取凭据>"
}
```

账号所属项目可在「盘点计划」添加「Kubernetes 节点快照」，「地域」填站点标识，「目标」填锚点 UID。也可以使用 CLI。

```sh
cloud-manager cloud-accounts schedule-add TENANT PROJECT dev-k3s <<'JSON'
{"kind":"kubernetes-nodes","region":"dev-local","target_id":"<锚点 UID>","interval_seconds":600,"enabled":true}
JSON
cloud-manager assets cluster-nodes TENANT PROJECT ANCHOR_UID --account dev-k3s --region dev-local
```

控制台在自建集群行打开「查看节点」。项目 API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/kubernetes-clusters/{asset}/nodes?account=…&region=…`，仅账号所属项目且父集群可见的主体可读取。成功响应包含采集时间、快照编号和节点页。续页沿用 `snapshot` 和 `next_offset`，CLI 对应 `--snapshot` 和 `--offset`。服务返回 409 时从第一页重新读取，暂无当前凭据版本的可用快照时返回 404。

快照包含节点名称、UID、就绪和可调度状态、Kubelet 版本，以及 CPU、内存、Pod 数和临时存储的容量与可分配量。资源数量沿用 Kubernetes 原始单位。每个集群最多接收 2000 个节点。远端分页必须来自同一个集合版本，游标过期、采集失败或超过上限时保留上一份完整快照。 [Kubernetes Node 状态](https://kubernetes.io/docs/reference/node/node-status/) · [Kubernetes 分页语义](https://kubernetes.io/docs/reference/using-api/api-concepts/#retrieving-large-results-sets-in-chunks)

节点页的可选 `conditions` 字段包含已上报的 `memory_pressure`、`disk_pressure`、`pid_pressure` 和 `network_unavailable`。状态为 `True`、`False` 或 `Unknown`，未上报的条件省略。快照和 CLI 沿用同一结构，控制台在「节点条件」中展示各项状态。厂商自定义条件、原始原因、消息及地址不进入项目快照。

启用「Kubernetes 节点快照」并运行告警控制器后，可在「项目告警」筛选「Kubernetes 节点未就绪」和「Kubernetes 节点条件异常」。告警详情展示节点 UID，并链接到该集群的资源清单。 [触发与恢复条件](../operations/project-operations.md#项目告警)

#### 禁用或恢复节点调度

执行 `cloud-manager migrate` 应用 `0316_kubernetes_node_scheduling`，升级 API 和 Worker。在账号所属项目启用写入，并为站点添加 `set-node-scheduling` 放量规则。账号写入状态变化后，按新凭据版本更新站点、节点读取和节点写入配置，再重新盘点。审批和首次派发会复核放量规则。

站点私有配置增加 `"node_writer": "/run/secrets/cloud-manager/dev-k3s-node-writer.json"`。文件内填写 `cloud_identity`、`credential_revision`、`bearer_token` 和 `allowed_node_names`。为写入身份授予指定节点的 `patch`，通过 `resourceNames` 限制节点，并授予锚点命名空间的单资源 `get`。节点读取身份增加对应节点的 `get`，用于写前检查和只读对账。三个身份沿用同一 API Server、CA 和锚点。 [Node API](https://kubernetes.io/docs/reference/kubernetes-api/core/node-v1/) · [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/)

在控制台的节点快照打开「禁用调度」或「恢复调度」，也可以向 `POST /v1/tenants/{tenant}/projects/{project}/kubernetes-nodes/scheduling` 提交申请。`If-Match` 使用父集群资产的归属版本，`Idempotency-Key` 使用调用方的请求标识。请求体绑定当前快照、节点 UID、名称和目标状态。

```sh
cloud-manager operations set-node-scheduling TENANT PROJECT --idempotency-key node-maintenance-001 --if-match OWNERSHIP_REVISION <<'JSON'
{"account":"dev-k3s","region":"dev-local","asset_id":"<锚点 UID>","snapshot":"<节点快照 ID>","uid":"<节点 UID>","name":"worker-01","unschedulable":true}
JSON
```

独立审批后，Worker 先核对节点 UID 和当前调度状态，再按远端资源版本条件写入。同一集群的活动变更串行执行。恢复调度要求节点为 Ready。禁用调度会保留已有 Pod，适合进入维护前停止接收新调度。响应丢失时凭同一操作的标记和节点状态进行只读核验。操作进入待复核后，审批人可通过「重试观测」恢复核验。节点列表按盘点计划刷新，操作详情单独显示写入核验的结果。 [Kubernetes 条件更新](https://kubernetes.io/docs/reference/using-api/api-concepts/#updates-to-existing-resources)

节点读取身份需要对 `/version` 执行 `get`。对于已记录受理版本的请求，Worker 在准备派发和发送 PATCH 前核对实时 `gitVersion`，包括 K3s 后缀。版本不符时不发送写入，应刷新集群和节点快照后重新申请、审批。最后一次远端核验之后，Worker 再检查任务租约、审批、放量和恢复冻结。应用版本记录迁移前已受理的请求按节点标识、对象版本和授权核验。已发出的操作只读核对节点和操作标记，恢复调度只在实际状态可调度且节点为 Ready 时结案。

发布验收使用 `verify-node-scheduling` 从独立节点读取身份采证。应用 `0322_node_scheduling_admission_version` 后重新盘点再提交验收操作，让受理账本保存版本与观测时间。先归档禁用调度证据，再提交恢复调度。每次采证都核对节点 UID、调度状态和同一操作的远端标记。 [自建集群节点调度验收](../acceptance/kubernetes.md#自建集群节点调度验收)

#### 节点驱逐预检

项目管理员可用 `preflight-node-drain` 检查当前节点上的 Pod 和中断预算。命令通过主库核对账号所属项目、父集群归属版本及当前节点快照，使用两次授权检查覆盖远端观测窗口。报告会列出允许命名空间中的候选 Pod、阻塞原因和可跳过项。其他命名空间只输出汇总数。

将站点凭据引用配置在 `CLOUD_MANAGER_CONTROLLER_PROFILES`，并在对应的站点私有配置增加 `"node_drain_reader": "/run/secrets/cloud-manager/dev-k3s-drain-reader.json"`。该独立私有文件包含 `cloud_identity`、`credential_revision` 和 `bearer_token`。预检身份需要对锚点命名空间和目标节点执行 `get`、对集群 Pod 执行 `list`，并在站点允许的命名空间内对 `policy/v1` 的 `poddisruptionbudgets` 执行 `list`。全局 Pod 读取用于发现节点上的越界工作负载，查询限定到该节点。 [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/) · [PodDisruptionBudget](https://kubernetes.io/docs/reference/kubernetes-api/policy/pod-disruption-budget-v1/)

```sh
cloud-manager preflight-node-drain TENANT PROJECT <<'JSON'
{"account":"dev-k3s","region":"dev-local","asset_id":"<锚点 UID>","snapshot":"<节点快照 ID>","ownership_revision":3,"uid":"<节点 UID>","name":"worker-01"}
JSON
```

报告的 `cordoned` 表示节点当前是否禁用调度。镜像 Pod 需要匹配节点拥有者才能跳过，DaemonSet 单独标记。未识别的控制器、正在终止的 Pod、`emptyDir`、`hostPath`、内联 CSI 或通用临时卷会阻塞驱逐。报告至多收集单节点 512 个 Pod 和每命名空间 128 个 PDB，超过上限、分页版本变化或授权变化会使整份报告失败。 [Kubernetes 节点维护](https://kubernetes.io/docs/tasks/administer-cluster/safely-drain-node/)

通过控制器与存储检查的 `Pending`、`Succeeded` 和 `Failed` Pod 标记为 `pod_phase_no_disruption_budget`。未就绪的 `Running` Pod 命中单个 `AlwaysAllow` PDB 时标记为 `unhealthy_eviction_always_allow`。使用默认 `IfHealthyBudget` 时，预检要求中断预算状态代次有效、目标健康副本数大于零，且扣除先前预留后仍达到该目标，才会标记为 `unhealthy_eviction_healthy_budget`。这三种情况均可在预检通过 PDB 检查且无需占用中断额度。 [Kubernetes PDB 策略](https://kubernetes.io/docs/tasks/run-application/configure-pdb/#unhealthy-pod-eviction-policy) · [Kubernetes 驱逐实现](https://raw.githubusercontent.com/kubernetes/kubernetes/v1.34.1/pkg/registry/core/pod/storage/eviction.go)

其余需要额度的候选 Pod 按稳定顺序预留同一 PDB 的额度。重叠匹配会阻塞，依赖过期状态或额度耗尽的候选项也会阻塞，待工作负载恢复后可重新预检。适用的驱逐原因参与审批指纹计算。 [PodDisruptionBudget API](https://kubernetes.io/docs/reference/kubernetes-api/policy/pod-disruption-budget-v1/)

对允许命名空间中可驱逐 Pod 引用的 PVC，预检读取同命名空间的 PVC 及其绑定的 PV，核对两侧的名称、UID、绑定状态和资源版本。读取身份需要在允许的命名空间对 `persistentvolumeclaims` 执行 `get`，并有集群级 `persistentvolumes` 的 `get` 权限。无需授予存储对象的 `list` 或写权限。每轮至多检查 128 个不同 PVC，同一 PVC 在预检中只读取一次。越界命名空间仍只计数。

带节点亲和性、`spec.local` 或 `spec.hostPath` 的 PV 会返回 `persistent_volume_node_bound`，涵盖 K3s 默认 `local-path`。找不到卷、权限不足、绑定不匹配或对象正在删除时返回 `persistent_volume_binding_unverified`。无节点亲和性的 NFS，或已验证可跨节点挂载的 CSI，可生成可批准的绑定摘要。CSI 驱动名须列入独立的 `node_drain_reader` 私有文件中的 `portable_csi_drivers`。其他来源返回 `persistent_volume_portability_unverified`。摘要只记录散列，报告省略 PV/PVC 的名称、路径、存储服务器和卷句柄。 [K3s 本地存储](https://docs.k3s.io/add-ons/storage) · [Kubernetes PersistentVolume](https://kubernetes.io/docs/reference/kubernetes-api/core/persistent-volume-v1/)

有效的预检报告可包含阻塞，退出成功表示观测完成。候选项反映当时的策略和额度，后续执行仍须重新查询并经过驱逐 API 的准入检查。

当 `preview.cordoned` 为 `false` 时，`preview.after_cordon_fingerprint` 根据同一份 Pod 和中断预算观测计算，并将面向执行的节点状态设为禁用调度。可用该值在维护前批准预期的驱逐计划。实际禁用调度后，重新预检并以当前 `preview.fingerprint` 与批准值核对。Pod 身份、存储绑定、影响范围或预算判定改变时须重新预检并审批。禁用调度后的报告仍使用原有指纹格式。

#### 审批并执行节点驱逐

停用旧驱逐 Worker 后运行 `cloud-manager migrate`，应用 `0317_kubernetes_node_drain`、`0318_node_drain_admission_version` 和 `0341_kubernetes_node_drain_storage`，再升级 API、控制台、预检 CLI 和 Worker。数据库从迁移后拒绝旧 Worker 登记新的驱逐派发。已登记的步骤继续按原 UID 只读对账，待派发的旧持久卷计划须重新预检。在账号所属项目启用写入，为站点增加 `drain-node` 放量规则。先禁用节点调度，刷新集群和节点快照，再执行驱逐预检。

站点私有配置增加 `node_drain_writer`，指向独立的绝对路径。写入文件包含 `cloud_identity`、`credential_revision`、`bearer_token`、`allowed_node_names` 和 `allowed_namespaces`。在允许的命名空间为写入身份授予核心 API 的 `pods/eviction` 的 `create`，并授予锚点命名空间单资源 `get`。预检读取身份增加允许命名空间内目标 Pod 与其 ReplicaSet、StatefulSet、ReplicationController、Job 控制器的 `get`，以及非资源路径 `/version` 的 `get`。 [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/) · [Eviction API](https://kubernetes.io/docs/concepts/scheduling-eviction/api-eviction/)

控制台在已禁用调度的节点行提供「申请驱逐」，可粘贴同一项目和节点快照的预检报告。项目 API 为 `POST /v1/tenants/{tenant}/projects/{project}/kubernetes-nodes/drain`。请求携带 `Idempotency-Key` 和父集群归属版本 `If-Match`。请求体包含预检报告中的集群作用域、`snapshot`、节点 `uid` 和 `name`、`fingerprint`，以及所有待驱逐 Pod 的 `namespace`、`name` 和 `uid`。若预检为某个 Pod 输出 `storage_fingerprint`，须原样提交该字段。候选清单包含当前 PDB 额度已耗尽的 Pod，镜像 Pod 和 DaemonSet 已在预检中单列。

```sh
cloud-manager operations drain-node TENANT PROJECT --idempotency-key node-drain-01 --if-match OWNERSHIP_REVISION < drain-request.json
```

独立审批后，Worker 首次派发前重新验证预检指纹和完整候选清单，再按稳定顺序逐个执行。每次只处理一个 Pod，复核该 Pod 的持久卷绑定并保存派发账本。发送前再次读取已绑定的存储对象，然后核对队列租约、审批、放量、凭据、恢复冻结和已登记的 Pod。驱逐 API 使用 Pod UID 和资源版本条件，平台通过独立只读请求核对 PVC/PV 资源版本。已确认拦截且租约仍有效时，本次派发登记撤回，操作进入 `node_drain_dispatch_blocked` 待复核，之前的步骤保留。租约已失效时，接管 Worker 对已登记的步骤只读核对。明确收到 Eviction API 的 429 时，按响应等待后重试。响应丢失后先只读核对原 UID，原 Pod 离开后才继续。若节点有新增待驱逐 Pod，操作转入待复核。操作详情提供逐 Pod 进度和派发尝试次数。人工「重试观测」沿用已存计划，只执行读取核验。 [Eviction API 状态与终止流程](https://kubernetes.io/docs/concepts/scheduling-eviction/api-eviction/#how-api-initiated-eviction-works)

登记后若节点已恢复调度、Pod 所属控制器或集群版本变化、写入身份查验失败，Worker 将当前步骤按发送前拦截结算。只要仍持原租约，本次派发次数和时间会恢复为登记前的值。已经发送的请求继续使用原派发记录核验 Kubernetes 回执和 Pod 状态。

#### 核对节点驱逐的发布证据

新申请记录受理时盘点得到的完整 Kubernetes `gitVersion`，包括 K3s 后缀。每次出站驱逐前，Worker 会用只读身份重新查询 `/version`，版本不一致时停止派发。升级迁移前受理的操作保留原执行语义，现场发布证据要求申请已记录版本。

驱逐成功后、重新启用调度前，在目标站点用候选构建采证。命令读取 `CLOUD_MANAGER_API_TOKEN` 和 `CLOUD_MANAGER_CONTROLLER_PROFILES`，要求当前项目管理权限。采证只使用独立的节点驱逐读取身份。

```sh
cloud-manager verify-node-drain TENANT PROJECT OPERATION_ID > node-drain.json
```

成功报告核对站点锚点、集群完整版本、节点 UID、禁用调度状态、审批与派发事件，以及每个获批 Pod 的账本和原 UID。DaemonSet 与匹配节点的镜像 Pod 单独计数。已经出现新的节点调度或驱逐操作、归属或凭据版本变化、存在原 Pod UID 或仍有待迁移 Pod 时，报告无法用于发布。用于签名和门禁的字段见[自建 Kubernetes 节点驱逐验收](../acceptance/release.md#自建-kubernetes-节点驱逐验收)。

### 自建 Kubernetes / K3s 持久卷盘点

应用迁移 `0342_kubernetes_site_claims`，升级 API、盘点控制器和控制台。完成集群身份核验及父集群盘点后，在账号的站点私有文件中添加 `"storage_reader": "/run/secrets/cloud-manager/storage-reader.json"`。该文件采用独立只读凭据，字段包括 `cloud_identity`、`credential_revision`，以及 `bearer_token` 或 `bearer_token_file`。可配置 `service_account` 核对读取身份。只需对身份锚点命名空间执行 `get`、在站点允许的命名空间对 `persistentvolumeclaims` 执行 `list`，并对 `persistentvolumes` 执行 `get`。收缩命名空间或读取授权时，推进账号凭据代次并同步私有配置，旧代次的快照随即停止展示。 [Kubernetes PVC API](https://kubernetes.io/docs/reference/kubernetes-api/core/persistent-volume-claim-v1/) · [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/)

在所属项目的「盘点计划」选择「Kubernetes 持久卷快照」，地域填站点标识，目标填集群锚点 UID。控制器逐命名空间分页读取，并核对 Bound PVC 指向的 PV 是否以同一命名空间、名称与 UID 回引该声明。每轮最多发布 512 条声明。任一页或绑定校验失败时，保留上次完整快照。列表凭据只驻留于站点。原始标注、节点亲和条件、磁盘路径、存储服务器和驱动句柄均不对外输出。 [Kubernetes 分页一致性](https://kubernetes.io/docs/reference/using-api/api-concepts/#retrieving-large-results-sets-in-chunks)

从项目资产的自建集群行打开「查看存储」，可查看 PVC 的状态、申请容量、已报告容量、访问模式、存储类及关联 PV。PV 摘要包括名称、回收策略及节点绑定标记。正在删除的 PVC 保留删除状态，有效绑定信息只在当前无删除标记的 Bound PVC 上展示。节点绑定标记覆盖 PV 的本地卷、主机路径和节点亲和性。在「机房与本地集群」查看此计划的最近完成时间与失败状态。

项目接口为 `GET /v1/tenants/{tenant}/projects/{project}/assets/kubernetes-clusters/{asset}/claims?account=ACCOUNT&region=SITE`。响应包含 `snapshot`、`observed_at` 和 `claims`。后续页同时传 `offset` 和第一页的 `snapshot`，已换代返回 409，由客户端从第一页重新读取。存储清单限账号所属项目中能读取父集群的成员。共享项目仍可访问获授权的父集群基础清单。

```sh
cloud-manager assets cluster-claims TENANT PROJECT CLUSTER_UID \
  --account ACCOUNT --region SITE --limit 50
```

### 自建 Kubernetes / K3s 服务和后端盘点

应用迁移 `0343_kubernetes_site_services`，升级 API、盘点控制器和控制台。完成集群身份核验及父集群盘点后，在站点私有文件中增加 `"service_reader": "/run/secrets/cloud-manager/services-reader.json"`。读取文件采用独立凭据，包含 `cloud_identity`、`credential_revision` 和 `bearer_token` 或 `bearer_token_file`，也可指定 `service_account` 核对身份。授予该身份对锚点命名空间的 `get`，以及对允许命名空间内核心 `services` 和 `discovery.k8s.io` 的 `endpointslices` 的 `list` 权限。收缩授权时，推进账号凭据代次并更新站点私有文件，使旧快照停止展示。 [Kubernetes 服务](https://kubernetes.io/docs/concepts/services-networking/service/) · [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/)

在账号所属项目的「盘点计划」选择「Kubernetes 服务快照」，地域填站点标识，目标填集群锚点 UID。在集群资产上打开「查看服务」，可核对暴露类型、无集群 IP 的服务、业务端口、NodePort、配置的外部 IP 数、负载均衡入口数和 EndpointSlice 的地址计数。每个命名空间分别分页，Service 和 EndpointSlice 各自核对列表版本。单轮最多接受 512 项 Service、1,024 个 EndpointSlice 和 32,768 个参与汇总的地址记录。单个服务的端口、外部 IP 和入口地址各上限 128 个。超限、翻页、权限或资源范围校验失败时保留上次完整快照。

归属核验同时检查 EndpointSlice 的服务名标签和对应 Service 的名称与 UID。只有确认归属的切片才参与地址统计；标有当前服务名但归属无法确认的切片单独计数。相同地址合并，重复状态不一致时按未就绪或正在终止处理。就绪计数包含 Kubernetes 按就绪解释的缺省值，正在终止的地址单列。服务启用 `publishNotReadyAddresses` 时，界面会提示 Kubernetes 可以发布未就绪地址。ExternalName 记录暴露类型，省略 EndpointSlice 汇总。对外快照保留数量和端口，ClusterIP、后端地址、外部域名、标签和选择器留在站点。 [Kubernetes EndpointSlice API](https://kubernetes.io/docs/reference/kubernetes-api/discovery/endpoint-slice-v1/)

所属项目成员可用 `GET /v1/tenants/{tenant}/projects/{project}/assets/kubernetes-clusters/{asset}/services?account=ACCOUNT&region=SITE` 查询。后续页必须携带首页的 `snapshot` 和返回的 `next_offset`，快照换代时返回 409。可在「机房与本地集群」查看该计划的新鲜度与最近结果。

```sh
cloud-manager assets cluster-services TENANT PROJECT CLUSTER_UID \
  --account ACCOUNT --region SITE --limit 50
```

### 自建 Kubernetes / K3s Ingress 盘点

应用迁移 `0344_kubernetes_site_ingresses`，升级 API、盘点控制器、CLI 和控制台。在已完成父集群盘点的站点配置中增加 `"ingress_reader": "/run/secrets/cloud-manager/ingress-reader.json"`。该读取文件使用独立的 `cloud_identity`、`credential_revision` 和 `bearer_token` 或 `bearer_token_file`，可附加 `service_account` 绑定。读取身份需要锚点命名空间的 `get`，以及允许命名空间中的 `networking.k8s.io` `ingresses`、核心 `services` 和 `discovery.k8s.io` `endpointslices` 的 `list`。在所属项目设置「Kubernetes 入口快照」计划，地域填站点、目标填集群锚点 UID。 [Ingress API](https://kubernetes.io/docs/reference/kubernetes-api/networking/ingress-v1/) · [EndpointSlice API](https://kubernetes.io/docs/reference/kubernetes-api/discovery/endpoint-slice-v1/)

从集群的「查看入口路由」展开配置的主机、路径、匹配方式和默认后端。快照保留入口类、TLS 是否配置及其主机、负载均衡入口地址数，以及同命名空间的 Service 或资源引用。资源引用只展示元数据。TLS Secret 名称、Ingress 标注、实际地址与 ExternalName 域名均留在站点。

在站点私有配置中设置 `"observe_ingress_classes": true`，即可核验入口引用的类。为 `ingress_reader` 的身份增加集群级 `networking.k8s.io` `ingressclasses` 的 `get` 权限。可以用 RBAC `resourceNames` 约束允许读取的具体类。每轮只读取允许命名空间内入口显式引用的类，同一个类只读取一次。启用后，API、CLI 和控制台会区分已核验的类和已缺失的类。已核验的类包含 UID、控制器标识、默认类标记和参数作用域。控制器标识来自类的配置。默认标记适用于新建入口。参数对象、参数名称和参数命名空间留在站点。拒绝访问、限流和响应错配保留上次完整快照。 [IngressClass API](https://kubernetes.io/docs/reference/kubernetes-api/networking/ingress-class-v1/) · [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/)

Service 引用按名称或数值核对 Service 的 TCP 端口，再按当前 Service UID 及解析后的端口名称统计 EndpointSlice。找不到 Service 或 TCP 端口、ExternalName、端点关联未通过核验和未报告就绪地址分别展示。状态来自本轮 API 读取。启用 `publishNotReadyAddresses` 的 Service 会单列提示。单轮接受最多 512 个 Ingress、2,048 条路由、512 个 Service、1,024 个 EndpointSlice 及 32,768 条参与统计的地址和端口关联。每个 Ingress 最多 128 条路由及 128 个 TLS 主机。越界资源、权限错误、超限及同一列表分页不一致时保留上次完整快照。 [Kubernetes Ingress 配置](https://kubernetes.io/docs/concepts/services-networking/ingress/)

项目 API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/kubernetes-clusters/{asset}/ingresses?account=ACCOUNT&region=SITE`。续页应携带首页的快照 ID 与 `next_offset`，快照换代返回 409。可在「机房与本地集群」查看盘点新鲜度。限制命名空间或权限后应推进账号凭据代次并更新读取文件，旧代次的数据会停止展示。

```sh
cloud-manager assets cluster-ingresses TENANT PROJECT CLUSTER_UID \
  --account ACCOUNT --region SITE --limit 50
```

### 自建 Kubernetes / K3s 命名空间配额与限额盘点

应用迁移 `0345_kubernetes_site_namespace_policies`，升级 API、盘点控制器、CLI 和控制台。在完成父集群盘点后，在站点私有配置中设置 `"namespace_policy_reader": "/run/secrets/cloud-manager/namespace-policy-reader.json"`。独立的读取文件填写 `cloud_identity`、`credential_revision` 以及 `bearer_token` 或 `bearer_token_file`，可附加 `service_account` 绑定。对应身份需要锚点命名空间的 `get`，以及白名单内每个命名空间的核心 API `resourcequotas` 和 `limitranges` 的 `list`。在站点所属项目新建「Kubernetes 配额与限额快照」计划，地域填写站点名，目标填写集群锚点 UID。

从集群的「查看配额与限额」分别查看每份 ResourceQuota 的作用范围、配置上限、生效上限和上报用量。平台按 Kubernetes 数量的单位和值比较，保留原单位供核对。配置与生效上限不同或缺失时，显示「上限待同步」。上限已生效但缺少用量时，显示「用量未上报」。配额按对象显示，避免对作用范围可能重叠的对象汇总。LimitRange 按容器、Pod 或持久卷声明列出最小值、最大值、默认限制、默认请求及限制和请求比值。 [ResourceQuota API](https://kubernetes.io/docs/reference/kubernetes-api/core/resource-quota-v1/) · [LimitRange API](https://kubernetes.io/docs/reference/kubernetes-api/core/limit-range-v1/)

两类对象全部读取成功后一起发布，每个 Kubernetes 列表的续页须维持自身的资源版本。一次最多发布 512 个对象、4,096 条资源记录，每组最多 128 条资源记录。越界、权限错误、分页漂移或上游字段无效时，保留上次完整快照。快照省略上游标注等非策略字段。收窄白名单或轮换授权时，推进账号凭据代次并更新私有文件，旧代次快照将停止展示。

项目 API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/kubernetes-clusters/{asset}/namespace-policies?account=ACCOUNT&region=SITE`。续页须带上首页的快照 ID 和 `next_offset`，快照换代返回 409。可在「机房与本地集群」查看该计划的盘点新鲜度。

```sh
cloud-manager assets cluster-namespace-policies TENANT PROJECT CLUSTER_UID \
  --account ACCOUNT --region SITE --limit 50
```

### 自建 Kubernetes / K3s 工作负载策略盘点

应用迁移 `0346_kubernetes_site_workload_policies`，升级 API、盘点控制器、CLI 和控制台。完成父集群盘点后，在站点私有配置中增加 `"workload_policy_reader": "/run/secrets/cloud-manager/workload-policy-reader.json"`。该文件配置独立的 `cloud_identity`、`credential_revision` 及 `bearer_token` 或 `bearer_token_file`，可附加 `service_account` 绑定。

读取身份需要锚点命名空间的 `get`，以及白名单内各命名空间 `autoscaling` API 组的 `horizontalpodautoscalers` 和 `policy` API 组的 `poddisruptionbudgets` 的 `list`。采集使用 `autoscaling/v2` 和 `policy/v1`。在所属项目创建「Kubernetes 工作负载策略快照」计划，地域填站点名，目标填集群锚点 UID。

从集群的「查看工作负载策略」查看 HPA 的伸缩目标、副本上下限和上报的当前及期望副本数。HPA 若缺少对象代次、控制器代次或计数，界面标记「当前版本待确认」，上报计数仍可供参考。伸缩目标来自该策略的配置引用。 [HPA API](https://kubernetes.io/docs/reference/kubernetes-api/autoscaling/horizontal-pod-autoscaler-v2/)

PDB 展示 Pod 匹配范围、可用性阈值和不健康 Pod 驱逐策略。若选择器为 null，范围为零个 Pod。若为空对象，范围为命名空间内全部 Pod。带有标签条件的选择器只暴露匹配类型。只有上报状态的代次与当前对象代次一致且计数完整时，才展示健康数和可中断数。维护时以实时驱逐预检与 Kubernetes 驱逐 API 的结果为准。 [PDB API](https://kubernetes.io/docs/reference/kubernetes-api/policy/pod-disruption-budget-v1/) · [PDB 配置语义](https://kubernetes.io/docs/tasks/run-application/configure-pdb/)

两类对象完整读取后一起发布，每轮最多 512 个对象。权限错误、同一列表分页版本漂移、命名空间不匹配或字段无效时保留上次快照。快照省略标签选择器原文、指标内容、历史驱逐记录和标注。收窄授权或轮换凭据时推进账号凭据代次并更新私有文件，旧代次快照将停止展示。

项目 API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/kubernetes-clusters/{asset}/workload-policies?account=ACCOUNT&region=SITE`。续页使用首页的快照 ID 与 `next_offset`，快照换代返回 409。可在「机房与本地集群」查看计划的新鲜度。

```sh
cloud-manager assets cluster-workload-policies TENANT PROJECT CLUSTER_UID \
  --account ACCOUNT --region SITE --limit 50
```

### 自建 Kubernetes / K3s CSI 卷快照盘点

应用迁移 `0366_kubernetes_site_volume_snapshots`，升级 API、CLI、控制台和普通盘点控制器。目标集群须提供 `snapshot.storage.k8s.io/v1`。在站点私有配置中设置 `"volume_snapshot_reader": "/run/secrets/cloud-manager/volume-snapshot-reader.json"`。独立文件使用 `cloud_identity`、`credential_revision` 和 `bearer_token` 或 `bearer_token_file`，可通过 `service_account` 固定读取身份。 [CSI 卷快照](https://kubernetes.io/docs/concepts/storage/volume-snapshots/)

读取身份需要锚点命名空间的 `get`、白名单命名空间中 `volumesnapshots` 的 `list`、以及受管快照引用的 `volumesnapshotcontents` 的集群级 `get`。已知内容名时可用 `resourceNames` 限制读取范围。动态快照的内容名随对象生成，配置读取策略时须覆盖这些名称。内容按快照的已绑定引用逐条读取。 [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/) · [CSI 快照 API 类型](https://github.com/kubernetes-csi/external-snapshotter/blob/v8.4.0/client/apis/volumesnapshot/v1/types.go)

```sh
cloud-manager cloud-accounts schedule-add TENANT PROJECT ACCOUNT <<'JSON'
{"kind":"kubernetes-volume-snapshots","region":"SITE","target_id":"CLUSTER_UID","enabled":true,"interval_seconds":600}
JSON

cloud-manager assets cluster-volume-snapshots TENANT PROJECT CLUSTER_UID --account ACCOUNT --region SITE
```

项目 API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/kubernetes-clusters/{asset}/volume-snapshots?account=ACCOUNT&region=SITE`。账号归属项目可在集群资产行打开「查看 CSI 卷快照」。计划新鲜度见「机房与本地集群」。每次最多采集 512 个对象，分页绑定观测代次。卷快照列表不可用、权限拒绝、分页不一致或限流时保留上一份有效盘点，凭据代次切换会隐藏旧观测。回退控制器前先停用并排空该计划。

视图包含源 PVC、快照类、报告的最小恢复容量，以及已核验内容的名称、驱动和删除策略。容量以文本传输，兼容 Kubernetes 返回的数量字符串与整数字节数。内容回链须匹配快照的命名空间、名称与 UID。内容缺失或回链不符时标记为绑定未核验。双方均报告 `readyToUse`、内容已绑定且快照无删除或报错状态时，显示「已报告可用」。动态快照同时需要内容状态报告有效快照句柄。原始句柄与错误详情仅由适配器解析。可用状态反映 API 声明，恢复出的数据完整性由存储后端验收。 [卷快照绑定规则](https://kubernetes.io/docs/concepts/storage/volume-snapshots/#binding) · [真实 CRD 验收步骤](../acceptance/kubernetes.md#在临时集群验证-csi-卷快照)

### 自建 Kubernetes / K3s 存储类盘点

应用迁移 `0365_kubernetes_site_storage_classes`，升级 API、CLI、控制台和普通盘点控制器。完成父集群盘点后，在站点私有配置中设置 `"storage_class_reader": "/run/secrets/cloud-manager/storage-class-reader.json"`。读取配置包含 `cloud_identity`、`credential_revision` 与 `bearer_token` 或 `bearer_token_file`，并可通过 `service_account` 固定读取身份。专用身份需要锚点命名空间的 `get`，以及 `storage.k8s.io` API 组的 `storageclasses` 集群级 `list`。StorageClass 属于整个集群，命名空间白名单仍用于 PVC 等命名空间资源。 [StorageClass API](https://kubernetes.io/docs/reference/kubernetes-api/storage/storage-class-v1/) · [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/)

```sh
cloud-manager cloud-accounts schedule-add TENANT PROJECT ACCOUNT <<'JSON'
{"kind":"kubernetes-storage-classes","region":"SITE","target_id":"CLUSTER_UID","enabled":true,"interval_seconds":600}
JSON

cloud-manager assets cluster-storage-classes TENANT PROJECT CLUSTER_UID --account ACCOUNT --region SITE
```

项目 API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/kubernetes-clusters/{asset}/storage-classes?account=ACCOUNT&region=SITE`。控制台在集群资产行提供「查看存储类」，并在「机房与本地集群」展示该计划的新鲜度。读取限定在账号归属项目。分页以快照标识续读，刷新后旧页游标返回 409。权限拒绝或读取中途失败会保留上一份有效快照。凭据代次切换时，旧代次停止发布，已有旧快照停止展示。回退控制器前先停用并排空该计划。

快照包含制备器、默认类标记、回收策略、绑定模式、是否允许扩容及是否配置拓扑约束。省略的回收策略和绑定模式采用 Kubernetes 的 `Delete` 和 `Immediate`，显式空回收策略显示为 `unspecified`。集群可同时标记多个默认类，控制台逐项展示其声明。拓扑约束只保留存在标记，制备参数、挂载选项和拓扑值留在适配器内。回收策略与扩容标记描述存储类配置，已有 PV 的实际回收策略仍可通过 PVC 快照核对。 [Kubernetes 存储类](https://kubernetes.io/docs/concepts/storage/storage-classes/) · [默认类判定](https://github.com/kubernetes/kubernetes/blob/v1.34.11/pkg/volume/util/storageclass.go)

### 自建 Kubernetes / K3s 网络策略盘点

应用迁移 `0363_kubernetes_site_network_policies`，先升级 API、CLI、控制台和所有普通盘点控制器，再启用计划。完成父集群盘点后，在站点私有配置中设置 `"network_policy_reader": "/run/secrets/cloud-manager/network-policy-reader.json"`。该文件使用独立的 `cloud_identity`、`credential_revision` 和 `bearer_token` 或 `bearer_token_file`，可绑定 ServiceAccount 名称与 UID。读取身份需要锚点命名空间的 `get`，以及白名单内各命名空间 `networking.k8s.io` API 组的 `networkpolicies` 列表读取。 [NetworkPolicy API](https://kubernetes.io/docs/reference/kubernetes-api/networking/network-policy-v1/)

在站点所属项目创建「Kubernetes 网络策略快照」计划，地域填站点名，目标填集群锚点 UID。在集群资产上选择「查看网络策略」。每项显示被策略选中的 Pod 范围、入站和出站。方向缺失表示该策略未声明此方向，方向存在且规则为空表示该策略在此方向无放行规则。方向上存在空规则时，分别显示对端不限和端口不限。规则摘要显示协议、端口名称或区间、命名空间和 Pod 的选择类型，以及 IP 网段的地址族和排除项数量。选择器和具体网段留在站点。实际通信由所有适用策略与集群网络插件共同决定。 [Kubernetes 网络策略语义](https://kubernetes.io/docs/concepts/services-networking/network-policies/)

单轮最多采集 512 个策略、2,048 条规则和 16,384 条端口及对端记录。 单次快照最多保存 1 MiB 投影。列表分页保持同一资源版本，锚点身份在采集前后复核。越界、权限错误、无效记录或分页漂移均保留上次完整快照。账户凭据换代后，读入口停止展示旧快照。共享账号的其他项目没有该快照的读权限。

项目 API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/kubernetes-clusters/{asset}/network-policies?account=ACCOUNT&region=SITE`。续页使用首页的快照 ID 和 `next_offset`，快照换代返回 409。可在「机房与本地集群」查看盘点新鲜度。回退前停用网络策略计划，待本轮结束后再回退控制器。

```sh
cloud-manager assets cluster-network-policies TENANT PROJECT CLUSTER_UID \
  --account ACCOUNT --region SITE --limit 50
```

### 为自建集群启用审批写入

执行 `cloud-manager migrate` 应用 `0314_kubernetes_site_rollout`，升级 API 和 Worker。账号默认只读。项目管理员须在「操作放量策略」按已核验站点逐项加入 `scale-workload` 或 `restart-workload`，并开启账号写入。未配置策略或规则为空时，提交会被拒绝。开启写入会推进凭据版本，按新版本更新私有配置并刷新集群和工作负载快照。

```json
{"rules":[{"region":"dev-local","action":"scale-workload"},{"region":"dev-local","action":"restart-workload"}]}
```

将账号凭据引用映射到 `CLOUD_MANAGER_WORKER_PROFILES` 中的站点私有文件。在站点文件里用 `scale_writer` 和 `restart_writer` 指向对应的独立私有配置，文件路径为绝对路径。写配置沿用下文[扩缩容](#调整工作负载副本)和[滚动重启](#deployment-与-statefulset-滚动重启)的权限要求，其中 `cloud_identity` 填 `kubernetes-site:<锚点 UID>:<站点>`。读写身份须绑定同一 HTTPS 端点、CA、锚点及凭据版本。写凭据的命名空间须在只读白名单内。扩缩容额外填写 `max_replicas`，并可按既有保护规则选择是否允许缩至零。

操作中心复用现有申请、独立审批和回执流程。任务按工作负载 UID 及 Kubernetes 对象版本进行条件写入。扩缩容请求在 HPA 管理同一对象时会被拦截。滚动重启须确认新的实例已就绪，写响应丢失时通过只读身份继续核对结果。放量版本在申请时锁定，修改策略或清空白名单会拦截旧申请的首次派发。已发出的操作继续按现有流程对账。 [Kubernetes HPA](https://kubernetes.io/docs/concepts/workloads/autoscaling/horizontal-pod-autoscale/) · [Deployment 更新和回滚](https://kubernetes.io/docs/concepts/workloads/controllers/deployment/)

自建站点的工作负载读取身份需要对非资源路径 `/version` 执行 `get`。新申请扩缩容或重启前须完成集群版本盘点。已有受理版本的扩缩容和重启会在发送前比较实时完整 `gitVersion`，包括 K3s 后缀。版本不符或无法读取时，操作以未写入失败结案。完成集群核验后，Worker 在出站前再次核对当前租约、审批、放量、账号凭据和恢复冻结。集群升级后，刷新集群及工作负载盘点，再用新的幂等键提交和审批。早期未记录受理版本的申请仍核对对象前置条件和平台授权。

## Kubernetes 集群盘点

执行 `cloud-manager migrate` 后，使用已核验的云账号按地域扫描 `kubernetes-cluster`。定时计划使用同一资源类型和地域。

```bash
cloud-manager scan-tencent tenant-id account-id ap-guangzhou kubernetes-cluster
cloud-manager scan-alibaba tenant-id account-id cn-beijing kubernetes-cluster
cloud-manager scan-huawei tenant-id account-id cn-north-4 kubernetes-cluster
```

| 厂商 | 读取范围与权限 |
|---|---|
| 腾讯云 TKE | 托管与独立集群，使用 TC3 签名调用区域 `DescribeClusters`，授权 `tke:DescribeClusters`。[API](https://cloud.tencent.com/document/product/457/31862) |
| 阿里云 ACK | 使用 ACS3 签名调用地域接入点的 `GET /api/v1/clusters`，通过地域和可选集群 ID 过滤，授权 `cs:GetClusters`。[API](https://www.alibabacloud.com/help/zh/ack/ack-managed-and-ack-dedicated/developer-reference/api-cs-2015-12-15-describeclustersv1) · [签名](https://www.alibabacloud.com/help/en/sdk/product-overview/v3-request-structure-and-signature) |
| 华为云 CCE | 通过已核验的 IAM 项目令牌读取单个项目的 CCE v3 集群列表，授权 `cce:cluster:list`。单次响应最多接收 1000 个集群。[API](https://support.huaweicloud.com/api-cce/cce_02_0239.html) |

控制台提供“Kubernetes 集群”筛选，展示厂商产品、集群类型、已知版本和厂商报告的节点数。项目资产、差异、拓扑与导出支持 `kind=kubernetes-cluster`，响应以 `kubernetes_cluster` 返回集群字段。节点数采用各厂商定义，缺省表示未知。项目可见的已纳管 VPC 会出现在拓扑中。CSV 追加 `product`、`cluster_type`、`kubernetes_version` 和 `node_count`。该能力只读取云管理面元数据，库存不保存 API Server 地址、认证配置或任意注解。

TKE 和 ACK 支持分页检查点，CCE 项目列表作为一个完整页提交。追加集群 ID 可复核待确认缺失的资产。TKE、ACK 按 ID 过滤，CCE 重新读取同一 IAM 项目的完整列表后核对 ID。确认服务身份具备整个盘点作用域的读取权限后，可在私有厂商配置中设置 `"kubernetes_list_scope_wide": true`，允许经确认缺失时移除本地库存。权限错误、404、无效响应及未声明完整可见性的缺失结果均保留待确认状态。

```bash
cloud-manager scan-tencent tenant-id account-id ap-guangzhou kubernetes-cluster cls-example
```

### 节点池快照

先执行迁移并盘点父集群，再按账号、地域和集群 ID 刷新。命令读取厂商管理面数据并原子发布这次刷新取得的全部节点池，失败时保留最近的完整快照。

```bash
cloud-manager refresh-tencent-cluster-node-pools tenant-id account-id ap-guangzhou cls-example
cloud-manager refresh-alibaba-cluster-node-pools tenant-id account-id cn-beijing c-example
cloud-manager refresh-huawei-cluster-node-pools tenant-id account-id cn-north-4 cluster-uuid
```

| 厂商 | 读取 API 与权限 |
|---|---|
| 腾讯云 TKE | 2022-05-01 `DescribeNodePools`，需要 `tke:DescribeNodePools`。按页核对集群 ID、总量和节点池唯一性。[API](https://cloud.tencent.com/document/api/457/103205) |
| 阿里云 ACK | `GET /clusters/{ClusterId}/nodepools`，需要 `cs:DescribeClusterNodePools`。使用父集群地域的 ACS3 接入点。[API](https://www.alibabacloud.com/help/zh/ack/ack-managed-and-ack-dedicated/developer-reference/api-cs-2015-12-15-describeclusternodepools) |
| 华为云 CCE | v3 `ListNodePools`，需要 `cce:nodepool:list`。同一 IAM 项目内读取父集群的节点池，并请求包含默认节点池。[API](https://support.huaweicloud.com/api-cce/cce_02_0269.html) |

定时刷新复用 `controller` 进程和 `CLOUD_MANAGER_CONTROLLER_PROFILES`。在「云账号管理 → 盘点计划」登记节点池快照，也可用 CLI 登记。父集群需要在同一个账号和地域完成盘点并对当前项目可见。节点池计划可以与父集群的 `kubernetes-cluster` 盘点计划并存。

```sh
cloud-manager cloud-accounts schedule-add tenant-id project-id account-id <<'JSON'
{"kind":"kubernetes-node-pools","region":"ap-guangzhou","target_id":"cls-example","interval_seconds":600,"enabled":true}
JSON
```

计划按成功间隔重复执行，失败使用现有退避和厂商 `Retry-After`。节点池快照与本次计划结果在同一事务提交。计划停用、租约被接管、账号凭据轮换或父集群观测已变化时，旧执行者无法发布快照。控制器停机让出计划后，其他副本可以接续。

项目 API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/kubernetes-clusters/{asset}/node-pools?account=…&region=…`。第一页返回 `snapshot`、`observed_at` 和可选的 `next_offset`。续页使用同一 `snapshot` 和 `offset`。快照已替换时返回 409，调用方从第一页重读。父集群不可见、凭据已轮换或暂未刷新时返回 404。控制台在父集群行提供“查看节点池”。

现场可用 `cloud-manager governance verify-cluster-node-pools TENANT PROJECT < node-pool-scope.json` 比对完整节点池快照。命令逐页检查部署提交，并核对节点数、自动伸缩设置和节点池标识，报告只记录作用域、摘要、条数和结论。清单格式见[目标环境 Kubernetes 节点池验收](../acceptance/kubernetes.md#目标环境-kubernetes-节点池验收)。

只公开节点池 ID、名称、已知类型和状态、节点数和自动伸缩配置。数值采用各厂商定义，已知零与未知值分别显示。用户脚本、认证配置、标签和任意注解不进入快照。单个集群最多接收 1000 个节点池。

## Kubernetes 工作负载

腾讯云 TKE、阿里云 ACK 和华为云 CCE 共用 Kubernetes API 采集工作负载。先运行 `migrate` 应用 `0086_cluster_workloads` 和 `0087_cluster_workload_schedules`，完成云账号核验和父集群盘点，再为需要采集的集群增加只读凭据。

在对应的已有云账号私有配置中添加 `kubernetes_workloads`，以 `地域/集群 ID` 显式绑定工作负载凭据文件。例如在腾讯云配置中添加以下字段。

```json
{
  "kubernetes_workloads": {
    "ap-guangzhou/cls-example": "/etc/cloud-manager/credentials/tke-cls-example.json"
  }
}
```

工作负载凭据文件使用绝对路径，只有文件所有者可读。字段如下。

| 字段 | 用途 |
| --- | --- |
| `cloud_identity`、`credential_revision` | 核验后的云账号远端身份、当前凭据版本，须与父集群库存对应 |
| `endpoint` | 从控制器所在网络可达的 Kubernetes HTTPS API 源，例如 `https://k8s.example.internal:6443` |
| `ca_pem`、`bearer_token` | 校验 API Server 的 CA 和仅供采集的 Bearer 凭据 |
| `identity_namespace`、`identity_uid` | 通过受信渠道核对的锚点命名空间名称和 UID，采集前后均确认身份 |
| `namespaces` | 允许采集的命名空间名称，最多 32 个 |

采集角色需要对锚点命名空间的 `namespaces` 单资源 `get`，ClusterRole 可用 `resourceNames` 限定名字。每个允许采集的命名空间授权 `apps` 组中 `deployments`、`statefulsets`、`daemonsets` 的 `list`，以及 `batch` 组中 `jobs`、`cronjobs` 的 `list`。控制器直连配置的 HTTPS 端点，验证 CA 和主机名，拒绝重定向。注册新的采集范围或替换集群身份时，先轮换平台云账号凭据版本并重新盘点父集群，再启用新配置。

```sh
cloud-manager refresh-tencent-cluster-workloads tenant-id account-id ap-guangzhou cls-example
cloud-manager refresh-alibaba-cluster-workloads tenant-id account-id cn-beijing c-example
cloud-manager refresh-huawei-cluster-workloads tenant-id account-id cn-north-4 cluster-uuid
```

定时采集由 `controller` 执行。在滚动升级中先部署支持工作负载的新控制器，再启用 `kind=kubernetes-workloads`、`target_id=集群 ID` 的计划。它和父集群盘点及节点池计划各自独立。

```sh
cloud-manager cloud-accounts schedule-add tenant-id project-id account-id <<'JSON'
{"kind":"kubernetes-workloads","region":"ap-guangzhou","target_id":"cls-example","interval_seconds":600,"enabled":true}
JSON
```

一次刷新最多采集 5000 条工作负载。同一命名空间与类型的列表逐页核对 `resourceVersion`，所有列表成功且身份复核通过后，在同一事务发布快照与计划成功状态。跨资源类型和命名空间的列表各有独立观测时点。采集失败、权限不足、游标失效或旧租约尝试提交时保留上一份完整快照。游标失效后下一轮从第一页开始。[Kubernetes 分页语义](https://kubernetes.io/docs/reference/using-api/api-concepts/#retrieving-large-results-sets-in-chunks)

项目接口为 `GET /v1/tenants/{tenant}/projects/{project}/assets/kubernetes-clusters/{asset}/workloads?account=…&region=…`。返回 `workloads`、`observed_at`、`snapshot` 和分页信息。续页携带同一个 `snapshot`，遇到 409 从第一页读取。父集群不可见、凭据代次过期或尚无完整快照时返回 404。控制台在集群资产行提供“查看工作负载”。

Deployment 的可选 `rollout_state` 字段发布当前控制器代次可确认的状态，包括 `deadline_exceeded`、`complete` 和 `scaled_to_zero`。控制台在工作负载列表展示这些状态。自建 Kubernetes / K3s 的工作负载订阅可据此生成项目告警。 [项目告警](../operations/project-operations.md#项目告警)

Job 的可选 `job` 对象展示终态、终态时间、受控失败代码及控制器引用中的 CronJob 名称和 UID。可识别的失败原因包括重试上限、任务时限和 Pod 失败策略。控制台在工作负载列表展示状态及所属 CronJob。 [Job API](https://kubernetes.io/docs/reference/kubernetes-api/batch/job-v1/)

CronJob 的可选 `cron_job` 对象展示调度表达式、时区、并发策略、启动期限、最近调度和最近成功时间。启动期限以十进制秒数字符串保留完整精度。最近两项时间取自 Kubernetes 控制器状态。Kubernetes 1.32 起为调度创建的 Job 添加原定调度时间注解，采集时将其投影为 `job.scheduled_at`。 [Kubernetes CronJob](https://kubernetes.io/docs/concepts/workloads/controllers/cron-jobs/#job-creation)

有最近调度时间时，`cron_job.latest_run` 只关联同一命名空间、同一控制器 UID 和名字、且原定调度时间恰好相同的 Job。唯一匹配时返回 Job UID 和 `observed`、`complete` 或 `failed` 状态。Job 尚未采集、历史被清理或没有调度注解时显示 `unobserved`，匹配多个 Job 时显示 `ambiguous`。控制台在“调度计划”列展开这些信息。

```sh
cloud-manager assets cluster-workloads tenant-id project-id cls-example \
  --account account-id --region ap-guangzhou --limit 50
```

续页同时传入 `--snapshot` 和 `--offset`。旧订阅首次发布调度字段时，Job 和 CronJob 集合在原 `resourceVersion` 仍可用的情况下，从该版本回填并续订，保留仍可读取的短生命周期 Job 事件。原版本过期时按已有规则重列举该集合。其他集合继续使用各自的检查点。

目标环境可用 `cloud-manager governance verify-cluster-workloads TENANT PROJECT < workload-scope.json` 核对项目可见的完整快照。命令逐页固定同一个快照，与批准清单中的工作负载身份逐项匹配，并输出清单摘要及核验结果。清单可固定 API 构建提交，并验证指定时刻之后提交的订阅轮次仍对应同一快照。现场用例和归档字段见[目标环境 Kubernetes 工作负载验收](../acceptance/kubernetes.md#目标环境-kubernetes-工作负载验收)。

快照公开工作负载 UID、名称、命名空间、类型、已知计数或暂停状态，以及上文列明的状态与调度字段。采集凭据、Pod 模板、环境变量、日志、容器镜像、原始标签及注解不入库。

### 持续订阅

执行 `migrate` 应用 `0088_cluster_workload_checkpoints`、`0089_cluster_workload_watch_schedules`、`0225_workload_watch_account_dispatch` 和 `0226_workload_watch_account_due`。将普通控制器更新到支持订阅计划的版本，再启用下列计划。已有订阅副本全部升级后，跨副本的云账号并发上限生效。订阅复用云账号私有配置和命名空间白名单，每个白名单命名空间还需对上述五类资源授予 `watch`。使用与控制器相同的 `CLOUD_MANAGER_CONTROLLER_PROFILES` 启动独立进程。

```sh
cloud-manager workload-controller
```

```sh
cloud-manager cloud-accounts schedule-add tenant-id project-id account-id <<'JSON'
{"kind":"kubernetes-workload-watch","region":"ap-guangzhou","target_id":"cls-example","interval_seconds":60,"enabled":true}
JSON
```

每个订阅控制器并行处理最多 4 个集群，每个集群最多保持 8 个集合连接。每个租户下的单个云账号在所有地域和订阅副本中最多持有 2 份有效租约。到期队首受阻时，控制器在仍有容量的账号中按索引找到最早可锁定的计划，再按到期时间选取全局候选。同账号较早计划的行锁不会阻挡有空闲租约的后续集群。有效租约结束或过期后，同账号的其他计划可继续领取。普通盘点和实例闲置分析各用独立的领取规则。

为 `workload-controller` 设置 `CLOUD_MANAGER_CONTROLLER_DISPATCH_LOG=1`，可采集订阅领取、成功发布及失败轮次事件。用 `cloud-manager governance inventory-dispatch-stats --workload-watch` 离线统计订阅等待时间。可用 `--schedule-id` 限定单个集群的订阅计划，并用 `--min-successful-rounds` 检查同一窗口内成功完成的轮次数。 [订阅排队验收](../acceptance/kubernetes.md#目标环境-kubernetes-订阅排队验收)

`cloud-manager governance verify-cluster-watch-isolation TENANT PROJECT --dispatch-log controller.ndjson < watch-isolation.json` 联合核验同云账号下的两个集群。只读状态 API 提供计划归属和厂商。CLI 核对健康集群在故障窗口内的观测、受影响集群在期限内提交的工作负载身份摘要，以及当前工作负载快照。 [订阅隔离联合验收](../acceptance/kubernetes.md#目标环境-kubernetes-订阅隔离联合验收)

每次订阅请求向 API Server 请求 5 秒窗口，单轮上限为 3 分钟，租约为 4 分钟。成功后间隔 1 秒继续领取，`interval_seconds` 参与现有新鲜度告警阈值。失联、限流和连续失败使用各自计划的退避。

首次订阅逐集合读取完整列表，然后从各自的 `resourceVersion` 续订。支持 `ADDED`、`MODIFIED`、`DELETED` 和 `BOOKMARK`。未压缩的 HTTP 流截断或重置时，以最后一条完整且已校验的事件为界处理。首条事件前重置会保留旧检查点，并按失败退避。gzip 响应即使达到单轮事件上限，也会在读取额度内核对压缩流尾部。压缩流截断、校验失败、无效事件或超出读取额度时丢弃本轮结果。遇到 HTTP 410、流内过期或流内 `500 InternalError` 时，丢弃该集合本轮增量，重读一次该集合并从新版本订阅。etcd 压缩边界可能产生流内 `InternalError`，普通 HTTP 500 则按计划退避。各集合及身份复核均通过后才提交。[Kubernetes 订阅语义](https://kubernetes.io/docs/reference/using-api/api-concepts/#efficient-detection-of-changes)

订阅检查点、公开快照和计划完成状态在同一事务中写入。提交时核对父集群、凭据版本和读取时的快照基线，并在锁定计划后和提交前用数据库时钟复查租约。等待计划锁或工作负载锁期间到期时，整批回滚，接管控制器从最后提交的书签继续订阅。只有书签或游标变化时，保留公开快照标识和内容的 `observed_at`，避免在翻页中途无故换代。手动全量刷新会生成新快照，下一轮订阅重新建立检查点。

持续订阅按端点、信任根、集群锚点、命名空间白名单及采集凭据指纹绑定检查点。升级后的首次订阅和 Bearer Token 更新后的首次订阅会逐集合重新获取完整列表，再正式续订。新令牌的 List 授权不足时，该轮失败并保留上一份完整快照。撤销旧授权或变更采集范围时，推进平台云账号凭据版本可立即隐藏旧快照，并屏蔽旧执行者发布。数据库保存绑定摘要，令牌留在私有配置或令牌文件中。

在工作负载抽屉可查看并手动刷新订阅状态。API 为 `GET /v1/tenants/{tenant}/projects/{project}/assets/kubernetes-clusters/{asset}/workloads/status?account=…&region=…`，CLI 复用同一只读接口。

```sh
cloud-manager assets cluster-workload-status tenant-id project-id cls-example \
  --account account-id --region ap-guangzhou
```

状态按数据库时间计算。`not_configured` 表示未登记订阅，`paused` 表示已停用，`pending` 表示等待当前快照关联的首次成功订阅，`observing` 表示有已提交且仍在新鲜度窗口内的观测。最近一轮失败或限流时返回 `retrying`，最近已提交轮次超过新鲜度窗口时返回 `stale`。窗口取订阅计划间隔的三倍与 900 秒的较大值。重新启用计划后，沿用仍可读的快照内容，状态先进入 `pending`。轮次时间和最新结果只使用本次启用后的记录。没有当前凭据代次下的快照时省略 `snapshot`，有效的空快照返回 `total: 0`。项目不可见的集群返回 404。

`observed_at` 是快照内容的观测时刻。`watch_round_started_at` 是当前快照关联的最新已提交订阅轮次的起点。仅推进书签时，后者更新，内容的观测时刻和快照标识保持原值。报告包含计划最近结果和失败次数。暂停或退避时，仍可读取当前凭据代次下的完整快照。

### 调整工作负载副本

应用 `0090_workload_change_reservations` 至 `0092_workload_scale_outbox` 并升级 Worker 后，写入已启用的云账号可以为 Deployment 或 StatefulSet 申请调整期望副本数。申请需要独立审批。同一父集群的活动申请占用变更名额，并阻止归属转移。

在 Worker 使用的云账号配置中添加 `kubernetes_workload_writers`。键与只读配置相同，值指向另一份私有凭据文件。写入文件沿用只读文件的字段，并增加 `max_replicas`，范围为 1 至 100。两份文件使用相同的端点、CA、集群锚点与云账号凭据版本，写入凭据采用独立 Token，命名空间为读取白名单的子集。两个身份均需要锚点命名空间的 `get`。目标命名空间中，只读身份需要 `deployments/scale` 和 `statefulsets/scale` 的 `get`，写入身份需要 `update`。可用 `resourceNames` 限定工作负载名称。缺少写入配置或只读身份无法查询 `/scale` 时，已获批的申请在发送前失败。 [Kubernetes 子资源授权](https://kubernetes.io/docs/reference/access-authn-authz/rbac/)

升级前给只读身份补齐 `/scale` 的 `get`，再升级所有 Worker 并恢复新申请。旧 Worker 与回退版本仍需写入身份的 `/scale` 读权限。确认无需回退后可收回该权限。

写入身份还需在同一目标命名空间具备 HPA 列表权限。将以下规则加入该命名空间的 Role。

```yaml
- apiGroups: ["autoscaling"]
  resources: ["horizontalpodautoscalers"]
  verbs: ["list"]
```

```json
{
  "kubernetes_workload_writers": {
    "ap-guangzhou/cls-example": "/etc/cloud-manager/credentials/tke-cls-example-writer.json"
  }
}
```

项目接口为 `POST /v1/tenants/{tenant}/projects/{project}/kubernetes-workloads/scale`。请求使用 `Idempotency-Key` 和包含当前父集群归属版本的 `If-Match`。正文填写快照中的工作负载 UID、命名空间、类型与名称，以及目标副本数。

```json
{
  "account": "account-id",
  "region": "ap-guangzhou",
  "asset_id": "cls-example",
  "snapshot": "00000000-0000-4000-8000-000000000001",
  "uid": "workload-uid",
  "namespace": "checkout",
  "kind": "Deployment",
  "name": "payments",
  "replicas": 4
}
```

```sh
cloud-manager operations scale-workload tenant-id project-id --idempotency-key scale-payments-1 --if-match 2 < scale.json
```

也可以从控制台的工作负载详情提交。Worker 先用只读身份核对 UID、当前期望副本数和 `resourceVersion`，再完成写入身份的集群锚点与派发前检查，最后以写入身份发送带 UID 与 `resourceVersion` 的 `PUT /scale`。冲突返回失败，回执丢失进入只读观测。派发后的观测只读取 `kubernetes_workloads` 绑定，即使移除写入配置或撤销写入 Token 也可继续。观察到同一 UID 的期望副本数达到目标后，同一事务更新库存、结束操作并生成终态事件。若出现其他期望值或目标重建，交由独立审批人核实证据后重启只读观测。前置条件、审批和只读恢复均通过现有操作接口完成。 [Kubernetes Scale 前置条件](https://kubernetes.io/docs/reference/generated/kubectl/kubectl-commands.html#scale)

#### 缩至零副本及恢复运行

先应用 `0265_workload_scale_zero`，完成 API 和 Worker 滚动升级。需要临时停运工作负载时，在对应的私有 Worker 写入配置中设置 `"allow_scale_to_zero": true`，再提交显式的 `"replicas": 0` 并独立审批。目标副本数可填写 0 至 100。空值、缺省和与当前相同的值都无效。已有配置默认拒绝缩至零，操作显示 `workload_scale_zero_disabled`。恢复运行时，用最新快照提交正副本数。

Kubernetes 的 `autoscaling/v1 Scale` 在期望副本数为零时可以返回 `"spec": {}`。Worker 将合法的空 `spec` 作为零副本读回，并继续核对目标 UID 和资源版本。公有云及自建集群的写请求仍显式发送副本数。 [ScaleSpec 定义](https://github.com/kubernetes/api/blob/v0.34.2/autoscaling/v1/types.go#L121-L129)

StatefulSet 缩至零还需要对该目标的 `statefulsets` 资源授予 `get`。Worker 对比父对象与 `/scale` 的 UID 和资源版本，仅允许 `whenScaled: Retain` 或 Kubernetes 默认的保留策略。遇到删除卷声明的缩容策略时，显示 `workload_scale_volume_retention_unsafe`。扩缩容仍受同一 HPA 检查和写入前置条件约束。派发后即使关闭缩至零配置，已受理的写入仍可只读对账。 [Deployment 缩至零](https://kubernetes.io/docs/tasks/run-application/scale-deployment/#scaling-to-zero) · [StatefulSet 卷声明保留](https://kubernetes.io/docs/concepts/workloads/controllers/statefulset/#persistentvolumeclaim-retention)

Worker 在登记派发前读取目标命名空间的 `autoscaling/v1` HPA 列表。分页必须来自同一资源版本，持续令牌失效时下一次尝试从第一页核对。若发现 `scaleTargetRef` 指向目标，操作以 `workload_scale_managed_by_hpa` 失败。权限不足或未取得完整、可验证的列表时也不会派发。已派发操作的只读续查继续使用 `/scale`。滚动部署期间停用手动伸缩，完成写入角色授权和 Worker 升级后再恢复。 [Kubernetes 手动伸缩和 HPA](https://kubernetes.io/docs/tasks/run-application/scale-deployment/) · [分页一致性](https://kubernetes.io/docs/reference/using-api/api-concepts/#retrieving-large-results-sets-in-chunks)

成功表示观测到期望副本数已调整。Pod 就绪度继续由采集更新。HPA 列表与 `/scale` 是 Kubernetes 的独立请求。检查结束后登记的 HPA 或 GitOps 控制器仍可能改变副本数，其变更会作为新的观测进入库存。

#### 核对 Pod 停运与恢复

在终态 `succeeded` 后、对同一工作负载发起下一次变更前，用对应操作 ID 执行只读验收。缩至零和恢复各采集一份报告。

```sh
cloud-manager verify-workload-convergence tenant-id project-id operation-id > workload-convergence.json
```

命令读取主库和 `CLOUD_MANAGER_WORKER_PROFILES`，由项目管理员使用 `CLOUD_MANAGER_API_TOKEN` 执行。连接只需绑定当前账号、地域、集群和凭据代次的 `kubernetes_workloads` 配置。该角色在目标命名空间需要 `get` 对应的 `deployments` 或 `statefulsets`、`list` `pods`，Deployment 还需要 `list` `replicasets`。继续使用既有的集群标识命名空间权限。分页在目标命名空间内执行，报告只包含授权范围、目标、计数和时间。 [Kubernetes API 分页](https://kubernetes.io/docs/reference/using-api/api-concepts/#retrieving-large-results-sets-in-chunks)

命令在列举 Pod 前后核对工作负载的 UID、资源版本、控制器观测代次及副本状态，按控制者 UID 归属 Pod。Deployment 通过 ReplicaSet 追溯，StatefulSet 直接关联。报告版本 2 要求控制器的总副本、已更新副本和可用副本数均达到目标值。缩至零还要求所属 Pod 全部消失。恢复时要求目标数量的 Pod 均为 `Running` 且 `Ready`，任何仍在终止的 Pod 都会阻止通过。StatefulSet 恢复还要求当前版本与更新版本一致，且所有现存 Pod 都属于该版本。遇到旧版本仍在服务、控制器未收敛、分页过期、归属不明、目标变动或权限不足，命令返回非零。状态稳定后可重新采集。 [Deployment 状态](https://kubernetes.io/docs/reference/kubernetes-api/apps/deployment-v1/#DeploymentStatus) · [StatefulSet 状态](https://kubernetes.io/docs/reference/kubernetes-api/apps/stateful-set-v1/#StatefulSetStatus) · [ReplicaSet 所有权](https://kubernetes.io/docs/concepts/workloads/controllers/replicaset/#how-a-replicaset-works)

对自建 Kubernetes/K3s，命令使用工作负载只读身份在采集前后读取 `/version`。两次完整 `gitVersion` 均须匹配操作受理时的版本。通过版本校验的报告记录 `kubernetes_git_version`。读取失败或版本漂移时，命令退出并省略副本观测。集群已升级时，先刷新盘点，再按新版本重新安排验收用例。

报告记录 Kubernetes API 可见的控制器和所属 Pod 状态。应用流量恢复、节点上的进程退出和应急回退结果通过现场探针与节点证据独立归档。 [签名发布门禁](../acceptance/release.md#将-pod-停运及恢复纳入签名验收)

### 扩缩容前核对 Worker 权限

在持有候选 Worker 私有配置的受控环境执行。配置 `CLOUD_MANAGER_WORKER_PROFILES`、主库连接和具有目标项目管理员权限的 `CLOUD_MANAGER_API_TOKEN`。输入沿用扩缩容请求正文，并增加整数 `ownership_revision`，取当前项目资产版本。账号可以保持只读。切换读写模式会推进凭据代次。切换后更新集群读写配置，重新盘点和采集快照，再运行预检。

```sh
cloud-manager preflight-workload-scale TENANT PROJECT < scale-preflight.json > scale-preflight-report.json
```

命令用当前主库校验项目归属、工作负载快照和账号凭据代次，然后用 Worker 实际配置的身份核对集群锚点、目标 UID、当前副本数、上限及 HPA。最后向 Kubernetes 提交 `SelfSubjectAccessReview`，审查是否允许更新指定命名空间、名称和资源类型的 `scale` 子资源。集群必须允许该身份发起自查。命令仅读取工作负载和 HPA，并进行授权查询。 [Kubernetes SelfSubjectAccessReview](https://kubernetes.io/docs/reference/kubernetes-api/definitions/self-subject-access-review-v1-authorization/)

报告用 `live_target` 和 `update_authorization` 区分失败位置。权限拒绝、响应错配和求值异常返回非零退出码。核验前后发现项目权限、归属、快照、集群盘点或凭据代次变化时，拒绝输出当次报告。成功报告包含绑定代次、检查时间及已盘点的 Kubernetes 版本和观测时间。实际提交仍需独立审批，并由 Worker 重新核对派发条件。 [签名发布验收](../acceptance/release.md#将扩缩容权限预检纳入签名验收)

自建 Kubernetes/K3s 的预检会在权限自查前后读取 `/version`。两次结果都必须与盘点的完整 `gitVersion` 一致，成功报告额外记录 `kubernetes_git_version`。版本不一致或读取失败时，报告将检查位置标为 `cluster_version`。先刷新集群及工作负载盘点，再重新预检。

Worker 以数据库时间记录伸缩读回的起点。结案时若已发布的较新盘点与目标副本数冲突，保留该盘点并进入待复核。短暂数据库故障时，Worker 在原租约内沿用同一读回证据和时间重试。提交响应丢失时先核对账本，再结算队列。

扩缩容的发布用例须批准侧固定父集群、工作负载身份、厂商 API 版本和前后副本数。发布门禁核对一次派发及已确认的回读结论。见[Kubernetes 工作负载扩缩容发布证据](../acceptance/release.md#kubernetes-工作负载扩缩容发布证据)。

在签名门禁中可单独验证 HPA 拒绝用例。应用 `0261_workload_hpa_preflight_evidence` 后，来自干净提交的 Worker 会在失败事件中记录拒绝原因和构建版本。见[验证 HPA 托管目标在派发前被拒绝](../acceptance/release.md#验证-hpa-托管目标在派发前被拒绝)。

启用 `require_workload_isolation` 后，每个成功扩缩容用例还须提供批准的订阅隔离清单、控制器日志和现场原始归档。门禁复算故障窗口和期限内的恢复快照，核对 API 和控制器的 Git 提交，并比对历史轮次和当前厂商盘点的版本及观测时间。见[订阅隔离发布验收](../acceptance/release.md#将订阅隔离证据纳入扩缩容发布)。

## Deployment 与 StatefulSet 滚动重启

应用 `0300_workload_restart` 和 `0301_workload_restart_admission`，升级 API、盘点控制器和长任务 Worker，再回采工作负载快照。新版快照附带字符串格式的 `generation`。部署绑定账号、地域、集群、命名空间与资源类型后，支持腾讯云 TKE、阿里云 ACK 和华为云 CCE。仅受理启用管理的集群内目标，要求 Deployment 或 StatefulSet 有 1 至 100 个副本。

在 Worker 的云账号私有配置中，通过 `kubernetes_restart_writers` 为明确启用的 `地域/集群ID` 配置独立写入凭据文件的绝对路径。文件沿用工作负载只读配置格式，必须匹配云账号身份、凭据代次、TLS 信任和命名空间锚点。写入身份只需读取锚点和对明确授权的 `apps/deployments`、`apps/statefulsets` 执行 `patch`。只读身份还需读取目标资源并列举 Pod，Deployment 需要列举 ReplicaSet。重启和缩放各用独立的写入配置。

API 使用 `POST /v1/tenants/{tenant}/projects/{project}/kubernetes-workloads/restart`，带 `Idempotency-Key` 和父集群归属版本 `If-Match`。正文提供 `account`、`region`、`asset_id`、`snapshot`、`uid`、`namespace`、`kind`、`name`。CLI 与控制台调用同一操作。受理返回 `202`，需要独立审批。

```sh
cloud-manager operations restart-workload tenant-id project-id \
  --idempotency-key restart-042 --if-match 7 < restart.json
```

Worker 在写入前复核审批权限、快照记录的 UID、控制器代次与副本数，并要求原有 Pod 全部就绪。Paused、Recreate、OnDelete 或带分区的工作负载不满足派发条件。平台用 UID 与 `resourceVersion` 固定目标，一次条件更新 Pod 模板中的 `cloud-manager.plumego.io/restart-operation` 注解。扩缩容与重启共享集群的操作互斥。两种动作均在出站前复核租约和平台授权。 [Kubernetes 条件更新](https://kubernetes.io/docs/reference/using-api/api-concepts/#updates-to-existing-resources)

成功要求该操作的注解存在、控制器代次精确推进一代，且新版副本全部可用、旧 Pod 已退出。响应断开后只用只读身份核对，撤下写入配置后仍可通过操作中心或 `retry-observation` 继续观察。若 HPA、GitOps 或其他写入推进了代次，结果进入待复核。回退 Worker 前冻结新重启并收敛已派发操作。旧 Worker 不领取新版重启队列。

### 核对滚动重启的发布证据

项目管理员使用 `CLOUD_MANAGER_API_TOKEN`、主库连接和 `CLOUD_MANAGER_WORKER_PROFILES` 执行采证。使用发布候选构建，在操作成功后、下一次扩缩容或重启前运行。

```sh
cloud-manager verify-workload-restart tenant-id project-id operation-id > workload-restart.json
```

命令使用工作负载只读身份。该身份需保有现有命名空间锚点、控制器、Pod 和 ReplicaSet 权限，以及对非资源 URL `/version` 的 `get` 权限。命令在观测前后比对 API Server 的 `gitVersion`，并核对操作标记、控制器代次、更新副本及 Pod 就绪状态。StatefulSet 还需校验更新版本及所属 Pod。报告记录厂商盘点版本与 Kubernetes API Server 版本。授权、凭据、归属或受理条件在采证中发生变化时，命令退出并丢弃当次报告。 [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/) · [滚动重启发布验收](../acceptance/release.md#kubernetes-工作负载滚动重启发布证据)

自建站点的实时版本还须等于操作受理版本。站点在重启结案后升级时，原操作的记录仍可查询，但无法用升级后的集群为原版本出具成功采证报告。

`0301_workload_restart_admission` 应用前受理的操作仍可执行。发布取证需使用新版提交受理的操作，由操作详情记录受理时的厂商盘点版本、观测时间、凭据代次和归属版本。

## 暂停和恢复自建集群的 CronJob 调度

应用迁移 `0352_kubernetes_cronjob_suspension` 后升级 API、Worker 和控制台。由账号归属项目开启账号写入，并在该站点的操作放量规则中加入 `set-cronjob-suspension`。把 `cronjob_writer` 配置为独立私有文件的绝对路径。该文件使用工作负载写凭据格式，与站点的读配置绑定相同 API Server、CA、锚点和凭据代次，写身份的命名空间须在读范围内。写身份需要读取锚点和对授权的 `batch/cronjobs` 执行 `patch`，读身份需读取目标 CronJob 和 `/version`。

在资产的工作负载详情中，从 CronJob 行打开「暂停调度」或「恢复调度」。CLI 使用同一项目入口和审批流程。请求的 `account`、`region`、`asset_id`、`snapshot`、`uid`、`namespace`、`name` 和布尔值 `suspended` 均须明确提供。`If-Match` 使用所属集群的资产归属版本。暂停后，已启动的 Job 会继续运行。恢复时，Kubernetes 可能立即补跑错过的计划。 [Kubernetes CronJob 调度暂停](https://kubernetes.io/docs/concepts/workloads/controllers/cron-jobs/#schedule-suspension)

```sh
cloud-manager operations set-cronjob-suspension tenant-id project-id \
  --idempotency-key request-key --if-match ownership-revision < request.json
```

独立审批后，Worker 按已批准的快照代次和集群版本核对目标，通过条件写入更新调度状态。HTTP 202 表示请求已持久受理。Worker 只在独立读身份确认操作标记、新代次和目标状态后记录成功。回执丢失后按原任务继续只读核对。工作负载列表随订阅更新，已有订阅会从原游标补齐 CronJob 代次。

### 采集 CronJob 调度发布证据

在调度变更成功后、提交同一 CronJob 的下一次变更前，从候选构建采证。使用归属项目中具备管理权限的 `CLOUD_MANAGER_API_TOKEN`、数据库连接和 `CLOUD_MANAGER_WORKER_PROFILES`。只读身份需要读取目标 CronJob、集群锚点和 `/version`，以及配置身份绑定所需的 ServiceAccount 自检权限。

```sh
cloud-manager verify-cronjob-suspension tenant-id project-id operation-id > cronjob-suspension.json
```

命令关联独立审批、单次派发和成功终态，检查受理时的快照、凭据与归属版本，并核对真实 CronJob UID、代次、`spec.suspend` 和操作标记。读取前后都检查集群版本。授权或站点绑定中途变化、存在更新的调度操作或原操作标记被覆盖时，采证失败。暂停与恢复分别使用各自的报告。 [调度发布签名归档](../acceptance/release.md#自建-kubernetes-cronjob-调度发布证据)

### Kubernetes 操作限流

先应用 `0302_workload_operation_cooldown`，再升级操作 Worker。扩缩容和滚动重启遇到 Kubernetes API `429` 时，Worker 根据 `Retry-After` 将同一集群的操作退避至数据库记录的时间。退避最短 15 秒，最长 24 小时，任务的原有效期仍适用。写请求已发送时，操作进入待观测，后续只读核对。退避不会消耗操作尝试次数。

冷却按云账号、地域和集群存储，Worker 重启及取消原操作后仍然生效。项目操作队列显示延后的可执行时间。同账号的其他集群、普通厂商 API 操作和集群盘点沿用各自的调度与限流规则。 [HTTP 429 与 Retry-After](https://www.rfc-editor.org/rfc/rfc6585.html#section-4)
