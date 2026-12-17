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

## 联合恢复点迁移

将活动联合恢复点导出为一个 `site-recovery-bundle` 快照。Compose 包含站点文件和数据库制品，原生 LNMP 包还包含与同一恢复点绑定的站点配置。原始恢复点摘要和成员清单摘要随包保存。导出按仓库配额计算，归档载荷上限为 64 GiB。

```sh
site-delivery site-recovery-bundle-export -repository "$source_repository" \
  -id "$point_id" -manifest-sha256 "$point_sha" -backup-id "$bundle_id"
site-delivery snapshot-upload -snapshot-transfer "$source_transfer"
site-delivery snapshot-remote-verify -snapshot-transfer "$remote_transfer" -manifest-sha256 "$bundle_sha"
site-delivery snapshot-fetch -snapshot-transfer "$target_transfer" -manifest-sha256 "$bundle_sha"
site-delivery site-recovery-bundle-import -repository "$target_repository" \
  -id "$bundle_id" -manifest-sha256 "$bundle_sha"
site-delivery site-recovery-point-verify -repository "$target_repository" \
  -id "$point_id" -manifest-sha256 "$point_sha"
```

三个传输配置的 `backup_id` 均使用 `bundle_id`。其中 `bundle_sha` 使用导出回执的 `manifest_sha256`，用于验证站外快照。单独保留原恢复点的 `point_sha`，用于后续读回及审批。目标私有仓库应预留恢复包及解包后各成员所需的配额。

导入在仓库锁内验证完整恢复包、原始成员摘要及载荷，全部通过后才登记原恢复点。重试可复用完全一致的成员。同名异内容快照或恢复点、已退役的同名恢复点均会拒绝导入。已登记的成员继续受仓库保留保护。取得恢复点后，按目标站点的隔离条件发起新的联合恢复预检和审批。

设置 `PLUMEGO_SNAPSHOT_RCLONE` 并运行 `go test ./app/delivery -run TestLiveEncryptedSiteRecoveryBundle`，可在隔离的 S3、SFTP、WebDAV 服务上验证加密上传、独立仓库取回和原恢复点核验。

### 定时复制联合恢复点

在 `protection-tick` 的计划中设置 `source: "site-recovery-bundle"`。把 `source_profile` 指向执行账号独享的 JSON 文件，并按需引用现有的 `transfer_profile`。

```json
{
  "repository": "/srv/backup/sites",
  "site": "web-site",
  "mode": "compose",
  "source_identity": "填写原数据库快照的 engine_id",
  "max_age_minutes": 180
}
```

Compose 的 `source_identity` 取自恢复点的 `database.manifest.engine_id`。原生 LNMP 使用 `mode: "native-lnmp"`，来源身份取自 `native_lnmp.host_sha256`。每个时段选择符合站点和来源身份的活动恢复点。取数窗口须截至计划时刻，窗口开始时间须落在 `max_age_minutes` 内，允许范围为 1 至 43,200 分钟。符合条件时取窗口结束时间最近的一项。定时任务从执行时已登记的恢复点中选择。缺少合格恢复点时命令返回错误，可由站点定时器记录并按计划策略重试。

每个时段生成独立的恢复包，回执包含原恢复点编号、摘要及取数窗口。同一时段重试会核对并沿用已生成的恢复包，即使已登记更新的恢复点或原恢复点已归档。站外清单或载荷缺失时，可用原包补齐。每份恢复包都计入仓库配额，保留策略可按站点和数据库来源控制副本数量。

设置 `PLUMEGO_SNAPSHOT_RCLONE` 并运行 `go test ./app/delivery -run TestLiveScheduledSiteRecoveryBundle`，可在隔离的 S3、SFTP、WebDAV 服务上验证定时打包、原恢复点归档、同一时段补传和异地还原。

## 站外保留与回收

为一个独占远端前缀指定执行节点。上传和保留使用同一个私有本地 `repository` 作为协调目录，并在该前缀的传输配置中设置 `remote_retention: true`。保留配置省略 `backup_id`，以便按整个前缀计算保留范围。上传配置继续指定备份 ID。两个流程沿用本地仓库锁。访问同一前缀的上传和回收都应通过这个协调节点执行。预览账号需要列出和读取权限，执行账号还需要写入标记和删除指定对象的权限。

```json
{
  "retain_days": 30,
  "retain_last": 2,
  "retain_weekly": 8,
  "retain_monthly": 12,
  "protected": [
    {"id": "release-backup", "manifest_sha256": "填写该恢复点的清单摘要"}
  ]
}
```

`retain_days` 是按 UTC 日期计算的保护窗口，`retain_last` 是每组最少保留的已验证恢复点数，两项都至少为 1。按引擎、源实例、数据源、数据库和镜像分组。策略显式保护的摘要，以及本地恢复点记录引用的备份编号，会额外保留。孤立载荷、损坏清单和无法通过载荷校验的制品列入 `unverified`，保留供人工核查。每个前缀最多处理 256 组备份编号与清单摘要，超出上限会停止预览和回收。请按站点或业务划分前缀，并在达到上限前执行保留。预览要读回候选载荷以核对字节数和摘要，可能产生较多站外流量。

### 保护项核对

`protected` 中的每个编号和清单摘要必须对应一份可完整读回、尚未开始退役的远端制品。相同编号下的不同摘要不能相互替代。编号不存在、摘要不符、载荷损坏或存在退役标记时，预览会在 `unresolved_protected` 列出无法核实的保护项。所有保护项都通过时省略该字段。

站外回收还会读取本地协调仓库 `.snapshot-policy.json` 的 `protected`、活动站点联合恢复点的成员清单及项目数据保护标记。预览中的 `repository_protected` 列出在当前远端前缀发现同编号对象的本地保护项。该编号下所有摘要都暂停回收，只有完整读回指定摘要才算核验通过。摘要错配、损坏或正在退役时，指定摘要列入 `unresolved_protected`。本地与站外同时指定同一编号和摘要时，异常清单只报告一次。变更关联的本地保护项后，必须重新审阅站外预览摘要。

一个本地仓库可能同时向不同前缀传输。只在其他前缀存在或从未上传的编号不会自动成为本前缀的必备副本。若要求某个远端副本即使完全消失也必须阻止回收，请同时在该前缀的站外策略中显式配置 `protected`。站外回收不自动补传缺失的备份。站外核验独立于[本地回收策略](snapshot-reclaim.md)，无需启用本地严格模式。

出现 `unresolved_protected` 时，`remove` 和 `pending_reclaim` 只供检查。即使提交了该预览的正确摘要，执行端也会在写入退役标记前拒绝整个前缀的回收。普通未受保护的损坏制品仍列入 `unverified`，不单独阻止其他制品回收。

先核对站点、远端前缀和原始上传回执，再用 `snapshot-remote-list` 和 `snapshot-remote-verify` 核对指定摘要。中断的退役需人工检查标记、清单和载荷，不能将标记当作可恢复副本。修复备份或经复核更正保护策略后重新预览，并使用新预览的摘要。预览和执行节点应一并升级。

### 周月保留和执行

可选 `retain_weekly`（0–520）和 `retain_monthly`（0–120）与本地仓库采用相同的 UTC 周、月规则。每组按期保留最新且通过校验的恢复点。自然周从周一开始，当前周和当前月交由日龄及最低份数策略，空档不补选。同一份快照可同时满足多项规则，策略修改后须重新审阅预览摘要。 [本地保留说明](application-delivery.md#本地仓库配额与保留)

```sh
site-delivery snapshot-remote-retention-plan -snapshot-transfer "$remote" -remote-retention-policy "$policy"
site-delivery snapshot-remote-retention-apply -snapshot-transfer "$remote" -remote-retention-policy "$policy" -retention-sha256 "$reviewed_digest"
```

执行时重新核算当前清单、保护项、政策和仓库配置。预览过期后需重新审阅。对于每个候选，命令先写入并核对加密退役标记，再撤下公开给恢复流程的清单，然后删除载荷。每次删除后都会重新列出对应编号下的远端对象，核对本次删除对象已消失、其他预期对象仍在。仅确认退役标记也已消失后才会将该项列入 `reclaimed`。途中失败时，标记用于保护在途清理并阻止同一备份的上传重试。已经撤下清单的条目会出现在新预览的 `pending_reclaim` 中，审阅新摘要后可继续。跨步骤会复查传输配置、rclone 配置、站外策略和本地固定保护。发现变更后停止后续删除，已完成的步骤不会自动回滚。策略更新与远端命令之间没有跨系统事务，请继续保持前缀独占。

删除命令异常但重新列举确认状态符合预期时，执行回执的 `reconciled_deletes` 会记录备份编号、清单摘要和对象名。命令返回成功但列举不符、列举失败或取消时，先核对回执中已完成的项目，再重新预览。不要直接移除退役标记。已完成的远端回收不会清理本地快照。服务商版本历史、对象锁与生命周期配置仍由服务商策略决定。

在隔离环境设置 `PLUMEGO_SNAPSHOT_RCLONE` 后运行 `go test -race ./app/delivery -run TestLiveRemoteSnapshotRetention`，可复现 S3、SFTP、WebDAV 的过期回收、周月保留、显式保护、损坏载荷、退役中断与拒绝旧预览。

使用同一环境运行 `go test ./app/delivery -run TestLiveRemoteReclaimReceipts -count=1`，可在本机加密 WebDAV 上复现执行期间新增保护、删除回执丢失和退役标记仍可见的情况。

## 定时备份回执对账

同一计划日重试 `protection-tick` 时，本地回执用于定位已确认的远端制品。重试会列出该编号下的对象，并核对远端清单摘要。清单或载荷缺失时，命令用同一份已验证的本地快照补齐缺失对象，再返回远端回执。远端读取失败、清单损坏或保留配置下存在退役标记时，命令返回错误并保留本地快照。

在使用 `transfer_profile` 的备份计划里设置 `"verify_remote_on_replay": true`，同一时段复用回执前会读取完整的远端载荷，并校验字节数和 SHA-256。若校验失败，本次对账返回错误。已启用状态文件的计划会记录 `remote_failed`，保留上次成功信息。本地快照及损坏的远端对象保留供核查。对账会产生一次完整的远端读流量，沿用传输配置的带宽上限。

未启用此选项时，正常回执对账核对载荷是否存在。可单独执行 `snapshot-remote-verify` 完整查验。两种设置下，修复缺失对象时都会先完整核验远端载荷，再确认回执。

同时配置 `status_file` 的站外计划会记录当前时段的完整读回要求。该时段启用过完整读回，或上一次执行失败、中断时，后续重试继续完整校验。此时关闭完整读回开关，只会影响后续计划时段。

设置 `PLUMEGO_SNAPSHOT_RCLONE` 并运行 `go test -race ./app/delivery -run TestLiveScheduledSnapshotReconcilesRemotePublication`，可在隔离的 S3、SFTP、WebDAV 端点复现丢失或损坏的清单、同长度载荷损坏、原快照补齐、备份状态记录和退役保护。

### 在控制台查看备份计划

当本地备份因配额失败时，「最近尝试」显示具体原因。原有 `capture_failed` 状态、告警规则和「最近成功」回执保持不变。可选字段 `receipt.current.quota_limit` 只出现在本地采集失败的尝试中。

- `snapshot_count` 表示已发布的快照数量达到仓库上限。使用 `snapshot-repository-status` 核对快照数量和保留策略。
- `snapshot_bytes` 表示仓库剩余字节不足或单份制品超过写入限制。核对已发布、暂存和待回收的载荷字节数及新备份大小。

检查保护基线并审阅保留计划，再调整容量或按审批回收。定时器不会自动删除旧备份。旧回执未记录配额原因时只显示原有状态。先升级 API 和控制台，再升级连接器，最后升级写入状态文件的定时器，避免旧版严格解码器拒绝新字段。

在定时计划中增加 `"status_file": "/srv/cloud-manager/backup-status/nightly.json"`。目录须由站点执行账号独享，文件名使用计划名加 `.json`。定时器在开始工作时保存执行中回执，结束后原子更新。回执记录计划时段、下次计划时间、最后一次尝试及最后一次成功。站外复制失败时仍能看到本地快照及最近成功的站外清单摘要。

依次升级 API、控制台及告警控制器，再升级站点连接器和写入状态文件的定时执行器。在连接器配置加入 `"protection_statuses": [{"name":"nightly","file":"/srv/cloud-manager/backup-status/nightly.json"}]`，每个连接器最多登记 16 项。进入「本地资源 → 连接器详情」查看「备份计划」。连接器只上报核验后的回执，路径、传输配置和失败命令原文留在站点。超过下一计划时间 15 分钟仍沿用旧回执时，面板会显示计划逾期。连接器失联时，面板标记缓存结果已过期。

「最近成功」会显示该次远端校验的实际范围。`manifest` 表示核对清单摘要且确认载荷存在。`payload` 表示同时完整读回载荷并校验字节数和 SHA-256，适用于首次上传、补齐缺失对象和启用完整读回的重试。旧回执显示「校验范围未记录」。失败时，最近一次尝试仍显示失败，历史成功的校验范围保留在「最近成功」。

应用迁移 `0461_local_protection_schedule_alerts` 并升级告警控制器后，可在项目接收组选择「备份计划异常」。本地备份失败、站外复制失败和计划逾期均可触发。已记录失败的告警不会因只校验清单的回执而结案。旧回执缺少校验范围时仍沿用原有结案条件。 [告警规则](alert-rule-catalog.md)

应用 `0477_local_protection_interrupted_alerts` 后，先升级 API、告警控制器和控制台，再升级站点连接器及定时执行器。连接器发现「执行中」回执时，对同一状态目录内的定时器锁做一次非阻塞检查。锁已释放且重新读取的回执仍为执行中时，面板显示「备份执行中断」，告警控制器在下一次评估时发出备份计划异常通知。最近成功回执仍可查阅。连接器与定时器应部署在同一主机上，并保留状态文件和锁文件。缺少锁文件时显示状态无法读取。

要监控首份回执之前的执行期限，在同一项 `protection_statuses` 配置中增加 `"schedule_file": "/srv/cloud-manager/schedules/nightly.json"` 和 `"active_at": "2026-12-16T00:00:00Z"`，并填写实际监控启用时间。连接器从同一份站点计划按时区推导已到期时段和下次运行时间，即使定时器从未执行也能报告逾期。仅计算启用时间起的时段；配置 `missed: "skip"` 的计划错过执行窗口后仍会产生逾期告警。计划文件始终留在站点。
