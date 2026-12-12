# Kubernetes 订阅、节点和工作负载验收

自建 Kubernetes/K3s 的节点驱逐与扩缩容预检，以及节点调度、驱逐、工作负载副本收敛和重启采证，在每次集群请求前复核本轮授权及原始目标。节点恢复采证中的业务副本回查也执行相同检查。身份命名空间请求计入 `identity`，其余读请求和扩缩容权限自审计入 `control-read`，与同一站点身份的盘点和 Worker 共用 `cmp_cloud_read_budgets`。采证进程的主库连接需要共享额度的更新权限。授权变化会中断采证，额度等待仅在当前命令期限内进行。

[返回验收目录](../../acceptance.md)

## 在临时集群验证六类专项盘点

准备一个 API Server 绑定到本机回环 HTTPS 地址的专用 Kubernetes / K3s 集群，以及独立的 PostgreSQL 测试库。使用专用 kubeconfig 应用[只读权限清单](../../app/integration/cloud/testdata/kubernetes-site-inventory-access.yaml)和[资源清单](../../app/integration/cloud/testdata/kubernetes-site-inventory-resources.yaml)。七个 ServiceAccount 分别承担基础读取和六类专项读取。PV 读取权限限定到测试 PVC 对应的 PV。Pod 会触发集群控制器创建真实 EndpointSlice。 [Kubernetes RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/)

隔离环境可将清单使用的 `rancher/mirrored-pause:3.10.2` 提前导入测试节点的容器运行时。 [K3s 镜像导入](https://docs.k3s.io/add-ons/import-images)

在云管模块目录执行以下命令。先设置 `CLOUD_MANAGER_TEST_DATABASE_URL` 和 `KUBERNETES_TEST_KUBECONFIG`，后者指向临时集群专用 kubeconfig。

```sh
fixture_dir=$(mktemp -d)
kubectl_live() {
  kubectl --kubeconfig "$KUBERNETES_TEST_KUBECONFIG" --cache-dir "$fixture_dir/cache" "$@"
}
kubectl_live apply -f app/integration/cloud/testdata/kubernetes-site-inventory-access.yaml
kubectl_live apply -f app/integration/cloud/testdata/kubernetes-site-inventory-resources.yaml
kubectl_live -n cmp-k3s-acceptance rollout status deployment/acceptance-inventory --timeout=180s
kubectl_live -n cmp-k3s-acceptance wait --for='jsonpath={.status.phase}=Bound' pvc/acceptance-claim --timeout=60s
kubectl_live -n cmp-k3s-acceptance wait --for='jsonpath={.status.currentHealthy}=1' pdb/acceptance-pdb --timeout=60s
kubectl_live -n cmp-k3s-acceptance wait --for='jsonpath={.status.used.pods}=1' resourcequota/acceptance-quota --timeout=60s
fixture=$(python3 app/integration/cloud/testdata/kubernetes-site-inventory-fixture.py \
  "$KUBERNETES_TEST_KUBECONFIG" "$fixture_dir/credentials")
CLOUD_MANAGER_TEST_KUBERNETES_SITE_INVENTORY_FIXTURE="$fixture" \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteInventory$' -v
```

生成器将短时令牌和对应 ServiceAccount UID 保存在私有目录，标准输出为夹具文件路径。测试运行实际预检和定时盘点，核对实时 RBAC 拒绝、PVC 与 PV 绑定、Service 及 Ingress 的端口和就绪后端、ResourceQuota、LimitRange、HPA、PDB，以及站点新鲜度和共享项目隔离。验收结束后清理专用集群、测试数据库和私有目录。 [专项预检清单格式](inventory-and-capacity.md#专项盘点预检)

## 在临时集群验证 CSI 卷快照

准备独立 PostgreSQL 和绑定到回环 HTTPS 的专用 Kubernetes/K3s 集群。应用 external-snapshotter `v8.4.0` 的 SnapshotClass、SnapshotContent 和 Snapshot CRD，等待三者建立后应用 [卷快照验收清单](../../app/integration/cloud/testdata/kubernetes-site-volume-snapshots.yaml)。清单创建基础读取和快照读取身份，以及白名单内外的测试对象。 [官方 CRD](https://github.com/kubernetes-csi/external-snapshotter/tree/v8.4.0/client/config/crd)

在云管模块目录执行以下命令。先设置 `CLOUD_MANAGER_TEST_DATABASE_URL` 和指向临时集群的 `KUBERNETES_TEST_KUBECONFIG`。

```sh
fixture_dir=$(mktemp -d)
kubectl_live() {
  kubectl --kubeconfig "$KUBERNETES_TEST_KUBECONFIG" --cache-dir "$fixture_dir/cache" "$@"
}
kubectl_live apply -f app/integration/cloud/testdata/kubernetes-site-volume-snapshots.yaml
namespace=cmp-k3s-acceptance
snapshot_uid=$(kubectl_live -n "$namespace" get volumesnapshot cmp-seeded-snapshot -o jsonpath='{.metadata.uid}')
cat <<EOF | kubectl_live apply -f -
apiVersion: snapshot.storage.k8s.io/v1
kind: VolumeSnapshotContent
metadata:
  name: cmp-seeded-content
spec:
  driver: test.csi.example
  deletionPolicy: Retain
  source:
    snapshotHandle: fixture-csi-private-handle-error
  volumeSnapshotRef:
    name: cmp-seeded-snapshot
    namespace: $namespace
    uid: $snapshot_uid
EOF
kubectl_live patch --subresource=status volumesnapshotcontent cmp-seeded-content --type=merge \
  -p '{"status":{"readyToUse":true,"restoreSize":4294967296,"snapshotHandle":"fixture-csi-private-handle-error"}}'
for snapshot in cmp-seeded-snapshot cmp-unverified-snapshot; do
  kubectl_live -n "$namespace" patch --subresource=status volumesnapshot "$snapshot" --type=merge \
    -p '{"status":{"boundVolumeSnapshotContentName":"cmp-seeded-content","readyToUse":true,"restoreSize":"4Gi"}}'
done
kubectl_live -n "$namespace" patch --subresource=status volumesnapshot cmp-seeded-snapshot --type=merge \
  -p '{"status":{"restoreSize":4294967296}}'
fixture=$(python3 app/integration/cloud/testdata/kubernetes-site-inventory-fixture.py \
  "$KUBERNETES_TEST_KUBECONFIG" "$fixture_dir/credentials" --only-volume-snapshots)
CLOUD_MANAGER_TEST_KUBERNETES_SITE_VOLUME_SNAPSHOTS_FIXTURE="$fixture" \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteVolumeSnapshots$' -v
```

测试核对基础身份的读权限拒绝、独立读身份的探测与定时采集、白名单外对象排除、真实 API 对错绑对象的安全投影和项目隔离。此用例通过状态子资源注入可观测回报。目标 CSI 驱动上的数据恢复需要使用真实卷快照和恢复后的内容校验。结束后清理临时集群、数据库和夹具目录。

## 在临时集群验证存储类

使用专用回环 HTTPS Kubernetes/K3s 集群和隔离 PostgreSQL。部署 [StorageClass 验收清单](../../app/integration/cloud/testdata/kubernetes-site-storage-classes.yaml) 并签发基础与专项两个读取身份。验收端点、凭据和原始 API 结果按临时集群生命周期保留。

```sh
fixture_dir=$(mktemp -d)
kubectl --kubeconfig "$KUBERNETES_TEST_KUBECONFIG" --cache-dir "$fixture_dir/cache" \
  apply -f app/integration/cloud/testdata/kubernetes-site-storage-classes.yaml
fixture=$(python3 app/integration/cloud/testdata/kubernetes-site-inventory-fixture.py \
  "$KUBERNETES_TEST_KUBECONFIG" "$fixture_dir/credentials" --only-storage-classes)
CLOUD_MANAGER_TEST_KUBERNETES_SITE_STORAGE_CLASSES_FIXTURE="$fixture" \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteStorageClasses$' -v
```

设置 `CLOUD_MANAGER_TEST_DATABASE_URL` 后运行。测试核对基础身份被拒绝、专项身份可预检并定时采集，以及项目成员可读取发布的快照、共享项目无法读取。真实对象覆盖标准与兼容默认类标记、默认或显式回收策略、扩容和拓扑约束。验收完成后清理专用集群、数据库和夹具目录。

## 在临时集群验证网络策略

准备一个 HTTPS API Server 绑定到回环地址的专用 Kubernetes/K3s 集群和隔离 PostgreSQL。向专用集群应用 [网络策略验收清单](../../app/integration/cloud/testdata/kubernetes-site-network-policies.yaml)。清单为 `inventory-reader` 和 `network-policy-reader` 分配独立身份，允许读取锚点，仅后者能在验收命名空间列出 NetworkPolicy。使用短时令牌，将站点配置及独立读取配置保存在权限为 `0600` 的私有文件中。 [网络策略读取配置](../resources/kubernetes.md#自建-kubernetes--k3s-网络策略盘点)

验收夹具使用顶层 `profile` 和 `git_version`，其中 `profile` 为实际站点配置，`credential_revision` 为 `2`，锚点命名空间为 `cmp-k3s-acceptance-anchor`，白名单仅含 `cmp-k3s-acceptance`。版本和 UID 从专用集群取得。测试会执行真实读取预检、定时盘点和项目快照核对。

```sh
CLOUD_MANAGER_TEST_KUBERNETES_SITE_NETWORK_POLICIES_FIXTURE="$fixture" \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteNetworkPolicies$' -v
```

验收检查空声明、端口区间、命名端口、IPv6 对端摘要、白名单外策略不可见及共享项目隔离。真实 API Server 证明对象和读取权限，集群网络插件的流量执行依据另行验证。

## 在临时集群验证扩缩容

在专用的 Kubernetes 或 K3s 测试集群应用 [验收清单](../../app/integration/cloud/testdata/kubernetes-site-scale.yaml)，等待 `cmp-k3s-acceptance` 命名空间下的 `acceptance-scale` 有一个 Ready 副本。清单为盘点和扩缩容分别创建 `inventory-reader`、`scale-writer` 两个 ServiceAccount。分别用 `kubectl create token` 签发短时令牌。验收使用真实 API Server 和本地测试 PostgreSQL。

在权限为 `0600` 的 JSON 文件中填写以下字段。端点必须是测试集群绑定到本机回环地址的 HTTPS 端点。版本取 `kubectl get --raw /version` 返回的完整 `gitVersion`，锚点 UID 取 `cmp-k3s-acceptance-anchor` 命名空间对象。

```json
{
  "reader": {
    "endpoint": "https://127.0.0.1:6443",
    "ca_pem": "<API Server CA PEM>",
    "bearer_token": "<inventory-reader 令牌>",
    "identity_namespace": "cmp-k3s-acceptance-anchor",
    "identity_uid": "<锚点 UID>",
    "namespaces": ["cmp-k3s-acceptance"]
  },
  "writer_token": "<scale-writer 令牌>",
  "git_version": "<集群 gitVersion>"
}
```

在云管模块目录配置 `CLOUD_MANAGER_TEST_DATABASE_URL`，然后运行以下命令。

```sh
CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE=/path/to/private-fixture.json \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteWorkloadScale$'
```

测试验证登记和盘点，将专用 Deployment 从 1 扩至 2，再缩到 0，最后恢复到 2。每次操作都执行实时权限预检，验证自审拒绝，并由独立审批人批准，随后核对 Worker 派发、终态和实时收敛报告。停运报告须确认所属 Pod 全部退出。恢复申请在该报告采集完成后提交，使用新的受理快照，保持凭据和归属代次一致。测试还确认控制器代次推进，恢复后的两个 Pod 都已就绪，且恢复后无法重采停运报告。

重复测试前将专用 Deployment 恢复为一个 Ready 副本，或重建临时集群。完成后销毁测试集群和私有配置。正式发布时分别归档停运和恢复报告，并按发布策略签验。 [停运及恢复签名验收](release.md#将缩至零与恢复绑定到同一次演练)

### 验证节点断联与签名告警

使用专用双节点 Kubernetes / K3s 环境。控制平面命名为 `cmp-k3s-acceptance-node`，测试 Agent 命名为 `cmp-k3s-acceptance-target`。先确认两台节点都 Ready，按前文准备私有站点配置和隔离 PostgreSQL。应用 [节点采集验收清单](../../app/integration/cloud/testdata/kubernetes-site-node-scheduling.yaml)，给 `node-reader` 签发专用短时令牌并写入 `node_reader_token`。演练使用只读站点账号。

使用 Docker 时，将两个专用容器命名为 `<标识>-server` 和 `<标识>-agent`，分别添加 `plumego.acceptance=<标识>` 标签。进入云管模块目录。准备一个私有临时父目录，将下例最后的目录设为其中一个尚不存在的路径。脚本核对两处容器身份，只暂停和恢复测试 Agent。

```sh
export CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE=/path/to/private-fixture.json
export CLOUD_MANAGER_TEST_DATABASE_URL=postgresql://localhost/test
sh app/integration/cloud/testdata/kubernetes-site-node-alert-supervisor.sh \
  colima TEST_LABEL /path/to/private-run/fault
```

测试比较当前快照与批准的 API Server 版本，并验证同一 Agent UID 的 Ready 从 True 变为 Unknown，再恢复为 True，期间控制平面保持 Ready。项目告警只为 Agent 打开一次，共享项目没有对应告警。TLS 接收器验签后对首次打开通知返回 503，重试须沿用原投递 ID 和正文。恢复会结案同一告警，发出独立的恢复通知。测试还核对发件箱的两条成功投递及各自尝试次数。在同一主库对账中核验实际节点 UID、两条接收摘要、告警修订与投递时间。生产的三阶段采证和回执清单见[节点告警回执对账](../operations/k3s-fleet.md#节点失联与恢复通知回执)。

其他专用集群可直接运行 `TestAcceptanceLiveKubernetesSiteNodeAlerts`，将 `CLOUD_MANAGER_TEST_KUBERNETES_NODE_FAULT_DIRECTORY` 指向权限为 `0700` 的空目录。故障管理进程监听 `interrupt-agent` 和 `restore-agent` 文件，在对应时刻中断及恢复测试 Agent 的心跳，并在退出时恢复节点。测试通过目标站点的新快照确认结果。验收结束后销毁临时集群及私有令牌配置。

### 验证节点压力与网络条件

沿用前述双节点集群、只读节点身份和隔离的 PostgreSQL。从云管模块执行以下命令。本用例读取真实 API Server，核对两个节点均上报内存、磁盘及进程号压力，并检查新鲜快照中每个 True 条件都产生对应节点告警。网络条件按集群实际报告处理。

```sh
export CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE=/path/to/private-fixture.json
export CLOUD_MANAGER_TEST_DATABASE_URL=postgresql://localhost/test
CLOUD_MANAGER_TEST_KUBERNETES_NODE_CONDITIONS=1 \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteNodeConditions$' -v
```

TLS 夹具中的 `TestAcceptanceKubernetesSiteNodes` 和 `TestAcceptanceKubernetesSiteNodeConditionAlerts` 覆盖重复条件保留上一份完整快照、同一节点多条件独立告警、确定恢复、未知及缺失保留告警、同名节点替换和项目隔离。

### 验证 Deployment 发布超时与恢复

在专用 Kubernetes / K3s 测试集群，依次应用[基础读权限清单](../../app/integration/cloud/testdata/kubernetes-site-scale.yaml)、[订阅权限清单](../../app/integration/cloud/testdata/kubernetes-site-watch.yaml)和[发布告警清单](../../app/integration/cloud/testdata/kubernetes-site-rollout-alert.yaml)。等待 `acceptance-rollout` Deployment 完成发布。沿用扩缩容验收的私有夹具格式，`reader` 使用 `inventory-reader`，`writer_token` 使用只能 PATCH 专用 Deployment 的 `rollout-writer` 短时令牌。

```sh
CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE=/path/to/private-fixture.json \
CLOUD_MANAGER_TEST_KUBERNETES_ROLLOUT_ALERT=1 \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesRolloutAlert$' -v
```

验收给专用 Deployment 临时设置无法调度的节点选择器，让真实控制器上报超时，再移除该选择器。核对同一工作负载 UID 产生一次告警和一次恢复，订阅失败期间保留告警，共享项目无告警，触发与结案只写入归属项目的通知发件箱。使用独立 PostgreSQL 数据库，验收后销毁专用集群和私有令牌文件。

### 验证 Job 失败告警和重试隔离

在临时 Kubernetes / K3s 集群应用[基础读权限清单](../../app/integration/cloud/testdata/kubernetes-site-scale.yaml)、[订阅权限清单](../../app/integration/cloud/testdata/kubernetes-site-watch.yaml)和 [Job 验收清单](../../app/integration/cloud/testdata/kubernetes-site-job-alert.yaml)。使用独立 PostgreSQL 测试库，沿用上面的私有夹具结构，由 `inventory-reader` 采集，`writer_token` 使用 `job-test-writer` 的短时令牌。隔离环境可预先导入 `busybox:1.36.1`。

```sh
CLOUD_MANAGER_TEST_KUBERNETES_JOB_FIXTURE=/path/to/private-fixture.json \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesJobAlert$' -v
```

验收使用已暂停的专用 CronJob，分别创建计划启用前的失败 Job、计划启用后的失败 Job 和成功的重试 Job。通过真实 API Server 和订阅快照核对 CronJob 引用、告警去重、项目隔离、CLI 筛选及通知发件箱。清理失败 Job 后确认结束监控。测试结束后销毁专用集群、测试库和私有令牌文件。

同一套清单还可验证短生命周期 Job。重置专用测试 Job 后，沿用上述环境变量，把 `-run` 设为 `^TestAcceptanceLiveKubernetesShortLivedJobAlert$`。测试先发布订阅游标，再使 Job 在两轮之间失败并删除。重启订阅后，当前资产列表不包含该 Job，失败证据仍可触发独立告警。测试注入结案通知写入失败，确认告警和消费一起回滚，并验证重试、过期证据清理和项目隔离。

### 验证 CronJob 调度观测

在专用 Kubernetes 1.32 及以上的验收集群沿用上述基础读权限、订阅权限和 Job 验收清单，再应用 [CronJob 调度清单](../../app/integration/cloud/testdata/kubernetes-site-cronjob-observation.yaml)。等待控制器实际调度并完成一次 Job。

```sh
kubectl -n cmp-k3s-acceptance wait --timeout=90s \
  --for=jsonpath='{.status.lastSuccessfulTime}' cronjob/acceptance-native-cron
CLOUD_MANAGER_TEST_DATABASE_URL="$TEST_DATABASE_URL" \
CLOUD_MANAGER_TEST_KUBERNETES_CRONJOB_FIXTURE=/path/to/private-fixture.json \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesCronJobObservation$' -v
```

测试使用相同的私有夹具格式和独立 PostgreSQL，通过真实 API Server 核对调度表达式、时区、启动期限、最近成功时间，以及最近一次调度关联的 Job UID。测试模拟保有游标的旧快照，再核对字段回填、项目授权前后的读取边界和 `assets cluster-workloads` 响应。TLS 夹具单独验证历史版本分页、从原游标续订及过期后的重列举。

### 验证 CronJob 暂停与恢复适配器

在专用测试集群应用 [CronJob 和最小权限清单](../../internal/provider/kubernetes/testdata/cronjob-suspension.yaml)。读身份只能读取目标 CronJob，写身份只对该对象拥有 `patch` 权限。两者都可以核对集群锚点。为这两个身份分别签发短时令牌，并从集群读取两者的 ServiceAccount UID、锚点 UID、目标 CronJob UID 和当前代次。

在权限为 `0600` 的 JSON 文件中填写 `Reader`、`Writer`、`Version` 和 `Target`。`Reader` 使用已有 Kubernetes 读配置，`Writer` 使用 `Token` 或 `TokenFile`，同时提供 `ServiceAccount` 和 `Namespaces`。`Version` 是 API Server 的完整 `gitVersion`，`Target` 包含 `uid`、`namespace`、`name` 和用十进制字符串表示的 `generation`。目标须使用清单中新建的未暂停 CronJob。

```sh
CLOUD_MANAGER_TEST_CRONJOB_SUSPENSION_FIXTURE=/path/to/private-fixture.json \
  go test -race -count=1 ./internal/provider/kubernetes -run '^TestAcceptanceLiveCronJobSuspension$' -v
```

该验收先通过并发元数据更新使已准备的 `resourceVersion` 失效，确认 API Server 拒绝陈旧写入，再由独立读身份核对每次暂停和恢复的操作标记、调度状态和代次。TLS 测试另覆盖提交后回执丢失、重复派发、授权撤销、版本漂移与请求取消。Kubernetes 恢复调度时可能补跑错过的计划，现场审批需核对调度和启动期限。 [Kubernetes 调度暂停语义](https://kubernetes.io/docs/concepts/workloads/controllers/cron-jobs/#schedule-suspension)

### 验证 CronJob 审批与持久执行

在回环地址可达的隔离 K3s 集群应用 [端到端验收清单](../../app/integration/cloud/testdata/kubernetes-site-cronjob-suspension.yaml)，并准备独立 PostgreSQL 测试库。为 `cronjob-reader` 和 `cronjob-suspender` 分别签发短时令牌。写身份的 `patch` 权限限定在 `acceptance-suspension`。测试从清单创建的未暂停状态开始，每轮使用新建的 CronJob。

在权限为 `0600` 的私有 JSON 配置中提供 `reader`、`writer_token`、`writer_service_account` 和 `git_version`。`reader` 使用站点读配置，包含 HTTPS 端点、CA、读令牌、读 ServiceAccount 名称与 UID、锚点命名空间与 UID，以及 `cmp-k3s-acceptance` 命名空间白名单。`writer_service_account` 提供写身份的 `namespace`、`name` 和 `uid`，`git_version` 使用 API Server 返回的完整版本。

```sh
CLOUD_MANAGER_TEST_DATABASE_URL="$TEST_DATABASE_URL" \
CLOUD_MANAGER_TEST_KUBERNETES_CRONJOB_SUSPENSION_FIXTURE=/path/to/private-fixture.json \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteCronJobSuspension$' -v
```

测试通过项目 API 核对放量和独立审批，再由 Worker 向真实 API Server 派发暂停。代理丢弃一次成功回执，测试删除写配置并验证只读身份能按原操作标记完成对账。刷新快照后重复审批流程以恢复调度。两次操作各发出一条 PATCH，CronJob UID、调度表达式、时区、启动期限和 Job 模板保持原值。

测试还在缺少写配置时分别读取两次成功操作的证据，核对集群版本、审批链、UID、代次和显式调度状态。其他项目读取失败。恢复操作覆盖暂停后，原暂停记录无法重新采证。 [调度发布签名归档](release.md#自建-kubernetes-cronjob-调度发布证据)

#### 对真实 CronJob 账本执行签名发布验收

在云管模块目录用干净 Git 提交构建候选程序。使用新建的 CronJob 测试对象，沿用上面的 K3s 私有夹具和独立 PostgreSQL 测试库。

```sh
go build -buildvcs=true -o /path/to/private-stage/cloud-manager ./cmd/cloud-manager
CLOUD_MANAGER_TEST_DATABASE_URL="$TEST_DATABASE_URL" \
CLOUD_MANAGER_TEST_KUBERNETES_CRONJOB_SUSPENSION_FIXTURE=/path/to/private-fixture.json \
CLOUD_MANAGER_TEST_CRONJOB_RELEASE_BINARY=/path/to/private-stage/cloud-manager \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteCronJobSuspension$' -v
```

指定候选二进制后，测试启动独立的 API 与 Worker 进程，并用同一构建采集两份只读报告。测试将真实操作事件、写入次数和恢复状态归档，执行 `prepare-release-evidence`，用临时 Ed25519 密钥签署原始字节，再运行 `verify-release`。同时核对 API、Worker 和采证的提交版本，以及签名后修改报告会使配对失败。该用例的签名和凭据属于隔离测试，站点发布归档由该站点的审批人按发布验收流程签发。 [发布验收流程](release.md#自建-kubernetes-cronjob-调度发布证据)

### 验证 StatefulSet 数据卷保留

在同一专用测试集群应用 [StatefulSet 和本地卷清单](../../app/integration/cloud/testdata/kubernetes-site-statefulset.yaml)。应用前在测试节点内准备两个空目录，路径与清单中两个 PV 的 `local.path` 一致，并给该节点添加 `cloud-manager.plumego.io/acceptance-storage=true` 标签。等待 `acceptance-retain-0` 和 `acceptance-delete-0` 就绪，两份 PVC 均已绑定。清单依赖前述读写 ServiceAccount。 [Kubernetes 本地卷](https://kubernetes.io/docs/concepts/storage/volumes/#local)

在同一个私有 JSON 配置中设置 `"verify_statefulset": true`。从云管模块目录运行以下命令。

```sh
CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE=/path/to/private-fixture.json \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteStatefulSetScale$'
```

`whenScaled: Delete` 用例须在现场预检和 Worker 准备派发时被拒绝，原 Pod 和绑定的 PVC 保持原 UID。`whenScaled: Retain` 用例依次完成独立审批、停运和恢复。停运后原 Pod 须退出，PVC UID 和绑定卷名须一致。恢复后由新 Pod 读取停运前写入卷的标记。清单使用临时节点本地卷，实际站点按部署所用的存储后端和业务数据探针复验。 [Kubernetes PVC 保留策略](https://kubernetes.io/docs/concepts/workloads/controllers/statefulset/#persistentvolumeclaim-retention)

重复此项验收时使用新的临时集群和空卷目录，确保初始标记来自当次停运前的 Pod。

### 验证滚动重启丢失回执后的恢复

在专用测试集群应用 [重启身份清单](../../app/integration/cloud/testdata/kubernetes-site-restart.yaml)，为 `restart-writer` 创建独立的短时令牌，将其写入私有 JSON 配置的 `restart_writer_token` 字段。该身份可读取集群锚点，工作负载写权限限于验收目标的 `patch`。工作负载读取使用 `inventory-reader`。Deployment 在测试开始时应有一个 Ready 副本。如已准备上述 StatefulSet 数据卷清单，同时设置 `"verify_statefulset": true`，便会追加 StatefulSet 用例。

```sh
CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE=/path/to/private-fixture.json \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteWorkloadRestart$'
```

验收在真实 API Server 成功受理条件 PATCH 后中断客户端连接。操作进入观测时撤下本轮的私有重启写入配置，随后必须仅凭读取身份结案。测试核对一次 PATCH、独立审批事件、旧 Pod 退出、重启操作标记、版本和控制器代次，以及新 Pod 就绪。StatefulSet 用例还核对恢复后的 PVC 和卷内数据。

### 验证工作负载订阅续接和游标过期

在上述专用测试集群应用 [订阅权限清单](../../app/integration/cloud/testdata/kubernetes-site-watch.yaml)。它为 `inventory-reader` 增加验收命名空间的五类工作负载订阅权限。把 `acceptance-scale` 的期望副本数设为 1，在私有 JSON 中设置 `"verify_watch": true`，沿用独立的 `scale-writer` 短时令牌和测试 PostgreSQL。此用例按期望副本数和订阅游标判断，可在没有工作节点的临时控制面运行。

```sh
CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE=/path/to/private-fixture.json \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteWorkloadWatch$'
```

测试从真实 API Server 列举并订阅工作负载。代理允许用于核对 ServiceAccount 身份的 `SelfSubjectReview` 请求，阻止其他非 GET 请求。代理中断一轮 Deployment 订阅，确认已发布快照保持原样。控制器重启后，下一轮使用 PostgreSQL 中保存的游标续接，读取停机期间由独立测试身份写入的副本变化。随后代理对 Deployment 订阅返回 410，验证控制器只重列该集合，并使用新的版本继续订阅。其他四类集合继续使用各自的游标。测试前后均检查其他项目无法读取站点快照。游标过期由代理注入，集群提供真实的列表、订阅事件和副本变化。 [Kubernetes 资源版本及 410 合同](https://kubernetes.io/docs/reference/using-api/api-concepts/#410-gone-responses)

### 验证令牌文件轮换

沿用临时集群、订阅权限清单和 PostgreSQL。为同一个 `inventory-reader` 生成两份内容不同、仍有效的短时令牌。第一份放入验收配置的 `reader.bearer_token`，第二份保存在独立的私有文件。保留专用验收 Deployment，副本数可为零。

```sh
CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE=/path/to/private-fixture.json \
CLOUD_MANAGER_TEST_KUBERNETES_SITE_ROTATED_TOKEN_FILE=/path/to/private-rotated-token \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteTokenFileRotation$'
```

验收向真实 API Server 发起列表与订阅请求。控制器持续运行，测试先发布完整快照，再用投射卷式的符号链接切换模拟坏令牌，然后换入第二份有效令牌。检查失败轮次保留旧快照，恢复后检查点绑定新令牌，平台凭据代次和内容未变的公开快照编号保持一致。

在私有验收配置的 `reader.service_account` 中填写 `inventory-reader` 的命名空间、名称和 UID，可同时验证 API Server 的身份绑定。同一测试会额外将 `scale-writer` 的有效令牌换入采集路径，核对计划以 `unauthorized` 失败并保留快照，再换回原 ServiceAccount 续签的令牌并恢复。在目标集群运营配置中，为每个启用的写角色填写该角色自己的绑定。

## 自建集群节点调度验收

### 在临时集群演练禁用与恢复调度

使用只有一个节点的专用集群，节点名设为 `cmp-k3s-acceptance-node`。应用前面的 [扩缩容清单](../../app/integration/cloud/testdata/kubernetes-site-scale.yaml) 和 [节点调度清单](../../app/integration/cloud/testdata/kubernetes-site-node-scheduling.yaml)，等待节点 Ready 且可调度，`acceptance-scale` 有一个 Ready 副本。在同一个私有 JSON 中填写 `node_reader_token` 和 `node_writer_token`，分别为清单中的 `node-reader` 和 `node-writer` 签发短时令牌。节点写权限限定到该验收节点。原有工作负载读取和测试扩缩容令牌仍分别使用各自的身份。

```sh
CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE=/path/to/private-fixture.json \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteNodeScheduling$'
```

验收先盘点节点，独立审批禁用调度，再审批恢复调度。两次请求都向真实 API Server 各发一次条件 PATCH，并在接收成功响应时通过代理断开客户端连接。撤下本轮写入配置后，验证 Worker 只读结案，采证核对节点 UID、操作标记、集群版本、审批和派发事件。禁用期间，原 Pod 持续就绪，新增副本待调度。恢复后，新增副本成功调度，两个 Pod 的就绪状态和控制器副本数都进入恢复报告。 [Kubernetes 节点调度](https://kubernetes.io/docs/concepts/architecture/nodes/#manual-node-administration)

### 采集目标环境证据

在 Kubernetes 或 k3s 环境运行 `cloud-manager migrate`，并部署同一干净 Git 提交构建的 API、Worker 和验收 CLI。发布窗口开始后先重新盘点父集群，刷新 Kubernetes 版本与节点快照。提交节点调度申请并独立审批。操作成功后立即采证，先归档禁用调度，再审批和执行恢复调度。

```sh
cloud-manager verify-node-scheduling TENANT PROJECT OPERATION_ID > node-scheduling.json
```

采证命令使用当前 PostgreSQL 主库、项目管理凭据和 `CLOUD_MANAGER_CONTROLLER_PROFILES` 中的只读节点身份。数据库角色需要读取操作、审批、事件、节点快照、资产与身份授权相关表。节点身份需能读取锚点、指定节点和 `/version`。命令核对操作标记、节点 UID、名称及实际调度状态，恢复调度的节点还须为 Ready。版本、账号凭据代次、授权、归属或被核验的操作在采证期间变化时，命令失败。

`operations verify-release` 策略须开启 `require_api_revision` 和 `require_worker_revision`。每个用例将 `provider` 设为 `kubernetes-site`，`action` 设为 `set-node-scheduling`，`provider_api_version` 填实际 Git 版本，例如 `v1.31.4+k3s1`。在 `node_scheduling` 指定 `cluster_id`、`uid`、`name` 和显式的 `unschedulable` 布尔值，分别批准禁用和恢复方向。

每个成功用例在签名证据的 `node_scheduling` 提供该次报告原件的 `{path, sha256}`，`asset_id` 使用集群锚点 UID。发布门禁从项目 API 核对受理意图、审批、唯一首次派发、Worker 提交和成功终态，再将事件指纹、归属及凭据代次与只读报告匹配。旧操作没有受理版本时无法通过签名门禁。现场归档保留负载、原始结果和回退记录。

## 自建集群节点维护联合验收

### 在双节点临时集群验收驱逐

使用专用的两个 Ready 节点 `cmp-k3s-acceptance-node` 和 `cmp-k3s-acceptance-target`。应用 [扩缩容清单](../../app/integration/cloud/testdata/kubernetes-site-scale.yaml)、[节点调度清单](../../app/integration/cloud/testdata/kubernetes-site-node-scheduling.yaml) 和 [驱逐清单](../../app/integration/cloud/testdata/kubernetes-site-node-drain.yaml)。在目标节点参与调度前，让原始 `acceptance-scale` 副本在源节点就绪。启动验收前两个节点均须可调度。

在同一份私有 JSON 中增加 `drain_reader_token`、`drain_writer_token`，使用相应 ServiceAccount 的短时令牌，并保留节点调度所需的独立读写身份。驱逐读取身份需要按节点过滤全局 Pod 列表，写入身份可调用验收命名空间的 `pods/eviction`。运行测试时同时配置独立的 PostgreSQL 测试库。

启用 `reader.service_account` 时，同时填写 `writer_service_account`、`node_reader_service_account`、`node_writer_service_account`、`drain_reader_service_account` 和 `drain_writer_service_account`。每项填写对应 ServiceAccount 的命名空间、名称和 UID。验收代理允许身份和权限自检，将故障注入限定在批准的节点 PATCH 与 Pod Eviction POST。

```sh
CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE=/path/to/private-fixture.json \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteNodeDrain$'
```

测试核对禁用调度前的驱逐预测和禁用后的实际指纹。唯一副本受 `minAvailable: 1` 保护，首个驱逐收到真实 429，账本保留原 UID 并延后尝试。测试扩到两个健康副本以满足预算，保留原 PDB。代理丢弃第二次驱逐的成功回执，随后重启 Worker 并撤下写入配置。只读对账确认原 Pod 已退出，两份就绪副本在目标节点运行。源节点最后恢复调度，按顺序归档禁用、驱逐和恢复证据。重复演练时重建临时集群，以恢复原始副本位置和预算状态。 [Kubernetes 驱逐 API](https://kubernetes.io/docs/concepts/scheduling-eviction/api-eviction/)

联合签名回归还需要一个有干净 Git 构建元数据的候选程序。在干净工作区构建 `cloud-manager`，将其绝对路径设置为 `CLOUD_MANAGER_TEST_NODE_MAINTENANCE_RELEASE_BINARY`，再运行同一测试。测试使用该程序启动独立 API、Worker 和只读采证命令，经实际项目 API 读取 PostgreSQL 账本，生成待签归档并执行 Ed25519 验签。最后改写已签的驱逐报告，确认门禁拒绝通过并指明驱逐步骤。临时签名密钥和归档由测试清理。

### 验证未就绪 Pod 的中断预算策略

为这个用例单独准备双节点临时集群，沿用上述三份清单、身份配置和专用 PostgreSQL。再应用 [单 PDB 策略变更权限](../../app/integration/cloud/testdata/kubernetes-site-unhealthy-drain.yaml)，它只允许验收用 `scale-writer` 修改 `acceptance-scale` 的 PDB。保留 PDB 默认策略和 `minAvailable: 1`。

使用临时集群的专用 kubeconfig。先让目标节点退出调度候选，再给 Deployment 设置就绪门。等源节点上只剩一个 `Running` 且 `Ready=False` 的副本，确认两节点均已注册后，禁用源节点调度并让目标节点重新参与调度。

```sh
kubectl_live cordon cmp-k3s-acceptance-target
kubectl_live -n cmp-k3s-acceptance patch deployment acceptance-scale --type merge \
  -p '{"spec":{"strategy":{"type":"Recreate","rollingUpdate":null},"template":{"spec":{"readinessGates":[{"conditionType":"acceptance.plumego.dev/ready"}]}}}}'
kubectl_live -n cmp-k3s-acceptance get pods -l app=acceptance-scale -o wide
# 确认带就绪门的唯一副本已稳定在源节点后再执行以下命令。
kubectl_live cordon cmp-k3s-acceptance-node
kubectl_live uncordon cmp-k3s-acceptance-target
CLOUD_MANAGER_TEST_KUBERNETES_UNHEALTHY_DRAIN_FIXTURE=/path/to/private-fixture.json \
  go test -race -count=1 ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSiteUnhealthyPodDrain$'
```

测试先以原 Pod UID 执行真实 Eviction dry-run 并取得 429，再用限权身份将 PDB 切换到 `AlwaysAllow`。新旧预检引用同一个 Pod UID 和节点快照，审批指纹随判定变化。旧审批以 `node_drain_plan_changed` 结案且零派发，新审批只发送一次驱逐。最终核对原 UID 消失、替代 Pod 到达目标节点、中断额度仍为零，以及项目范围内的只读证据。完成后销毁专用集群和私有配置。 [Kubernetes PDB 策略](https://kubernetes.io/docs/tasks/run-application/configure-pdb/#unhealthy-pod-eviction-policy)

### 采集部署版本的联合证据

在发布策略的顶层填写 `node_maintenance`。每组引用 `cases` 中的三条成功用例，名称和用例在联合验收中只能使用一次。

```json
{
  "node_maintenance": [
    {
      "name": "worker-01-maintenance",
      "cordon_case": "worker-01-cordon",
      "drain_case": "worker-01-drain",
      "uncordon_case": "worker-01-uncordon"
    }
  ]
}
```

三条用例必须绑定同一云账号、站点、Kubernetes 版本、集群锚点和节点 UID 与名称。账本中的资产归属版本与账号凭据代次须一致。在批准窗口开始后运行一次集群盘点，再进行节点预检。门禁要求操作使用的 Kubernetes 版本观测时间在窗口开始与操作受理之间。在禁用调度前运行 `preflight-node-drain`，使用报告的 `preview.after_cordon_fingerprint` 填写待批准的 `node_drain.plan_fingerprint`。

先提交禁用调度并归档 `verify-node-scheduling` 报告，再刷新节点快照并重跑驱逐预检。当前 `preview.fingerprint` 须匹配批准值才提交驱逐，变化时重新审批。归档 `verify-node-drain` 报告后，使用当前节点快照提交恢复调度，再归档其报告。下一步的受理时间须达到上一步的只读采证时间，下一步的审批事件序号须晚于上一步的终态事件。请使用时间同步的采证主机。

`operations prepare-release-evidence` 在写出待签名内容之前执行同一校验。正式签名后，`operations verify-release` 在 `node_maintenance` 输出每组的通过状态、已核验步骤数和首个失败用例。现场归档记录驱逐期间业务健康、恢复调度后的工作负载检查及回退结果，供审阅人核对。

### 核验恢复调度后的业务副本

在恢复调度用例的 `node_scheduling.recovery_workloads` 中固定需要验证的工作负载。每组可配置 1–16 个 Deployment 或 StatefulSet，覆盖命名空间、类型、名称、UID 和期望副本数。副本数必须为 1–100。维护进度的 `next.recovery_workloads` 回显批准清单。

```json
{"workloads":[{"namespace":"development","kind":"Deployment","name":"api","uid":"development-api-uid","replicas":2}]}
```

将同一份批准清单放入上述 JSON 的 `workloads` 字段。恢复调度成功后执行采证，并将输出作为该用例的 `node_scheduling` 报告归档。

```sh
cloud-manager verify-node-scheduling TENANT PROJECT UNCORDON_OPERATION --workloads-stdin \
  < recovery-workloads.json > node-scheduling.json
```

节点仍使用专用节点读取身份。工作负载使用同一站点配置中的只读工作负载身份，需能读取锚点、指定控制器及对应命名空间中的 ReplicaSet 和 Pod。命令在工作负载采集前后核对节点标记、调度状态、Ready 和集群版本。成功报告要求清单中的每个工作负载都达到批准的副本数，当前控制器代次已观测，关联 Pod 已就绪且没有终止中的 Pod。状态或权限发生变化时采证失败。进度、证据准备和正式发布核验都会拒绝缺项、替换 UID 或未收敛的副本证据。应用探针和业务流量结果仍由现场归档记录。

### 查询节点维护进度

```sh
cloud-manager operations node-maintenance-progress TENANT PROJECT \
  --policy approved-policy.json --maintenance worker-01-maintenance \
  --artifacts ./archive < progress.json
```

首次查询使用 `{"version":1,"steps":[]}`。将返回的 `policy_sha256` 写回进度文件。每提交一步，按策略顺序追加该用例的 `case` 和受理回执的 `operation_id`。只读采证后，为对应步骤添加 `evidence`，其 `path` 指向归档目录内的报告，`sha256` 是报告原始字节的摘要。

命令通过项目 API 读主库放量快照和操作账本，核对构建、账号、恢复代次、各步归属和凭据版本。当前操作仍在审批或执行时报告 `waiting_for_operation`，成功但缺采证时报告 `waiting_for_evidence`。账本或归档不符、全局冻结和待复核均阻塞。汇总结果为 `complete` 时，三份只读报告均已与在线账本对上，后续使用签名验收发布。

`ready` 时输出下一步的节点、动作和稳定幂等键。提交前按步骤刷新节点快照，驱逐须重新预检并与输出的 `plan_fingerprint` 核对。响应丢失时，使用同一提交身份和该键运行 `operations get-receipt`，核查已有受理记录再重试。审批与实际提交仍通过现有操作命令执行。

## 目标环境 Kubernetes 订阅排队验收

为所有 `workload-controller` 副本设置 `CLOUD_MANAGER_CONTROLLER_DISPATCH_LOG=1`。收集同一部署和同一数据库历史的 NDJSON 日志。订阅领取使用 `workload_watch_dispatch_claimed`，只在租约事务提交后输出。计划到期和领取时间来自 PostgreSQL，事件用计划 ID 和租约代次标识。成功发布观测后输出 `workload_watch_round_committed`，记录同一事务中读取的快照 ID、内容观测时间和工作负载身份 SHA-256。身份只包含命名空间、类型、名称和 UID，按规范顺序生成摘要。账本提交的失败或限流结果使用 `workload_watch_round_failed`。轮次事件的 `finished_at` 是账本写入的完成时间，`committed_by` 是事务提交后从 PostgreSQL 重新读取的确认时间。确认时间不可用时输出 `workload_watch_round_confirmation_unavailable`，该事件不计入已验证轮次。

由干净 Git 工作区构建且带 VCS 元数据的订阅控制器会在以上事件中输出 `controller_revision`。同一领取与轮次的版本明确冲突时，离线统计拒绝该证据。旧日志仍可用于普通离线统计。

提交响应丢失时，控制器在 PostgreSQL 主库核对同一计划的租约代次、完成时间和结算结果。匹配时使用原轮次的快照或失败结果输出证据。`TestAcceptancePublicCloudWorkloadWatch` 使用腾讯云、阿里云和华为云协议夹具丢弃成功发布和限流轮次的提交响应，核对快照、退避和各轮仅输出一次的日志。

已提交成功轮次还会记录发布事务中读取的 `cluster_version`，其中 `version` 和 `observed_at` 来自父集群的厂商管理面盘点。集群状态 API 返回同一结构的当前盘点值。字段缺省表示厂商未提供版本。

用 `cloud-manager cloud-accounts schedules TENANT PROJECT ACCOUNT` 在演练前记录计划 ID 对应的账号、地域和集群。使用同一个实际故障窗口分别核验故障集群和健康的同账号集群。以下是健康集群的示例。

```sh
cloud-manager governance inventory-dispatch-stats --workload-watch --schedule-id 42 \
  --from 2026-11-28T08:00:00Z --until 2026-11-28T08:15:00Z \
  --expect lab/tencent-cvm --max-p95-ms 10000 --min-successful-rounds 3 \
  < controller.ndjson > watch-dispatch.json
```

指定 `--workload-watch` 时，统计只使用订阅事件。省略 `--schedule-id` 可汇总该窗口所有订阅。指定计划但窗口内没有匹配的领取时，报告以非零状态退出。`successful_rounds` 只计领取时间和提交确认时间都处于同一左闭右开窗口、计划与租约代次及作用域一致的轮次。`--min-successful-rounds` 与单个计划 ID 一起使用，数量不足时判定失败。

归档原始日志、批准的计划映射、报告、故障时刻及负载。健康集群用同一故障窗口的等待时间和成功轮次数核验隔离。故障集群恢复后，用工作负载订阅核验和现场观测核对实际快照、恢复后的轮次和复原时间。

## 目标环境 Kubernetes 订阅隔离联合验收

为隔离演练准备批准清单。腾讯云、阿里云和华为云的两条计划对应同账号下的健康集群和受影响集群。自建站点的两条计划对应同项目下的不同账号和集群锚点。清单固定厂商、Git 构建、故障开始和解除时刻、最晚恢复期限，以及恢复后可接受的工作负载集合。使用演练采集的控制器 NDJSON 和项目只读令牌。

```json
{
  "version": 1,
  "tenant": "lab",
  "project": "compute",
  "account": "tencent-lab",
  "provider": "tencent-cvm",
  "api_revision": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "controller_revision": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "kubernetes_version": "1.30.4",
  "cluster_version_observed_since": "2026-11-28T07:58:00Z",
  "fault_started_at": "2026-11-28T08:00:00Z",
  "fault_ended_at": "2026-11-28T08:03:00Z",
  "recovery_deadline": "2026-11-28T08:05:00Z",
  "healthy": {"region": "ap-guangzhou", "cluster": "cls-healthy", "schedule_id": "42"},
  "affected": {"region": "ap-guangzhou", "cluster": "cls-affected", "schedule_id": "43"},
  "healthy_min_successful_rounds": 3,
  "healthy_max_p95_ms": 10000,
  "observed_since": "2026-11-28T07:55:00Z",
  "expected_affected_workloads": [
    {"namespace":"approved","kind":"Deployment","name":"billing","uid":"2f505afd-940c-4e20-bd04-aa048665d329"}
  ]
}
```

独立核验允许省略 `controller_revision` 和 `cluster_version_observed_since`。设置 `controller_revision` 后，CLI 要求批准窗口内两条计划的领取和已确认轮次均记录指定提交。设置 `cluster_version_observed_since` 时也须声明 `kubernetes_version`，CLI 据此核对历史成功轮次及两个集群的当前盘点。随扩缩容发布核验时须同时填写这三项。

```sh
cloud-manager governance verify-cluster-watch-isolation lab compute \
  --dispatch-log controller.ndjson < watch-isolation.json > watch-isolation-report.json
```

CLI 从两个集群的项目状态 API 核对 `watch.schedule_id` 与 `watch.provider`。每次读取必须来自批准的 `api_revision`。健康计划的成功轮次数和 p95 只使用故障开始至解除的记录。受影响计划须在故障窗口内有已提交的失败或限流轮次，解除后至恢复期限内至少有一次新的领取及配对的成功提交确认。该轮次的身份摘要必须匹配清单，内容观测时间须达到 `observed_since`。两个窗口均为左闭右开。当前受影响集群须处于观测状态，最近轮次开始于故障解除后，工作负载身份和内容观测时间也须达到清单要求。内容未变时，`observed_since` 可沿用故障前快照的门槛。旧日志可用于领取和轮次统计，联合验收须重新采集带快照摘要的日志。

报告包含清单和日志原始字节的 SHA-256、批准范围、等待统计、轮次数、满足期限的首个快照、当前快照和问题标识。核对清单摘要时保留文件中的空白和末尾换行，使独立核验和发布核验使用同一份原件。期限内曾完成轮次但无法证明预期身份已发布时，报告 `affected_recovery_snapshot_unverified` 并退出非零。作用域、计划映射、构建版本或日志结构有误时直接退出非零。故障注入的时刻、手段与影响仍需存入现场原始记录。日志应来自同一部署及数据库历史。

### 自建站点的独立账号和版本

把 `provider` 设为 `kubernetes-site`，`account` 填受影响站点账号，新增 `healthy_account` 填健康站点账号。`healthy` 和 `affected` 内各自填写站点标识、锚点 UID 和订阅计划 ID。`kubernetes_version` 与 `healthy_kubernetes_version` 分别填写两处 API Server 的完整 `gitVersion`。两处可以使用不同版本。清单还须填写 `controller_revision` 和 `cluster_version_observed_since`。在观测下限后、断连前盘点两个父集群，记录对应版本和时刻。

命令分别按照批准的账号读取两个站点，并按计划核对日志中的账号、控制器构建和集群版本。交换两处账号、使用相同锚点、漏填版本证据或读到未批准的当前版本都会使核验失败。签名发布仍将缩放用例绑定到受影响站点的账号、锚点和版本。 [绑定签名发布用例](release.md#将订阅隔离证据纳入扩缩容发布)

可用两个独立临时 K3s 集群执行 `TestAcceptanceLiveKubernetesSitesWatchIsolation`。每处按照前文应用 `kubernetes-site-scale.yaml` 和 `kubernetes-site-watch.yaml`，准备独立的短时令牌和专用零副本 Deployment。把两份私有验收配置、临时 PostgreSQL URL 和干净构建的控制器路径传给测试。

```sh
CLOUD_MANAGER_TEST_DATABASE_URL="$TEST_DATABASE_URL" \
CLOUD_MANAGER_TEST_KUBERNETES_SITE_FIXTURE=/path/to/affected.json \
CLOUD_MANAGER_TEST_KUBERNETES_HEALTHY_SITE_FIXTURE=/path/to/healthy.json \
CLOUD_MANAGER_TEST_WORKLOAD_CONTROLLER_BINARY=/path/to/clean-build/cloud-manager \
  go test -race -count=1 -timeout 4m ./app/integration/cloud -run '^TestAcceptanceLiveKubernetesSitesWatchIsolation$'
```

验收先保存受影响站点的零副本快照，再通过代理阻塞该站点的 API 请求。健康站点发布成功后，测试绕过故障代理，通过受影响站点的 API Server 把专用 Deployment 的期望副本数改为 1，然后让代理返回 503。项目 API 必须继续返回原快照和原副本数。解除故障后，控制器必须发布包含新副本数的快照。CLI 核对原始调度日志、项目 API 和快照 ID。把清单中的工作负载 UID 换成另一站点同名 Deployment 的 UID 后，CLI 必须拒绝该证据。测试退出前将期望副本数恢复为 0。

2026-12-05 使用两个独立的 K3s `v1.34.11+k3s1` API Server、PostgreSQL 18.4 和从 `fed864b90` 干净构建的候选程序连续运行两次竞态验收。每轮均记录一个健康站点成功轮次、一个受影响站点故障轮次和一个受影响站点恢复轮次。两次均通过旧快照保留、新快照发布和跨站点 UID 拒绝检查。使用其中一个临时控制面另外复验了控制器重启续订、410 后单集合重列、短时令牌轮换和错误 ServiceAccount 拒绝。本次仅覆盖本地控制面和订阅数据，实际 Pod 调度、就绪副本和目标站点网络仍按现场用例验收。

## Kubernetes 订阅领取基准

将 `CLOUD_MANAGER_TEST_DATABASE_URL` 指向隔离的 PostgreSQL 测试库后，运行以下基准。夹具包含 100 个账号，一个账号有 50,000 条到期计划。分别验证正常领取、队首行被锁及两份租约已满时，候选 SQL 均选中预期计划。基准测量本机数据库往返及候选查询的时间。

```sh
go -C reference/with-cloud-manager test ./internal/controller \
  -run '^$' -bench '^BenchmarkWorkloadWatchCandidate$' -benchtime=2s
```

引入账号索引时，在本机 PostgreSQL 17 对相同数据各执行七次 `EXPLAIN ANALYZE`。账号租约已满时，候选 SQL 中位执行时间由 52.864 ms 降至 0.685 ms。队首可领取时，由 0.152 ms 增至 0.288 ms。

加入行锁跳过后的 Linux arm64 与 PostgreSQL 17 基准每组运行三次，每次标定 600 毫秒。正常领取、队首行被锁和账号满载三组的每次操作耗时分别为 0.38–0.43、0.84–1.02 和 0.64–0.87 毫秒。备用查询每个可用账号最多暂锁一条候选，领取事务结束即释放这些行锁。现场验收另行记录多副本完整领取、排队和云端响应时延。

## 目标环境 Kubernetes 节点池验收

为 TKE、ACK、CCE 的每个待验收集群分别准备清单。通过独立只读途径记录稳定窗口内批准范围的完整节点池投影。候选 API 服务须从干净的 Git 工作区构建，清单的 `api_revision` 使用候选部署的完整小写 Git 提交。

```json
{
  "version": 1,
  "tenant": "lab",
  "project": "compute",
  "account": "tencent-lab",
  "region": "ap-guangzhou",
  "cluster": "cls-example",
  "api_revision": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "observed_since": "2026-11-29T08:00:00Z",
  "expected_node_pools": [
    {
      "id": "np-example",
      "name": "worker",
      "type": "Regular",
      "status": "normal",
      "current_nodes": 0,
      "desired_nodes": 0,
      "min_nodes": 0,
      "max_nodes": 10,
      "autoscaling": false
    }
  ]
}
```

```sh
cloud-manager governance verify-cluster-node-pools lab compute \
  < node-pool-scope.json > node-pool-verification.json
```

命令使用 `CLOUD_MANAGER_API_URL` 和 `CLOUD_MANAGER_API_TOKEN` 中的项目读取凭据，最多读取 1,000 个节点池。每页响应须带唯一的 `X-Cloud-Manager-Build-Revision`，并匹配批准提交、首个快照标识、观测时刻及总数。完整读取后按节点池 ID 比对字段，忽略清单顺序。未提供的可选字段表示未知，零节点和关闭自动伸缩须显式填写。验收空快照时填写 `[]`。

报告记录清单 SHA-256、作用域、已核验的 API 提交、快照、观测时刻、条数和判定。观测早于门槛时报告 `snapshot_before_minimum`，快照与清单有差异时报告 `node_pool_projection_mismatch`。两者均退出非零。错版本、缺页、快照换代和项目访问失败直接退出非零。归档厂商实际 API 版本、批准范围、现场原始结果、清单和 CLI 报告。再分别验证限流保留上轮结果、凭据轮换和未共享项目无法读取。三云 TLS 夹具和 PostgreSQL 用于验证本地链路，最终厂商证据由现场环境提供。

## 目标环境 Kubernetes 工作负载验收

为 TKE、ACK、CCE 的每个待验收账号、地域和集群保存各自的批准清单。使用负责验收的独立只读途径记录批准命名空间内的全部工作负载身份。清单绑定租户、项目、账号、地域、集群和最早可接受的内容观测时刻。验收空快照时显式填写 `[]`。

```json
{
  "version": 1,
  "tenant": "lab",
  "project": "compute",
  "account": "tencent-lab",
  "region": "ap-guangzhou",
  "cluster": "cls-example",
  "observed_since": "2026-11-28T08:00:00Z",
  "expected_workloads": [
    {"namespace":"approved","kind":"Deployment","name":"billing","uid":"2f505afd-940c-4e20-bd04-aa048665d329"}
  ]
}
```

```sh
cloud-manager governance verify-cluster-workloads lab compute \
  < workload-scope.json > workload-verification.json
```

命令通过 `CLOUD_MANAGER_API_URL` 和 `CLOUD_MANAGER_API_TOKEN` 中的项目只读凭据访问现有工作负载接口，最多读取 5,000 条记录。所有页须匹配首个快照标识、观测时刻及总数。完整读取后按命名空间、类型、名称和 UID 核对精确集合，忽略清单的条目顺序。报告记录 API 地址、作用域、时间门槛、快照标识、条数及去除首尾空白后的清单 SHA-256。缺少或额外的工作负载、同名资源换 UID、观测时间早于门槛均使 `threshold_met` 为 `false` 并返回非零。报告省略工作负载明细和凭据。访问被拒或分页时快照换代，命令会输出对应的 HTTP 状态错误并以非零退出。快照换代后重新运行整条命令。

在发布候选环境的清单中填写 `api_revision`，使用干净 Git 构建的完整小写提交。启用后，每个成功响应必须包含唯一且匹配的 `X-Cloud-Manager-Build-Revision`。核验订阅恢复时同时填写 `watch_round_since`，值为已记录的故障发生时刻。命令核对订阅状态与分页结果的快照标识、内容观测时刻和条数完全一致，并确认已启用的订阅处于 `observing` 且提交的轮次起点达到门槛。滚动部署混读和快照换代直接退出非零。轮次未验证或早于门槛分别报告 `watch_round_unverified` 或 `watch_round_before_minimum` 并退出非零。

归档批准清单、报告、部署提交、厂商及 Kubernetes 版本、授权范围和现场原始结果。分别核对基线、限制范围的替代令牌、断流或历史过期后的恢复。验证仅推进书签时，沿用原内容时间门槛并比较两份报告的快照标识，订阅轮次单独使用故障时刻。验收重读后的新内容时，同时更新预期集合和 `observed_since`。对有独立项目读取权限但看不到目标集群的项目，使用该项目和对应清单验证 404。采集端的故障类型、重读集合以及其他站点是否正常由现场控制器日志和观测记录核对。
