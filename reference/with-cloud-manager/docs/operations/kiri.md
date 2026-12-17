# Kiri 站点接入（实验性）

以 Kiri 0.3.3 的 Docker 兼容 API 为基线。站点工具与连接器须在同一主机、以能访问目标 Unix socket 的账号运行。中央服务不需要访问 socket。Windows 原生命名管道尚未适配。先升级云管 API 和控制台，再升级连接器。无需数据库迁移。

## 登记与核验

在云管模块目录执行。准备 Node.js 22.12 或更高版本、Docker CLI、Go 和已启动的 Kiri。用 `docker context inspect kiri` 核对实际 Unix socket 绝对路径。示例使用默认位置。脚本不会更改用户的 Docker Context。

```sh
socket="$HOME/.kiri/run/docker.sock"
node scripts/kiri-site.mjs status "$socket"
```

未登记时 `status` 返回非零退出码。仅在受信的目标引擎首次登记时执行以下命令中的一种。普通登记创建本地空卷 `plumego-kiri-identity`，写入随机实例标签，拒绝覆盖已有卷。

```sh
node scripts/kiri-site.mjs enroll "$socket"
```

需要为独立容器启用 CPU 和内存限额时，首次登记改用下列命令。将 `image` 设为站点已审核的本地镜像完整 ID，格式为 `sha256:` 加 64 位小写十六进制。镜像须提供 /bin/sh 和 cat。脚本会运行一个禁网、只读根文件系统的临时容器，检查 cgroup v2 的 cpu.max 和 memory.max，确认 0.5 核和 128 MiB 限额后才登记。探测不会拉取镜像。

```sh
node scripts/kiri-site.mjs enroll "$socket" "$image"
```

核验目标实例。

```sh
go run ./cmd/site-delivery container-engine-id -engine-runtime kiri -engine-socket "$socket"
```

配置使用返回的完整 `engine_id`。Kiri 原始 ID 恒为 `kiri`，不能用于授权。云管根据执行主机名、卷创建时间和实例标签生成绑定。主机名变更、标记丢失或重建会使旧配置失效。不得把该卷用于业务、清理或迁移。复制整个数据目录并沿用主机名可能复制身份，克隆站点必须隔离并重新登记。具有引擎写权限的人员能够操纵标签，须限制 socket 访问。探测结果仅说明该版本在登记时的样本，升级后不再接受旧版限额证明。需重新登记时先停用写入、处理在途审批、确认目标和标记卷归属，再由站点管理员更换标记并按新身份登记、重新预检。不要沿用旧审批。

## 连接器配置

将以下片段并入私有配置，替换路径和身份。使用 Docker 协议，运行时配置仍填写 `docker`。站点身份命令支持 `kiri` 参数以拒绝误连普通 Docker。先仅启用观察。

```json
{
  "docker": {
    "name": "dev-kiri",
    "runtime": "docker",
    "socket": "/Users/operator/.kiri/run/docker.sock",
    "engine_id": "<站点核验命令返回的完整值>",
    "projects": ["kiri-test"],
    "collect_stats": true,
    "monitor_containers": true,
    "monitor_logs": false,
    "containers": ["machine-dev", "kiri-k8s"]
  }
}
```

在「资源 → 容器运维 → Docker」或「本地资源」查看盘点。引擎展示 Kiri 版本、休眠或只读状态、内存和 OOM 计数。符合域名规则的 Compose 服务展示推算的本机访问域名，未验证实际可达性。只在明确允许的容器名和 Kiri 标签同时匹配时列出开发环境。移除 containers 项即可停止观察独立开发环境。K3s 容器状态不代表集群就绪。工作负载盘点另按[自建 Kubernetes](../resources/kubernetes.md)配置可信 CA、专用采集账号、命名空间和锚点 UID。

写操作使用相同 socket 和实例 ID，分别登记[独立容器](container-lifecycle-console.md)、[镜像、网络和卷](docker-resource-console.md)及 [Compose 目录](compose-site-catalog.md)。单独配置可执行的 Docker Compose 二进制。不得把控制台和引擎 socket 暴露到公网。

## 验收

```sh
node --test scripts/kiri-site.test.mjs
go test ./app/localruntime ./app/delivery -run '^TestKiri' -count=1
CMP_TEST_KIRI_SOCKET="$socket" CMP_TEST_KIRI_ID="$engine_id" go test ./app/localruntime -run '^TestLiveKiriBinding$' -count=1 -v
```

最后一条使用核验得到的 engine_id，仅读取引擎和 kiri-test 项目。缺少环境变量时会跳过。该测试不证明写操作可用。启用写入前在一次性站点验证预演、健康等待、重建、回滚、资源引用保护、拒绝派发和回执丢失后的只读核对。检查休眠、唤醒、升级和实例更换后的身份与采样。机器、集群创建和公网分享不属于本页的登记操作。
