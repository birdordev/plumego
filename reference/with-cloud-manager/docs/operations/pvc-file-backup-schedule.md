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
