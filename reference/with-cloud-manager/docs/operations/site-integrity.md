# 站点文件与目录完整性

在 Linux 或 macOS 上，可用 `integrity-baseline` 为受管站点保存一份已审核版本的文件与目录清单，再定期使用 `integrity-check` 只读检查。基线和配置应存放在站点进程无写权限的私有目录。基线使用新文件名发布，已有同名基线会保留。

```json
{
  "root": "/srv/site/private",
  "baseline": "/srv/site-audit/release-2026-12.json",
  "paths": ["config/site.json"],
  "directories": ["public", "templates"]
}
```

`paths` 逐个检查明确列出的文件，已有配置及基线继续可用。`directories` 递归检查相对路径下的常规文件和子目录，也包含隐藏文件和空目录。各范围必须互不重叠。站点根目录和配置的树根上级目录须为私有目录，树内目录须禁止组或其他用户写入。目录检查拒绝符号链接、特殊文件及跨挂载内容，以免将无法确认的结果当作干净。

```sh
site-delivery integrity-baseline -integrity "$integrity_profile"
site-delivery integrity-check -integrity "$integrity_profile"
```

检查会比较文件内容摘要、大小和权限。目录自身比较权限，目录内的新增和移除逐项报告。偏差会输出 JSON 并以非零状态退出。配置范围采用以下上限。

| 范围 | 上限 |
| --- | --- |
| 明确列出的文件 | 128 |
| 递归目录范围 | 16 |
| 所有递归范围合计 | 1,024 项，读取文件内容最多 512 MiB |
| 单个文件 | 128 MiB |

遇到目录权限异常、文件类型异常、正在变化的目录或超过上限时，检查以 `unverified` 标记对应树根。请先定位原因，再重新检查。完整性检查面向站点发布内容，告警可由调用该命令的站点任务接收，在站点主机可运行恶意内容检测，并对审核确认的文件执行隔离。 [恶意内容扫描](site-malware-scan.md) · [文件隔离和审查导出](site-file-quarantine.md)

## 项目告警

升级控制台、API、告警控制器和站点连接器，应用迁移 `0445_local_site_integrity_alerts`。在连接器的 `watch` 配置中添加以下字段，继续使用常规的连接器令牌文件。

```json
{
  "site_integrity_sources": [
    {"name": "website-public", "profile": "/srv/site-audit/integrity.json"}
  ]
}
```

每个连接器最多配置 16 个名称独立的检查，约每分钟运行一次。连接器只上报检查名称、观测时间及是否发现偏差或无法验证。路径、摘要和文件内容留在站点。项目管理员可将 `site_integrity_drift` 和 `site_integrity_unverified` 加入通知组，通过现有渠道接收触发和恢复事件。

重复与乱序的观测不会触发新告警。存在不可验证范围时，已有偏差告警保持打开。完整检查恢复后，无法验证告警关闭。只有完整且无偏差的检查才会关闭偏差告警。撤销连接器后，告警控制器会将未关闭的相关告警记录为监控结束。
