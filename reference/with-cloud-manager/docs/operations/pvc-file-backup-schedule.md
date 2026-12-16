# PVC 文件级定期备份

按 [PVC 文件级备份与恢复](application-delivery.md#kubernetes-pvc-文件级备份与恢复) 准备只读挂载、限权账号和私有备份仓库。定期备份 profile 可省略 `backup_id`，以下保护计划每天在上海时区 02:00 生成一个恢复点。

```json
{
  "name": "app-data-daily",
  "timezone": "Asia/Shanghai",
  "at": "02:00",
  "missed": "latest",
  "source": "pvc-files",
  "source_profile": "/profile/pvc.json",
  "status_file": "/status/app-data-daily.json"
}
```

```sh
site-delivery protection-tick -schedule /profile/schedule.json
```

快照 ID 使用计划名及计划时区中的日期。不同源使用不同的计划名或仓库。同一时段重跑会核对集群 UID、命名空间、PVC 名称、PVC UID 和归档摘要，然后复用原快照。新时段创建快照时重新核验当前 Pod 的只读挂载及 PVC UID。

只读挂载约束传输容器，站点任务须在应用停写窗口调用计划。使用 Kubernetes CronJob 时，可设置 `concurrencyPolicy: Forbid`，将仓库及可选的状态文件保存在跨 Pod 的持久存储中。需要异地副本时配置 `transfer_profile`。仓库配额、留存和恢复审批沿用已有配置。 [Kubernetes 只读挂载](https://kubernetes.io/docs/concepts/storage/volumes/#read-only-mounts) · [CronJob 并发策略](https://kubernetes.io/docs/concepts/workloads/controllers/cron-jobs/#concurrency-policy)

2026-12-16 在隔离的单节点 k3s v1.34.11 上使用两个绑定的非 CSI PVC 验证。只读挂载首次备份后，修改源文件，再运行同一计划得到原快照。恢复到另一 PVC 后读回原始样本，源文件保留修改后的内容。将源改为可写挂载时拒绝备份。回归用例另覆盖 PVC UID 与集群 UID 变更、归档损坏和保护状态记录。

## 从异地副本取回

用备份回执中的 `snapshot.id` 和 `remote.manifest_sha256` 分别填写私有恢复配置的 `backup_id` 与 `manifest_sha256`。原回执遗失时，可先[发现并核验远端副本](remote-snapshot-catalog.md)。恢复配置还须填入原 PVC 身份、目标 PVC 身份和新目录。传输配置的 `repository` 和 `backup_id` 必须与恢复配置一致。仓库应预留归档所需空间，并使用专用的只读远端凭据。

```sh
site-delivery pvc-files-fetch -pvc-files /profile/recovery.json \
  -snapshot-transfer /profile/remote-fetch.json
```

取回命令在源 PVC 和原集群不可访问时仍能执行。它在下载前核对固定的清单摘要和原 PVC 身份，校验完整载荷后将归档发布到恢复仓库。重跑会验证已发布的本地归档。取回过程只写仓库，完成后可使用同一配置按[现有流程提交预检和恢复审批](application-delivery.md#pvc-文件级恢复审批与恢复目标)。

设置 `PLUMEGO_SNAPSHOT_RCLONE` 并运行 `go test ./app/delivery -run TestLiveEncryptedPVCFileFetch`，可用本地 S3、SFTP 和 WebDAV 服务复现加密上传、绑定身份取回、归档读回、错配拦截和本地载荷损坏检测。

## 双集群恢复演练

在可启动特权容器的 Linux Docker 或 Colima 环境，从仓库根目录运行以下命令。需安装 Go 1.26 和 Python 3.9 或更新版本。使用默认 Linux Docker 时省略 `DOCKER_CONTEXT=colima`。脚本通过 k3s 容器内的客户端操作临时集群。 [K3s CLI](https://docs.k3s.io/cli)

```sh
DOCKER_CONTEXT=colima bash reference/with-cloud-manager/scripts/pvc-offsite/run.sh
```

演练创建两个单节点 k3s 集群、独立 PostgreSQL、加密 WebDAV 副本和两个私有备份仓库。源集群从只读非 CSI PVC 执行保护计划，并验证同一时段重跑沿用原副本。脚本确认源集群停机后才从异地副本取回，核对两次取回的回执一致、目标卷在审批前为空。真实连接器和 API 执行独立审批及恢复。首次回执上报失败后，测试移走目标侧取回的本地归档，再凭目标 PVC 上的回执和业务样本只读对账。最后从目标 PVC 独立读回原业务文件、目标 UID 和 RPO／RTO 实测结果。

已完成的恢复可在本地归档退出保留窗口后补报回执。保留站点配置、目标 PVC、恢复目录中的回执和业务样本。连接器对账时仍核对原审批、目标 PVC 身份和样本摘要。发起新恢复时仍须重新取得并验证归档。

脚本只清理本次创建的容器、网桥和临时目录。镜像可复用。演练用于验证跨集群数据及审批链路，生产机房的网络、存储性能和实测恢复目标需按目标环境验收。

2026-12-16 在 Colima 的两套 k3s v1.34.11 集群上通过。源集群停机后才执行目标侧取回及审批恢复，首次恢复回执丢失后完成只读对账。独立读回匹配原样本和目标卷 UID，该次小文件演练记录 RPO 4,948 毫秒、RTO 24,983 毫秒。

随后在同版本双集群重跑，首次上报失败后移走目标侧本地归档。恢复预检目录不再接受该归档，原操作仍凭目标卷证据完成只读对账。此次记录 RPO 9,234 毫秒、RTO 29,622 毫秒。

后续同日复验了第 2 版完整目录摘要。源集群停机后，目标从加密 WebDAV 取回恢复点。首次回执丢失后移走目标侧源归档，连接器仍可从 PVC 只读核对完整目录并补报。向恢复目录加入样本之外的文件时，对账被拒绝。移除新增文件后返回同一回执。该次演练记录 RPO 7,939 毫秒、RTO 28,619 毫秒。
