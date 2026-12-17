# Redis 与 Valkey 多段 AOF 离线采集

在安装了 `site-delivery` 的 Linux 或 macOS 上执行。先停止业务写入，确认所有主分片已完成持久化，再从同一恢复点的停机目录或一致性快照取得各分片的 `appendonlydir`。使用独立私有副本，目录权限 0700，普通文件权限 0600。保留原实例权限与所有权。此命令不连接在线实例、不触发重写，也不能证明多个独立快照属于同一业务时点。

## 输入

将下例中的镜像替换为源实例的实际镜像摘要。配置文件仅限执行账号访问，使用绝对路径。单实例省略 `slots`。集群需为每个主分片填写独立目录和实际槽位，所有闭区间恰好覆盖 0 至 16383。只登记归档分片，勿将副本作为另一主分片。恢复至隔离集群需至少三个主分片。

```json
{
  "recovery_point": "orders-20261217",
  "engine": "redis",
  "image": "redis@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "max_bytes": 1073741824,
  "shards": [
    {"name": "primary", "directory": "/srv/frozen/orders/appendonlydir"}
  ]
}
```

Valkey 使用 `"engine": "valkey"` 和相应镜像摘要。采集输入不填 `manifest_sha256` 和 `files`。每个分片读取默认的 `appendonly.aof.manifest` 和其中列出的活动基础文件、增量文件。未列出的文件不入备份。最多 32 个分片，每个分片最多 128 个活动文件，单份清单最多 32 KiB，合计原始文件与清单受 `max_bytes` 限制，上限 1 TiB。生成的恢复配置须在 64 KiB 内。

## 采集和回读

目标目录必须尚不存在，其父目录限执行账号访问。将以下变量设为绝对路径。

```sh
site-delivery cache-aof-backup -cache-aof "$source_profile" -destination "$backup"
site-delivery cache-aof-stage-restore -cache-aof "$backup/restore.json" -destination "$fresh"
```

采集先流式计算 SHA-256，再按恢复时的校验规则重新读取并复制全部分片。发布前核对目录、清单和文件身份、大小、权限和修改时间。分片缺失、校验失败、文件替换或超限均阻止整批发布。保留标准输出的回执作为独立核验依据。若发布后同步目录失败，先核对目标和回执，避免覆盖现有恢复点。

备份目录内的 `restore.json` 只引用备份内的绝对路径。异地复制后需在受信环境按新位置更新各分片的 `directory`，并与独立保管的回执核对摘要。制品和配置均需私有存放，回执本身不包含源路径或键值。采集不解析 AOF 命令，摘要只能证明文件内容一致。恢复时使用同一版本的隔离实例，关闭截断容错并验证键数、类型、值和绝对过期时间。

需要执行审批、分片拓扑重建与路由读回时，沿用[多段 AOF 恢复](application-delivery.md#redis-和-valkey-的多段-aof-恢复)的审批配置。采集生成的配置不包含执行权限或目标绑定。
