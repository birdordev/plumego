# 站外备份发现与校验

上传回执遗失或接手已有仓库时，可通过同一套加密目录配置找回恢复点。发现和校验复用 `snapshot-upload` 的私有 rclone 配置，支持 S3、SFTP 和 WebDAV。配置只需要远端连接字段和独占的 `prefix`。省略 `repository` 可直接在管理节点执行。

```sh
site-delivery snapshot-remote-list -snapshot-transfer "$discovery_profile"
site-delivery snapshot-remote-verify -snapshot-transfer "$selected_profile" -manifest-sha256 "$digest"
```

发现命令设置了 `backup_id` 时只列该备份编号。省略时扫描当前前缀，最多处理 256 组备份编号与清单摘要，清单按创建时间由近及远排列。超过上限时，改用具体备份编号或较窄的前缀重新查询。只有已发布清单的候选才会出现在结果中。

| 发现状态 | 含义 |
| --- | --- |
| `payload_listed` | 清单结构和 SHA-256 已通过校验，远端目录包含载荷对象 |
| `payload_missing` | 清单已通过校验，目录查询未找到对应载荷 |
| `manifest_unverified` | 清单无法读取、内容与摘要不符或格式无效 |

校验命令要求明确的 `backup_id` 和发现结果中的 `manifest_sha256`。它顺序读取全部载荷、核对字节数和 SHA-256，并返回独立的校验回执。发现与校验均为只读，故障排查时可使用仅具备列出和读取权限的仓库配置。校验会消耗完整载荷对应的流量。业务数据恢复还需执行 `snapshot-fetch` 和适用的恢复命令，并完成业务读回。

真实协议测试可设置 `PLUMEGO_SNAPSHOT_RCLONE` 为 rclone 二进制的绝对路径，再运行 `go test ./app/delivery -run TestLiveEncryptedSnapshotCatalog`。测试在本机回环地址启动带认证的 S3、SFTP 和 WebDAV 服务，覆盖发现、校验、取回，以及未发布载荷、相同长度的载荷损坏、对象缺失和清单损坏。
