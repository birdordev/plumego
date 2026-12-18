# Kiri 站点接入（实验性）

以 Kiri 0.3.3 的 Docker 兼容 API 为基线。站点工具与连接器须在同一主机、以能访问目标 Unix socket 的账号运行。中央服务不需要访问 socket。Windows 可实验性地通过 WSL2 桥接本机管道，尚未完成实机验收。先升级云管 API 和控制台，再升级连接器。无需数据库迁移。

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

在「容器管理 → 容器运维 → Docker」或「本地资源」查看盘点。引擎展示 Kiri 版本、休眠或只读状态、内存和 OOM 计数。符合域名规则的 Compose 服务展示推算的本机访问域名，未验证实际可达性。只在明确允许的容器名和 Kiri 标签同时匹配时列出开发环境。移除 containers 项即可停止观察独立开发环境。K3s 容器状态不代表集群就绪。工作负载盘点另按[自建 Kubernetes](../resources/kubernetes.md)配置可信 CA、专用采集账号、命名空间和锚点 UID。

写操作使用相同 socket 和实例 ID，分别登记[独立容器](container-lifecycle-console.md)、[镜像、网络和卷](docker-resource-console.md)及 [Compose 目录](compose-site-catalog.md)。单独配置可执行的 Docker Compose 二进制。不得把控制台和引擎 socket 暴露到公网。

## 控制台工作流

先选择项目和连接器。在侧栏切换支持站点的页面时会保留连接器，审批编号、证书来源和其他筛选条件只留在原页面。进入其他项目后重新核对站点。

| 入口 | 可用操作 |
| --- | --- |
| 基础设施 → 物理服务器、本地资源 | 查看 Linux 主机盘点、进入连接器详情 |
| 容器管理 → 容器运维、Kiri 运行时 | 查看引擎及其子资源，操作 Compose、容器、镜像、网络、卷，申请日志、终端及文件会话 |
| Kubernetes → 集群与节点、本地开发集群 | 查看集群、节点、工作负载及 K3s 状态，申请单节点集群启停与删除 |
| 应用管理 → 应用商店、Compose 部署、网站与 LNMP | 按站点模板查看适用目标，打开部署预检、网站流量和证书面板 |
| 应用管理 → Git 部署与回滚、应用预览 | 按[固定提交交付](project-release-console.md#从固定-git-提交提取单文件制品)登记发布版本，或在 Kiri 上单独申请限时构建预览 |
| 开发环境 → Linux 工作空间、环境模板、本地域名、临时公网分享 | 查看已授权开发机、下载动作配置样例、查看推算的域名、申请受保护的公网预览 |
| 数据与恢复 → 数据库管理、文件管理、备份与恢复 | 查看数据库与保护状态，按已授予的工作区权限操作文件，发起恢复预检 |

项目管理员可在环境模板中选择动作、填写模板名和目标，下载 JSON 后在站点修改路径、端口、时长及运行身份。下载本身不登记配置。各动作页面仅接受对应类型的计划，提交后沿操作编号打开审批和回执。历史面板对当前页结果按动作筛选，可翻页查看更早记录。

## 高权限操作的登记与审批

前三阶段通过上面的实例登记、资源盘点和现有 Docker 交付完成。第四至六阶段使用同一个[本地连接器](../inventory/local-connectors.md)的受审操作。默认没有登记任何动作。先按连接器文档设置身份和服务地址、应用已有迁移并运行持续采集。将以下顶层字段与前面的 `docker` 配置合并。

```json
{
  "token_file": "/Users/operator/cm/token",
  "operation_workers": 1,
  "operation_journal": "/Users/operator/cm/journal",
  "kiri_profiles": ["/Users/operator/cm/logs.json"]
}
```

提前创建专用目录和持久化日志目录，权限 0700。配置、连接器令牌、会话口令分别保存为权限 0600 的私有文件。每个配置文件授权一个固定动作，名称唯一，最多 32 份。使用专用账号，保护程序、目录及其父目录免受其他用户写入。修改登记清单后重启连接器。配置失效可能阻止采集。

例如在站点创建 `logs.json`。将程序改为实际绝对路径，`home` 指向受信账号的主目录。Kiri 数据目录由登记的 `/run/docker.sock` 所在路径推导。

```json
{
  "name": "web-logs",
  "version": "v1",
  "action": "logs",
  "target": "kiri-test-web-1",
  "binary": "/Applications/Kiri.app/Contents/MacOS/kiri",
  "docker": "/opt/homebrew/bin/docker",
  "home": "/Users/operator",
  "uid": 65532,
  "port": 18081,
  "seconds": 300,
  "password_file": "/Users/operator/cm/access"
}
```

为每次会话生成独立随机口令，使用安全渠道单独交付。下例只在文件不存在时写入。计划命令只读核验，输出供应用交付提交的请求 JSON。

```sh
(umask 077; set -C; openssl rand -hex 32 > /Users/operator/cm/access)
go run ./cmd/cloud-manager local-kiri plan /Users/operator/cm/connector.json web-logs logs-001
```

项目管理员可将输出提交到控制台，也可通过标准输入交给 `local-connectors request-operation TENANT PROJECT CONNECTOR`。由另一位审批人核对站点、动作、资源、版本、时长、端口、来源和摘要，再在控制台或通过 `review-operation` 批准。每次新操作使用新 ID。配置、引擎或容器基线变化后重新生成计划。会话占用连接器独占执行位置，长会话会延迟其他交付。回执丢失时仅核对完成日志，不重开会话。

### 第四阶段 · 容器工具

在站点本机访问示例的 `http://127.0.0.1:18081` 并输入口令。端口范围 1024 到 65535，会话时长 10 到 3600 秒。目标必须在允许的项目或容器清单内且正在运行。拒绝特权容器、宿主网络、Kiri 机器及集群节点。只授权可信容器，先排除敏感挂载和宿主 socket。切换动作时使用新的配置名称和版本。

| 动作 | 用法 |
| --- | --- |
| `logs` | 跟随日志，现场筛选和导出。日志可能包含敏感数据。 |
| `terminal` | 用指定非零 UID 运行交互式 /bin/sh，通过 Docker Exec 升级双向 PTY 流，支持调整行列和发送控制键。 |
| `files` | 增加 `"directory": "/tmp"`，列举目录、下载单个文件。 |
| `files-write` | 另允许在指定目录新建文件，不覆盖已有文件，单文件上限 4 MiB。 |

网页输出区可聚焦输入，自动按区域大小调整行列。网页按纯文本展示。需要全屏编辑器、ANSI 渲染和原生快捷键时，在同一站点的 macOS 或 Linux 终端执行 `python3 scripts/kiri-terminal.py 18081`，按提示输入口令。端口替换为 terminal 会话端口。退出后在站点页面结束授权。

日志和终端流有 16 MiB 输出限制。不要把工具页面经反向代理发布到公网。Compose 域名由站点解析，浏览器需自行信任站点证书，云管不会安装根证书。

### 第五阶段 · 开发机与 K3s

沿用示例中的 name、version、action、target、binary、docker 和 home，去掉其他字段，按下表补充。机器可能访问宿主家目录，集群需要高权限。仅在隔离开发站点授权，删除前另行备份数据。

| 动作 | 目标与附加字段 |
| --- | --- |
| `machine-create`、`machine-lease` | target 填机器短名如 dev，增加 `"distro": "ubuntu"`。后者另设 seconds，到期或取消后按容器 ID 回收并检查。 |
| `machine-start`、`machine-stop`、`machine-delete` | 使用同一短名，核对 machine-dev 的机器标签和实例基线。删除会连同匿名卷一起清理。 |
| `k3s-start`、`k3s-stop`、`k3s-delete` | target 固定为 kiri-k8s，调用 Kiri 的 k8s 子命令。 |

首次启动可仅核对节点容器。需要采集集群时，给 k3s-start 配置增加 `cluster_profile`，指向单独的 Kubernetes 私有来源配置。用站点管理工具预先配置专用只读服务账号、可信 CA 和命名空间锚点。端点要求 HTTPS、127.0.0.1 和与节点标签一致的显式端口，允许网段限定为 127.0.0.1/32。更新配置版本并重新生成计划。连接器核对节点和来源配置后采集，集群重建后须重新核对 UID 和证书。不会自动授予集群管理员权限。

### 第六阶段 · Git 预览与临时分享

仅使用经过审查的本地仓库及 Dockerfile。以下为独立的本地预览配置，替换提交号为真实的 40 位小写完整提交 ID。

```json
{
  "name": "web-preview",
  "version": "v1",
  "action": "preview",
  "target": "demo",
  "binary": "/Applications/Kiri.app/Contents/MacOS/kiri",
  "docker": "/opt/homebrew/bin/docker",
  "home": "/Users/operator",
  "git": "/usr/bin/git",
  "repository": "/Users/operator/src/demo",
  "commit": "0123456789abcdef0123456789abcdef01234567",
  "app_port": 8080,
  "port": 18082,
  "seconds": 600
}
```

构建使用 git archive，归档上限 64 MiB，传入 docker build --network=none。预览容器使用只读根目录、UID 65532、1 核、256 MiB 和 128 个进程的请求限额。镜像须能在这些条件下运行，在 app_port 监听并通过根路径 HTTP 检查。运行时网络仍可能访问外部服务。站点本机其他用户也可能访问回环端口。

需要公网预览时单独登记 `share`，增加 `password_file` 和 `link_file` 两个绝对路径。后者必须位于私有目录且事先不存在。审批通过后只将预览代理交给 Kiri 隧道，HTTPS 地址写入该文件。使用 HTTP Basic 用户 preview 和单独交付的随机口令。仅允许 GET 和 HEAD，最多 8 个并发、每次会话 3000 次请求，剥离认证头和 Cookie。公网隧道服务参与传输，禁止用于敏感资料。不会转发任意宿主端口。

正常到期和取消时关闭代理、停止隧道、移除本次链接文件并尝试清理临时容器和镜像。

## 中断恢复

macOS 和 Linux 上的 watch 连接器独占锁定已启用 Kiri 的执行日志目录。不要将其放在临时盘或与另一连接器共享。预览、分享和限时机器启动前写入私有 pending 记录。隧道进程由独立监护进程通过父进程管道监管。连接器意外退出后重新启动同一 watch 服务，使用原配置、原日志目录和原实例。启动时先核对配置与实例，再尝试清理，不自动重放。记录只用于回收，不代表操作成功。

机器创建后尚未持久化 ID 就断电、配置被移除、容器被替换、标签变化或引擎不可用时可能阻止启动。先停用连接器写入，检查隧道进程和链接、带 dev.plumego.preview 标签的容器、对应 cm-preview- 镜像及租用机器。核对站点身份和完整实例 ID 后仅清理本次残留，轮换口令，再对账。

## Windows 本机管道与 WSL2

仅适用于 Docker Context 给出本机 npipe 的情况。先在 PowerShell 用 `docker context inspect kiri` 确认管道短名，替换下例中的 NAME。Windows 与 WSL 内都要安装 Node.js，启用 WSL 互操作。Windows 端也可直接执行 `node scripts/kiri-site.mjs status '\\.\pipe\NAME'`。

在 WSL 的 Linux 文件系统内创建独立目录。桥接命令以前台方式运行，不开启 TCP 监听。

```sh
mkdir -p -m 700 "$HOME/kiri-bridge/run"
node scripts/kiri-pipe.mjs NAME "$HOME/kiri-bridge/run/docker.sock" '/mnt/c/Program Files/nodejs/node.exe'
```

另开 WSL 终端，用上面的 socket 执行 status、必要时 enroll，再用 WSL 中的 site-delivery 核验引擎身份。连接器、日志和私有配置始终保留在 WSL 内。不要复用 Windows 主机生成的实例 ID。桥接仅传输 Docker API，不能推导 Windows 端 Kiri CLI 的数据目录。未验证 CLI 与同一实例绑定前不要在桥接站点开启机器、K3s 或分享操作。

## 验收

```sh
node --test scripts/kiri-site.test.mjs
go test ./app/localruntime ./app/delivery -run '^TestKiri' -count=1
CMP_TEST_KIRI_SOCKET="$socket" CMP_TEST_KIRI_ID="$engine_id" go test ./app/localruntime -run '^TestLiveKiriBinding$' -count=1 -v
```

最后一条使用核验得到的 engine_id，仅读取引擎和 kiri-test 项目。缺少环境变量时会跳过。该测试不证明写操作可用。启用写入前在一次性站点验证预演、健康等待、重建、回滚、资源引用保护、拒绝派发和回执丢失后的只读核对。检查休眠、唤醒、升级和实例更换后的身份与采样。机器和 K3s 的回读测试使用受控替身。TestLiveKiriOperations 需要隔离站点、测试容器和 Git 样例，分享测试替换隧道程序，不会对公网发布。

### 一次性实例的真实写入验收

仅在隔离主机使用。设置 CMP_TEST_KIRI_LAB 为专用 HOME，socket 必须是其 .kiri/run/docker.sock。设置 CMP_TEST_KIRI_SOCKET、CMP_TEST_KIRI_ID、CMP_TEST_KIRI_BINARY 为该实例的 socket、核验后的完整引擎身份和 Kiri 程序绝对路径。准备属于 kiri-test 项目的运行中 Alpine 容器 kiri-test-web-1，需提供 /bin/sh、stty 和可写 /tmp。在专用 HOME 的 fixture 仓库中准备无敏感数据的 Dockerfile，应用在 8080 端口根路径只返回 cm-preview-ok，设置 CMP_TEST_KIRI_COMMIT 为该提交完整 ID。

```sh
go test -race ./app/localruntime -run '^TestLiveKiri(Binding|Operations|Crash)$' -v -count=1
```

Crash 会强杀测试子进程，验证替换实例保护、独占锁、重复恢复和真实容器及镜像消失。此项无法模拟物理断电。以下两组须分别授权，禁止在已有业务的主机上执行。第一组可能访问宿主家目录并启动特权节点，第二组会向第三方隧道服务发布测试应用。核对每项 PASS，跳过不算通过。失败时检查残留资源。

```sh
CMP_TEST_KIRI_PRIVILEGED_ID="$CMP_TEST_KIRI_ID" go test ./app/localruntime -run '^TestLiveKiriEnvironments$' -count=1 -timeout=20m -v
CMP_TEST_KIRI_PUBLIC_ID="$CMP_TEST_KIRI_ID" go test ./app/localruntime -run '^TestLiveKiriPublic$' -count=1 -timeout=5m -v
```
