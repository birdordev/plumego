# Docker 容器监控

项目连接器可以同时采集多个 Docker 引擎。Compose 容器按批准的项目筛选，独立容器按完整名称筛选。运行 Docker 后端的 Colima profile 使用其专用 Docker Unix socket，容器仍按 Docker 的完整对象 ID 跟踪。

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

## 数据

清单支持按 Compose 项目、独立容器、状态和名称筛选。详情包括生命周期状态、健康检查、重启、OOM、退出原因和镜像摘要。使用量包含 CPU 毫核、内存工作集和可归因的网络收发速率。计数器重置、容器重启和共享网络地址时，速率样本留空。事件时间线由连续的有效容器快照投影，记录发现、移除、状态、健康、重启和 OOM 变化。按分钟存储的用量和状态事件保留七天。

## 诊断与告警

在已启用监控的源中设置 `"monitor_logs": true`。只有项目管理员可以申请指定 Docker 容器当前实例的诊断，结果由申请者读取，五分钟后失效。连接器核验引擎、完整容器 ID、批准名单和实例启动时间，读取最多 100 行、64 KiB 的 stdout 和 stderr。平台仅保留时间、级别和固定诊断代码。申请、回执和失败均有项目审计记录。

持续异常两分钟的容器进入统一项目告警。告警按连接器、引擎和完整容器 ID 去重，沿用项目的确认及通知渠道。引擎不可用或采集过期时保持当前告警，收到完整新快照后按恢复或移除结案。
