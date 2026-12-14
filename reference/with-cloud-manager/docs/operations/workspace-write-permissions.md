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

## 按项目成员与组授权读取

部署迁移 `0443_local_workspace_read_members`，然后升级 API、控制台和站点连接器。在连接器私有配置内定义命名组，并对指定工作区选择直接成员、组或两者。组只在该连接器内生效，成员使用平台项目成员列表中的主体 ID。下例授权 `alice`、`bob` 和 `ops-lead` 读取 `published`。

```json
{
  "token_file": "/etc/cloud-manager/connector.token",
  "workspace_groups": {"site-review": ["alice", "bob"]},
  "workspaces": [{
    "name": "website",
    "profile": "/etc/cloud-manager/workspace.json",
    "read_members": {"groups": ["site-review"], "principals": ["ops-lead"]},
    "read_paths": ["published"]
  }]
}
```

成员先要具备有效的项目查看权限。显式设置 `read_members` 后，读取清单对项目管理员同样生效。空对象关闭该工作区的读取权限，省略字段时由项目管理员读取。每个连接器最多配置 32 个组，每个组和单个工作区展开后的成员清单各限 64 人。浏览器只收到当前用户有权查看的工作区信息。编辑、上传、回收站、写入历史和操作审批继续由原有角色与动作策略控制。

修改私有配置后重启该站点连接器，确认新配置已上报。成员清单发生变化时，API 会清理受影响的读取任务与结果，恢复授权后需要重新请求。项目成员撤权也会阻止领取、提交回执与查询结果。已经下载到用户设备的文件仍由用户保管。

## 委托写入和审批

应用迁移 `0444_local_workspace_write_members`，升级 API 和站点连接器后，在工作区配置中加入 `write_members` 和 `review_members`。这两个字段复用 `read_members` 的主体和组选择格式。写入者须是有效的项目操作员或管理员，审批者须是另一名有效的项目审批员。两份名单分别判断。字段省略时，写入仍限项目管理员，审批仍限项目审批员。设置空对象则关闭对应权限。

提交、上传会话续传、独立审批以及连接器取得写入许可时都检查当前名单。连接器上报变更后，被移除的成员无法继续执行尚未授权写入的操作。项目管理员可以取消操作，已经发出的写入许可由原有回执和对账流程收尾。若随后恢复成员权限，仍处在有效租约和审批时限内的操作可按当前策略重新验证。读取权限、动作权限、源路径、目标路径和现场证据仍各自校验。浏览器根据当前调用者权限显示工作区动作，成员和组清单仅用于连接器与 API。

编辑、回收、移动、复制、归档和解压依赖已有文件，执行这些动作还需要工作区的读取权限。只写工作区可以配置为收件目录，提供上传入口。
