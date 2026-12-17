# 独立容器的浏览器交付

为已经登记的 Docker 或 Podman 容器配置启用网页预检后，项目管理员可以申请创建、启动、停止、重启、暂停、恢复和退役。连接器检查站点上的实际引擎，另一位具有审批角色的项目成员审批，随后连接器从批准的计划执行并回读。

## 启用站点配置

1. 应用迁移 `0424_local_container_lifecycle_preflight`，再更新 API、告警 Worker、连接器与控制台。
2. 按[单容器创建与退役](application-delivery.md#单容器创建与退役)准备站点私有配置和已存在的本地镜像、网络及命名卷。
3. 将允许由网页申请的配置路径列入连接器的 `container_lifecycle_profiles`。设置 `container_lifecycle_console` 为 `true`，配置 `operation_workers` 与持久化的 `operation_journal`，然后重启连接器。

项目目录公开容器名、配置名、版本、运行时和配置摘要。套接字、私有配置路径和启动命令留在站点。申请由项目和连接器限定，目录失效或配置代次改变后需要重新预检。配置版本用于批准与审计，受管容器退役须使用创建时绑定的配置。

Podman 的暂停和恢复要求目标容器具有可用的 cgroup。启用该能力后在站点的实际执行身份下验证动作，尤其是非特权 Podman 环境。 [Podman 容器的 cgroup 设置](https://docs.podman.io/en/stable/markdown/podman-create.1.html#cgroups-how)

## 申请、审批与回读

在[容器运维工作台](../resources/container-operations.md)选择连接器、Docker 或 Podman，再打开「单容器生命周期」。也可在「本地资源」打开连接器的「应用交付」。选择动作和站点已登记的配置。只读预检返回实际镜像、网络、卷和依赖摘要。针对已有容器的操作绑定完整容器 ID，启停等状态变更还显示预检时的状态。结果有效期内可以提交交付计划。

审批后，执行器再次核对配置代次、引擎身份、依赖与容器状态。刷新操作单可查看执行结果和完整容器 ID。创建完成后可单独申请启动。运行中的容器可以停止、重启或暂停，已暂停的容器可以恢复。退役适用于未启动或已停止的实例，保留网络和卷。

已有容器的写入都使用审批记录中的完整 ID。配置代次、依赖、状态或容器身份变更后须重新预检。回执丢失时，连接器通过只读检查对账。重启需要观察到同一个容器运行且运行代次发生变化。同名替换容器须重新预检。

Podman 的命名卷依赖按原生创建时间识别，同一秒内重建也会使原计划失效。升级前生成且绑定旧卷摘要的待执行计划须重新预检。已授权的旧操作仍可只读核对。独立 Podman 卷移除也使用原生时间，重新创建同名卷后须另行审批。


## 重启策略

在站点私有配置中填写 `"restart_policy": {"name": "on-failure", "max_retries": 3}`，即可让引擎在进程异常退出时自动重试至多三次。`name` 支持 `no`、`on-failure`、`always` 和 `unless-stopped`。只有 `on-failure` 可填写非零 `max_retries`，范围为 1–100，省略或设为零表示交由引擎持续重试。策略的守护进程重启和手动停止语义以实际运行时为准。 [Docker 重启策略](https://docs.docker.com/engine/containers/start-containers-automatically/) · [Podman 容器创建](https://docs.podman.io/en/stable/markdown/podman-create.1.html)

显式策略列入审批预览和配置摘要。创建后需从引擎读回同一策略。若站点在平台外改动策略，连接器拒绝后续受管操作和补报成功，待现场恢复批准配置后可再次核对。旧配置可继续省略该字段。部署时先升级 API 和控制台，再升级连接器并登记显式策略。

使用一次性配置复验时，将 `CMP_TEST_CONTAINER_RESTART_PROFILE` 指向失败一次后能持续运行的容器，并为其设置带重试上限的 `on-failure` 策略。运行 `go test ./app/localruntime -run '^TestLiveContainerRestartPolicy$' -v`，核对创建回执、自动重启计数、停止和退役。

## CPU 和内存上限

Docker 或 Podman 站点配置可加上 `"limits": {"cpu_millis": 500, "memory_mib": 64}`，所示配置最多使用半个 CPU 核和 64 MiB 内存。CPU 范围为 100–32,000 mCPU，内存范围为 64–65,536 MiB。两项均可独立省略，省略时沿用引擎默认值。

预检计划和审批详情会展示显式配置的上限。连接器创建后读回引擎配置，后续生命周期操作也会核对资源约束。引擎未报告所需控制器、拒绝配置或读回不匹配时，操作不会记为成功。设置 Podman 上限时，连接器须与引擎共享 Linux 主机上的 PID 视图及 cgroup v2 视图。预检核对所需控制器。Podman 的站点默认配置需要启用容器专属 cgroup，例如在服务读取的 `containers.conf` 中配置 `[containers]` 下的 `cgroups = "enabled"`。创建回执确认引擎已经保存批准配置及专属 cgroup 模式，启动、重启和恢复的成功回执还要求从容器进程所属的 cgroup 验证内核配额。无法核实时，运行回执进入待核对状态，管理员仍可发起停止。站点在启用 rootless Podman 前应使用目标执行身份和委派配置完成启动验收。 [Docker Engine API](https://docs.docker.com/reference/api/engine/version-history/) · [Podman 容器创建](https://docs.podman.io/en/stable/markdown/podman-create.1.html)

### 核对非特权 Podman 实际配额

在连接器所在主机以同一账号运行 `site-delivery container-lifecycle-status -container "$profile"`。对于设置了上限的运行中或暂停的 Podman 容器，命令读取对应进程的 cgroup v2，核对配置中指定的上限，并再次确认引擎、容器 ID、状态、PID 和启动时间未变。成功时返回 `verified_limits`，例如 `{"cpu_millis":500,"memory_mib":64}`。`verified_limits` 只记录容器自身核验通过的配置。状态命令还在 `hierarchy_limits` 中报告上级硬限制，见下文。容器尚未启动、已停止或不存在时省略该字段。读取失败、配额漂移或实例变化时命令返回错误，排查后重新查询。启动、恢复和重启的运行回执使用同样的复核。

### 区分容器配置与上级硬限制

连接器只检查配置已声明的控制器。从容器进程所属的 cgroup 沿可见的 cgroup v2 层级向上读取，分别比较 CPU 配额与周期的比值、内存字节数。父级与子级的 CPU 周期可以不同。层级根没有这两项控制文件。上级读取失败时状态命令返回错误。上级限制不改变已批准的容器配置，也不参与执行回执的成败判定。详见 [Linux cgroup v2 文档](https://docs.kernel.org/admin-guide/cgroup-v2.html)。

例如容器配置 500 mCPU 和 1024 MiB，用户资源组限制为 250 mCPU 和 768 MiB，状态输出包含以下字段。

```json
{
  "verified_limits": {"cpu_millis": 500, "memory_mib": 1024},
  "hierarchy_limits": {
    "cpu_quota_us": 25000, "cpu_period_us": 100000,
    "memory_bytes": 805306368,
    "cpu_constrained": true, "memory_constrained": true
  }
}
```

CPU 上限按 `1000 × cpu_quota_us / cpu_period_us` 换算为 mCPU。两个布尔值分别表示上级存在更严格的 CPU 或内存上限。未声明的维度省略对应数值，布尔值为假。没有配置上限或容器不在运行、暂停状态时，省略整个 `hierarchy_limits`。该结果是核验时可见层级的硬上限快照。父级余量可能由多个容器共享，实际可用量还取决于其他负载、CPU 亲和性等因素。

### 非特权环境验收

专用验收环境需要在用户会话中启用 Podman 套接字，并向该用户委派 CPU、内存控制器。使用可丢弃的容器配置，设置两种上限并提供能持续运行的镜像和命令。测试会实际创建、启停、暂停、恢复、退役和同名替换容器，且会暂时减半 CPU 配额并另行将内存上限提升 1 MiB，逐项核对拒绝与恢复。请勿使用生产容器或共享配置。

```sh
CMP_TEST_ROOTLESS_PODMAN_LIMITS=1 CMP_TEST_CONTAINER_LIFECYCLE_PROFILE="$profile" \
  go test -count=1 ./app/localruntime -run '^TestLiveContainerLifecycle$' -v
```

2026-12-17 在隔离 Ubuntu 24.04 arm64 虚拟机用 UID 503、rootless Podman 4.9.3、systemd 和 cgroup v2 实测。500 mCPU 和 64 MiB 的容器通过生命周期测试。分别修改内核 CPU 和内存上限后，状态读取和原启动操作只读对账均拒绝确认，恢复后均通过。暂停时读回已核验上限，停止后不再报告实时上限。

2026-12-17 在独立 Ubuntu 24.04 arm64 虚拟机使用 UID 503 和 rootless Podman 4.9.3 验证父级限制。对同一暂停容器收紧父级配额，状态命令分别读回收紧前的 500 mCPU、1024 MiB 和收紧后的 250 mCPU、768 MiB，自身核验值不变。完整生命周期、配额漂移拒绝、恢复后对账和同名替换测试通过。

复验时，在一次性环境为容器配置 500 mCPU、1024 MiB，单独给容器所在的父级资源组设置 250 mCPU、768 MiB，再为上述测试命令增加 `CMP_TEST_PODMAN_PARENT_LIMITS=1`。先从容器进程的 cgroup 成员关系核实层级，避免同时限制测试程序和引擎服务。本次将整个用户账号限制到 250 mCPU 时，测试在 75 秒内未完成。将限制移至容器所在的用户级 `user.slice` 后，完整复验耗时 38.25 秒。

## 查看 Podman 层级配额

先更新 API 与控制台，再更新站点连接器。启用网页预检并声明 CPU 或内存限制后，选择对应配置查看快照。左侧为配置，右侧为可见 cgroup 层级中的最严硬上限。例如配置 500 mCPU、1024 MiB，上级仅允许 250 mCPU、768 MiB，则展示后者并提示父级约束。父级额度可能由多个容器共享，无法据此推算实际用量或剩余容量。

连接器独立采样，每轮结束后等待 20 秒，最多并行检查 4 个配置，单次检查限时 4 秒。运行中和暂停的容器须通过引擎、容器身份及自身配额核验，失败时覆盖旧样本并上报不可用。采样不上传套接字、PID、文件路径或原始错误。核验失败时检查站点连接器输出，并在同一身份下执行 `site-delivery container-lifecycle-status` 核对。

快照只供参考，不参与审批。配置摘要变化后不会沿用旧样本。超过一分钟的数据在页面隐藏，使用“刷新列表”重新读取后再选择配置。旧连接器不提供样本，仍可按原流程预检。
