# 站点文件隔离和审查导出

在 Linux 或 macOS 上，由站点操作人员确认文件路径和 SHA-256 后执行。先暂停可能写入这些文件的站点进程与发布任务。隔离范围沿用完整性配置中显式列出的文件及递归目录中的文件。目录、符号链接、多个硬链接的文件、跨挂载文件及超过 128 MiB 的文件会被拒绝。

站点根目录与隔离库须是同一挂载中同一个父目录下的不同子目录。隔离库、公共父目录和站点内的路径父目录均须为执行账户所有且权限为 `0700` 或更严格。待隔离文件也须属于执行账户，且组和其他账户无写权限。审查目录另行准备，为同一账户所有，权限为 `0700`，位于站点根与隔离库之外。隔离库和审查目录均应排除在 Web 服务发布范围外。

## 执行和回读

```sh
site-delivery integrity-quarantine \
  -integrity "$integrity_profile" -quarantine-root "$vault" \
  -id incident-001 -path public/review.bin -revision "$expected_sha256"

site-delivery integrity-quarantine-status \
  -integrity "$integrity_profile" -quarantine-root "$vault" -id incident-001
```

使用不同操作 ID 处置不同文件。命令先核对摘要及文件身份，写入回执后在同一挂载内移动文件。隔离文件权限收紧为 `0600`，原权限保留在回执中。封存后写入完成标记。状态含义如下。

| 状态 | 含义 |
| --- | --- |
| `prepared` | 已写回执，尚未确认文件移动 |
| `staged` | 已找到对应文件，尚未确认隔离完成 |
| `isolated` | 已封存，原路径未发现文件 |
| `source_present` | 已封存，原路径又出现文件。重试不会移动该文件 |
| `unverified` | 隔离库文件缺失、摘要变化或文件身份不符 |

响应丢失时先回读状态，再用相同 ID、路径和摘要重试。若文件已封存，即使隔离文件后来被删除，也不能用同一 ID 再移动站点文件。保留回执和完成标记用于审计。

## 导出到审查目录

```sh
site-delivery integrity-quarantine-export \
  -integrity "$integrity_profile" -quarantine-root "$vault" \
  -id incident-001 -destination "$review_directory"
```

导出会再次验证封存标记、文件身份和摘要，在审查目录中生成 `incident-001.payload`，权限为 `0600`。同名不同内容会导致导出失败。隔离库中的证据保持可回读。生产恢复通过已审核的站点版本发布。

## 项目审批与连接器执行

为连接器配置一个仅运行账户可读的审批配置，并将路径加入连接器的 `site_quarantine_profiles`。连接器须启用 `operation_workers` 和私有的 `operation_journal`。

```json
{
  "name": "website",
  "version": "v1",
  "tenant": "tenant-a",
  "project": "web-prod",
  "connector": "site-east",
  "integrity_profile": "/srv/site-audit/integrity.json",
  "vault": "/srv/private-sites/review-vault"
}
```

在站点用已审核的相对文件路径和内容摘要生成计划。计划包含租户、项目、连接器、站点目标、文件相对路径、内容摘要和绑定文件版本的摘要。绝对路径和文件内容留在站点。

```sh
umask 077
site-delivery integrity-quarantine-plan \
  -quarantine-approval "$approval_profile" -id incident-002 \
  -path public/review.bin -revision "$expected_sha256" > "$operation_plan"
```

项目管理员在该连接器的「应用交付」导入计划，独立审批人审核后，连接器通过目标租约领取。写入前重新核对文件身份和摘要，并检查当前授权。即使替换文件内容相同，旧计划也无法移除新文件。重新审核时应重新现场出具计划并使用新的操作 ID。

若移动完成后的回执丢失，连接器只读核对封存标记、原路径和隔离证据，验证成功后补记回执。若断电发生在文件移动和封存之间，现场人员可针对已存在的隔离载荷，用同一 ID、路径和摘要执行本地 `integrity-quarantine` 完成封存，然后由连接器继续对账。尚未移动的审批记录不能通过此本地重试绕过租约。

项目告警维护完整性结果。处置计划由人员核对并提交。
