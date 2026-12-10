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
