# 容器监控

项目连接器可以同时采集 Docker 引擎和 Colima containerd namespace。Compose 容器按批准的项目筛选，独立容器按完整名称筛选。运行 Docker 后端的 Colima profile 使用其专用 Docker Unix socket，容器仍按 Docker 的完整对象 ID 跟踪。

在「资源 → 容器监控」选择连接器和运行时来源。Colima containerd 来源同时显示 profile 和 namespace。页面支持简体中文、繁体中文和英文，能与 Pod 监控互相切换。也可以从本地连接器或容器异常告警打开对应监控范围。通过[容器运维](container-operations.md)返回当前连接器的运行时工作区。

## 配置采集

在连接器的私有 JSON 文件中配置 `container_sources`。已经用 `docker` 配置盘点和审批操作的引擎也可以在该项下打开 `monitor_containers`。两种配置中的引擎名称、引擎 ID 和 socket 路径分别保持唯一。原有 Compose 审批配置继续引用 `docker` 项。

```json
{
  "token_file": "/private/cloud-manager/agent-token",
  "colima": {"binary": "/opt/homebrew/bin/colima", "names": ["default"]},
  "container_sources": [
    {
      "name": "dev-docker",
      "socket": "/Users/operator/.colima/default/docker.sock",
      "engine_id": "<verified Docker engine ID>",
      "projects": ["orders"],
      "containers": ["dev-registry"],
      "colima_profile": "default"
    }
  ]
}
```

用 `colima status` 和 Docker context 核对目标 socket，再用对应 context 的 `docker info --format '{{.ID}}'` 核实引擎 ID。为源配置至少一项 Compose 项目或独立容器名称。使用 `local-connectors watch` 启动监控。连接器最多配置 8 个 Docker 引擎，每个引擎最多 128 个获准容器。读取超限或失败时保留上次完整快照，并显示源不可用。每个引擎单独上报。 [Colima Docker socket 文档](https://github.com/abiosoft/colima/blob/main/docs/FAQ.md#docker-socket-location)

引擎绑定按项目、连接器、引擎别名和已核实身份区分。引擎重建导致 ID 改变时，使用新别名登记。Docker Engine socket 保持在运行连接器的主机。中央仅接收容器状态、必要标识和归一化指标。

### Colima containerd

在同一份连接器配置中增加 `containerd_sources`。每个条目绑定一个 Colima profile 和 containerd namespace。运行 `colima ssh --profile dev -- cat /etc/machine-id`，核对来宾身份后写入 `machine_id`。如果 Colima 使用自定义的 `COLIMA_HOME`，填写 `colima_home` 的绝对路径。

```json
{
  "token_file": "/private/cloud-manager/agent-token",
  "containerd_sources": [
    {
      "name": "dev-containerd",
      "binary": "/opt/homebrew/bin/colima",
      "colima_profile": "dev",
      "machine_id": "<32 位小写十六进制的来宾 machine-id>",
      "namespace": "default",
      "projects": ["orders"],
      "containers": ["dev-registry"]
    }
  ]
}
```

连接器使用 Colima 的只读 nerdctl 查询，并在采集前后确认来宾身份。获准项目按 Compose 标签识别，独立容器按完整名称识别。来宾身份、namespace、原始容器 ID 和创建时间共同确定监控 ID。不同 runtime 的来源共用历史与查询接口，一个连接器最多登记 8 个来源。容器 CPU 与内存来自 nerdctl，网络速率使用 Linux 接口计数，且只统计可归属到容器的网络。 [Colima nerdctl 入口](https://github.com/abiosoft/colima/blob/main/skills/SKILL.md) · [nerdctl 查询](https://github.com/containerd/nerdctl/blob/main/docs/command-reference.md)

## 数据

清单支持按 Compose 项目、独立容器、状态和名称筛选。详情包括生命周期状态、健康检查、重启、OOM、退出代码和镜像摘要。使用量包含 CPU 毫核、内存工作集和可归因的网络收发速率。计数器重置、容器重启和共享网络栈时，速率样本留空。事件时间线源自连续的有效容器快照，记录发现、移除、状态、健康、重启和 OOM 变化。分钟用量和事件可查询最近七天，活动源在上报时清理过期记录。

## 诊断与告警

在已启用监控的源中设置 `"monitor_logs": true`。只有项目管理员可以申请指定容器当前实例的诊断，结果由申请者读取，五分钟后失效。连接器核验引擎、完整容器 ID、批准名单和实例启动时间，读取最多 100 行、64 KiB 的 stdout 和 stderr。containerd 源使用 nerdctl 可读的容器日志，例如以 `json-file` 驱动输出的独立容器与 Compose 服务。平台仅保留时间、级别和固定诊断代码。申请、回执和失败均有项目审计记录。

持续异常两分钟的容器进入统一项目告警。告警按连接器、引擎和完整容器 ID 去重，沿用项目的确认及通知渠道。引擎不可用或采集过期时保持当前告警，收到完整新快照后按恢复或移除结案。

## 验证

本地集成覆盖监控范围隔离、断连保留快照、同名替换、旧 ID 历史、日志租约和异常告警。准备隔离的 Docker Compose 服务及独立容器后，可将仅允许这两个容器的连接器配置路径设为 `CLOUD_MANAGER_LIVE_CONTAINER_PROFILE`。该配置需启用 `monitor_logs`，两个容器均输出包含 `starting` 的日志用于验证诊断分类。以下测试从真实引擎读取，启动测试连接器，将数据上报到独立 PostgreSQL 测试 schema，并从 API 申请和读取诊断结果。

```sh
CLOUD_MANAGER_TEST_DATABASE_URL="$CONTAINER_TEST_DSN" \
  CLOUD_MANAGER_LIVE_CONTAINER_PROFILE="$CONTAINER_TEST_PROFILE" \
  go -C reference/with-cloud-manager test -v ./app/integration/api -run '^TestAcceptanceLocalConnector$'
```

验证 Colima containerd 时，将配置路径设为 `CLOUD_MANAGER_LIVE_CONTAINERD_PROFILE`。可以同时设置两个来源配置。测试会等待独立容器与 Compose 服务各自的历史数据同时具备 CPU 与内存。Docker 的首个采样桶可能只有内存，计算 CPU 需要一段有效的计数器差值。

启用 `CLOUD_MANAGER_LIVE_CONTAINERD_ALERT=1` 前，先让隔离 Compose 服务的健康检查失败并保持运行。等待测试打印容器告警打开，再让该容器通过健康检查。测试核对持续两分钟的异常只产生一条告警，并由后续真实快照更新同一告警的恢复状态。
