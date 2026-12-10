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
