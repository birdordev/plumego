# 站点文件写入权限

先应用迁移 `0440_local_workspace_write_actions`，再升级 API 与控制台。升级站点连接器后，可以在每个工作区的私有配置中用 `write_actions` 明确允许哪些写入操作。配置示例只开放上传和创建 ZIP。

```json
{
  "name": "site-files",
  "profile": "/etc/plumego/site-files.json",
  "edit_key_file": "/etc/plumego/site-files.pem",
  "write_actions": ["upload", "archive"]
}
```

可选动作包括 `edit`（编辑文本）、`upload`（上传新文件）、`copy`（复制）、`move`（移动或重命名）、`archive`（创建 ZIP）、`extract`（解压 ZIP）、`trash`（移入回收站）及 `restore`（恢复回收的文件）。只有 `edit` 和 `upload` 使用 `edit_key_file`，两者可以独立授权。空数组将该工作区设为只读。启用写入须保留现有的操作 worker 和日志配置。

采用动作列表时，从该工作区配置中移除旧版 `allow_*` 开关。省略动作列表时，原有开关继续生效。需要撤回权限时，更新连接器配置并重新启动，等工作区目录更新后再核对操作。平台在提交、独立审批和站点写入授权时核对当前动作，连接器也会在执行前检查本地配置。撤回期间，尚未获得写入授权的相关审批无法执行。已授权的操作仍按原操作单核对现场结果。

项目管理员可继续浏览、下载和查看操作记录。控制台按工作区权限显示写入入口。恢复要求同一工作区当前允许 `restore`，且能核对原回收回执。工作区权限变更不影响已有回收记录。
