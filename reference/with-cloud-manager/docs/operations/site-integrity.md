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

遇到目录权限异常、文件类型异常、正在变化的目录或超过上限时，检查以 `unverified` 标记对应树根。请先定位原因，再重新检查。完整性检查面向站点发布内容，告警可由调用该命令的站点任务接收，文件隔离和生产恢复仍走各自的运维流程。
