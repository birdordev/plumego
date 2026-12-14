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

## 限制允许的路径

应用迁移 `0441_local_workspace_write_paths`，升级 API、控制台和站点连接器，再为工作区配置 `write_paths`。动作列表中的每项动作都需要对应的路径规则。每组最多 16 条，路径相对于工作区根目录，区分大小写。写入目标须位于指定路径或其下级目录，点号 `.` 代表整个工作区。移动、复制、创建 ZIP 和解压还须声明 `sources`。

```json
{
  "name": "site-files",
  "profile": "/etc/plumego/site-files.json",
  "edit_key_file": "/etc/plumego/site-files.pem",
  "write_actions": ["upload", "move", "archive", "extract"],
  "write_paths": {
    "upload": {"targets": ["incoming"]},
    "move": {"sources": ["incoming"], "targets": ["published"]},
    "archive": {"sources": ["published"], "targets": ["backups"]},
    "extract": {"sources": ["backups"], "targets": ["restored"]}
  }
}
```

归档核对所有待打包文件。解压核对 ZIP 文件和新建目标目录，并沿用工作区的归档成员校验。批量复制、移动和回收在任何单项越界时整体拒绝。提交、审批和写入授权都检查站点最近上报的策略。缩小范围后，越界操作无法获取新的写入授权。

## 限制浏览、预览和下载

应用迁移 `0442_local_workspace_read_paths`，再升级 API、控制台和站点连接器。可为项目管理员设置工作区的 `read_paths`，最多 16 条工作区相对路径。省略时使用原有浏览权限。空数组关闭该工作区的浏览、预览、摘要和下载。点号 `.` 表示整个已登记的工作区。

```json
{
  "name": "site-files",
  "profile": "/etc/plumego/site-files.json",
  "read_paths": ["published", "README.txt"]
}
```

允许路径的祖先目录可用于导航，列表只显示通往允许路径的目录和允许的文件。筛选和分页仅使用可见条目。需要读取旧文件内容的写操作也使用读取范围校验，复制、移动、打包和解压核对来源，编辑、回收和恢复核对相关文件。上传新文件仍可使用单独授权的写入目标。

修改连接器配置并重启后，以平台最新收到的范围为准。范围变更会使旧读取任务和服务端暂存的分段失效。续传时重新核对目标和当前范围，之前已下载到浏览器或磁盘的内容由该会话或用户保管。
