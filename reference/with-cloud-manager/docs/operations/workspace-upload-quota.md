# 站点文件的项目上传配额

应用迁移 `0428_local_workspace_upload_quota` 后升级 API 和控制台。项目管理员在「本地资源 → 站点文件 → 项目上传配额」查看和修改配额。项目内的全部站点连接器共用同一份配额。[仅登记清单的排队文件](workspace-upload-batch.md#批量排队)有独立数量限制，开始传输时才计入会话数和预留字节数。

默认上限为四份有效上传和 256 MiB 预留空间。管理员可在默认上限内调整两项限制。任一项设为零会暂停新上传，已有上传仍可续传、取消或提交审批。即使下调后的限制低于当前占用，系统仍保留已预留的会话。已过期或进入终态的上传在密文清理后释放预留。 [控制台文件上传](application-delivery.md#控制台文件上传)

配置读写通过 `GET` 和 `PUT /v1/tenants/:tenant/projects/:project/file-workspace-upload-quota`。修改时提交当前的 `revision`、会话上限 `session_limit` 和字节上限 `byte_limit`。收到 `409` 时重新读取配额再提交。配额变化记录在项目审计中，事件为 `workspace_upload_quota_changed`。
