# KVM 与裸金属现场验收

[返回验收目录](../../acceptance.md)

## KVM 隔离和重新接入证据核验

在核准的站点演练窗口内，保存带外隔离和重新接入检查的原始记录。独立审批人在核对物理宿主机 UUID、现场结果和申请版本后提交确认及批准。归档时记录 `confirm` 和 `approve-rejoin` 两个事件的宿主机版本，可用 `cloud-manager kvm get-host-fence` 查看。为两个原件分别使用归档目录内的相对路径，每个文件须为非空常规文件，最大 16 MiB。

在全部 API 副本启用隔离历史分页后，使用目标 API 地址和该项目的只读凭据运行以下命令。

```bash
cloud-manager operations verify-host-fence-evidence TENANT PROJECT SITE HOST \
  --host-uuid "$HOST_UUID" --fence-revision "$CONFIRM_REVISION" \
  --rejoin-revision "$APPROVAL_REVISION" --artifacts ./archive \
  --isolation fence.log --rejoin rejoin.log --api-revision "$API_COMMIT" \
  > host-fence-verification.json
```

命令核对 UUID、站点、历史快照、同一隔离代次、重新接入后的代次推进及两次独立审批，并逐字节计算两个原件的 SHA-256。原件应分别匹配隔离确认和已批准的重新接入申请。提供 `--api-revision` 时，每页响应都必须匹配预期的构建提交。核验失败退出非零，成功输出四条账本事件、历史快照版本和两个原件引用。将 JSON 报告与原件、现场测量和回退记录一并归档。物理隔离是否生效及重新接入是否安全，由现场人员按原始记录和实际观测判定。

## KVM 宿主机隔离签名验收

在演练前由发布负责人确认宿主机与 BMC 系统的对应关系、旧代理和替换代理、隔离网络、时间窗口及 API 构建。批准策略使用以下字段。策略必须来自可信发布流程，并在演练窗口结束后核验。

```json
{
  "version": 1,
  "tenant": "lab",
  "project": "compute",
  "site": "site-a",
  "host": "host-one",
  "host_uuid": "feaa8a19-4765-4bb4-a383-3a1011ba0001",
  "bmc_system_uuid": "c750f673-e41b-4dc6-8463-a3eb257322b4",
  "api_base": "https://cloud-manager.example.net",
  "api_revision": "批准的 API Git 提交",
  "reviewer_public_key": "独立审阅人的 Ed25519 公钥十六进制",
  "from": "2026-11-28T08:00:00Z",
  "until": "2026-11-28T08:30:00Z",
  "fence_generation": 2,
  "old_agent": "host-one-agent",
  "replacement_agent": "replacement-agent",
  "isolated_networks": ["app"]
}
```

三份结构化文件均使用 `version: 1`、`site`、`host` 和 `host_uuid`。每个归档引用包含相对路径 `path` 和原始字节摘要 `sha256`。各条观测采用独立原件，归档前清除认证信息。

- 隔离文件填写 `generation`、`bmc_system_uuid`、`powered_off: true`、`off_at` 和 BMC 原始记录引用 `power_raw`。每个批准网络对应一个 `networks` 项，填写 `network`、`blocked: true`、`observed_at` 和 `raw`。电源和网络观测均在隔离申请与确认之间，隔离确认提交该 JSON 的摘要。
- 重新接入检查填写隔离代次 `generation`、`replacement_agent`、`inspected_at`、`old_guests_cleared: true` 和 `raw`。检查在隔离确认之后、重新接入申请之前进行，重新接入申请提交该 JSON 的摘要。
- 代理换代文件包含 `old_agent`、`wrong_host` 和 `replacement_agent` 三个观测对象。每个对象填写 `agent`、`request_uuid`、`generation`、`status`、`observed_at` 和 `raw`。重新接入获批后，使用新代次分别验证旧代理向原宿主机上报返回 403、替换代理使用错误 UUID 上报返回 403、替换代理使用正确 UUID 上报返回 200。最后一次观测附带成功响应中的 `host_revision`、`sequence` 和 `reported_at`。

独立审阅人复核原始带外电源、网络、来宾清理、代理上报及回退记录，再对清单原始字节签名。清单里的两个版本分别对应 `confirm` 和 `approve-rejoin`。

```json
{
  "version": 1,
  "policy_sha256": "批准策略原始字节的 SHA-256",
  "fence_revision": 3,
  "rejoin_revision": 7,
  "isolation": {"path": "isolation.json", "sha256": "隔离证据 SHA-256"},
  "rejoin": {"path": "inspection.json", "sha256": "重新接入证据 SHA-256"},
  "agent_transition": {"path": "agent-transition.json", "sha256": "代理观测 SHA-256"},
  "rollback": {"path": "rollback.log", "sha256": "回退记录 SHA-256"}
}
```

```bash
openssl pkeyutl -sign -rawin -inkey "$REVIEW_KEY" -in evidence.json -out evidence.sig
cloud-manager operations verify-host-fence-release lab compute \
  --policy approved-policy.json --artifacts ./archive --signature evidence.sig \
  < evidence.json > host-fence-release.json
```

命令用项目只读凭据读取指定构建的 API，校验独立审批链、归档签名与摘要，并确认当前宿主机已恢复放置、仍绑定批准的替换代理和代次、保留批准的网络记录，且已上报正值 CPU、内存和磁盘容量。同一代次的后续容量上报也可用于核验。报表包含审批事件和测量时刻。现场团队负责在真实站点采集原始材料并审核电源隔离和网络阻断效果。

## NFSv4 共享存储恢复签名验收

在批准的演练池中核对两台 Linux 宿主机、同一共享导出和各自的本机池名及挂载目录。使用本轮独占的探针文件，留存同步写入后的样本原件和 SHA-256。切断与恢复由现场人员在授权环境执行，核验命令只读取归档和云管 API。

```json
{
  "version": 1,
  "tenant": "lab",
  "project": "compute",
  "site": "site-a",
  "trial_id": "nfs-recovery-01",
  "api_base": "https://cloud-manager.example.net",
  "api_revision": "批准的 API Git 提交",
  "reviewer_public_key": "独立审阅人的 Ed25519 公钥十六进制",
  "from": "2026-11-28T08:00:00Z",
  "until": "2026-11-28T08:30:00Z",
  "pool": {"id": "shared-data", "server": "10.24.0.9", "export": "/kvm/compute", "capacity_mib": 524288},
  "hosts": [
    {"host": "host-one", "host_uuid": "feaa8a19-4765-4bb4-a383-3a1011ba0001", "generation": 1, "local_pool": "compute-a", "mount": "/mnt/kvm-a"},
    {"host": "host-two", "host_uuid": "feaa8a19-4765-4bb4-a383-3a1011ba0002", "generation": 1, "local_pool": "compute-b", "mount": "/mnt/kvm-b"}
  ],
  "data_sha256": "故障前已同步写入的样本 SHA-256",
  "witness_disk_mib": 512,
  "max_withdrawal_ms": 120000,
  "max_recovery_ms": 120000
}
```

### 宿主机采集

现场人员在批准导出内预建专用目录 `.plumego-nfs-witness`，并为两台宿主机上的探针进程配置能读写同一 0600 文件的 NFS 身份。命令用项目凭据读取登记和宿主机代次，并校验本机 UUID、当前及持久 libvirt 配置、Linux 挂载及文件系统。采集输入使用与批准策略相同的试验 ID、宿主机 UUID、共享池、挂载路径和数据摘要。

```json
{
  "trial_id": "nfs-recovery-01",
  "host_uuid": "feaa8a19-4765-4bb4-a383-3a1011ba0001",
  "shared_storage_pool_id": "shared-data",
  "mount": "/mnt/kvm-a",
  "data_sha256": "批准样本的 SHA-256",
  "sample": "批准样本的 Base64 数据",
  "hold_seconds": 900
}
```

第一台用 `prime` 独占创建 `<trial_id>.lock`，取得锁后同步样本和目录，并输出 `checkpoint/synced` 事件。保留对应样本原件。第二台在断连前和恢复后各运行一次 `contend`，两次均须输出 `contend/blocked`。向第一台的探针进程发送 `SIGTERM` 或 `SIGINT`，等待 `release/released`。第二台以同一试验 ID 运行 `hold`，验证样本并取得锁。第一台再运行 `contend`，确认被拒后，按相同方式让第二台释放。两个持锁命令都要指定 1 至 3600 秒的 `hold_seconds`，持锁超时会以错误退出，正常释放须在时限内完成。

```bash
# 在第一台宿主机启动，保持进程直到明确释放。
cloud-manager kvm shared-storage-witness lab compute site-a host-one 1 prime < a-prime.json > a-locks.jsonl &
witness_pid=$!

# 在第二台运行。断连前与恢复后分别使用以下两条命令。
cloud-manager kvm shared-storage-witness lab compute site-a host-two 1 contend < b-probe.json > b-contend-before.json
cloud-manager kvm shared-storage-witness lab compute site-a host-two 1 contend < b-probe.json > b-contend-after.json

# 在第一台释放原持锁进程。
kill -TERM "$witness_pid"
wait "$witness_pid"

# 在第二台取得原文件的锁并保持运行。
cloud-manager kvm shared-storage-witness lab compute site-a host-two 1 hold < b-hold.json > b-locks.jsonl &
second_witness_pid=$!

# 在第一台运行，确认竞争被拒。
cloud-manager kvm shared-storage-witness lab compute site-a host-one 1 contend < a-probe.json > a-contend.json

# 在第二台释放。
kill -TERM "$second_witness_pid"
wait "$second_witness_pid"
```

`sample` 仅用于 `prime`，解码后最多 64 KiB，其他动作省略该字段。`read`、`contend` 和 `mountinfo` 同时省略 `hold_seconds`。两端各运行 `read` 与 `mountinfo`，把标准输出分别保存为数据和挂载原件。`read` 使用 Linux `O_DIRECT` 绕过 NFS 客户端页缓存，同时验证长度和 SHA-256。服务端持久性由现场重启及数据观测证明。对 `prime` 与 `hold` 的多行输出按事件保存对应原始行。每行提供主时间线所需的主机、时刻、动作、结论及探针文件名。归档结束后由现场人员清理本轮专用文件。 [Linux open(2)](https://man7.org/linux/man-pages/man2/open.2.html)

### 生成待签归档

保留两台宿主机采集命令的完整 JSONL 输出。通过待签归档命令选择原件路径，命令会按采集时间排序、从原始日志分出锁与同步事件、计算摘要，并回读当前共享池、宿主机和放置回执。需要项目只读凭据。归档窗口关闭后执行。

```json
{
  "version": 1,
  "trial_id": "nfs-recovery-01",
  "fault_at": "2026-11-28T08:02:00Z",
  "reconnected_at": "2026-11-28T08:04:00Z",
  "fault_log": "fault.log",
  "data_before": "checkpoint.bin",
  "rollback": "rollback.log",
  "witness_logs": [
    "a-locks.jsonl",
    "b-contend-before.json",
    "b-contend-after.json",
    "b-locks.jsonl",
    "a-contend.json"
  ],
  "hosts": [
    {
      "host": "host-one",
      "withdrawal": "reported_zero",
      "before": {"at": "2026-11-28T08:01:00Z", "path": "a/before.json"},
      "unavailable": {"at": "2026-11-28T08:02:10Z", "path": "a/unavailable.json"},
      "rejected": {"at": "2026-11-28T08:02:12Z", "path": "a/rejected.json"},
      "recovered": {"at": "2026-11-28T08:04:35Z", "path": "a/recovered.json"},
      "mountinfo": {"at": "2026-11-28T08:04:36Z", "path": "a/mountinfo"},
      "readback": {"at": "2026-11-28T08:04:50Z", "path": "a/readback.bin"},
      "placement_id": "第一台恢复探针回执 ID",
      "placement_at": "2026-11-28T08:04:40Z"
    },
    {
      "host": "host-two",
      "withdrawal": "reported_zero",
      "before": {"at": "2026-11-28T08:01:00Z", "path": "b/before.json"},
      "unavailable": {"at": "2026-11-28T08:02:10Z", "path": "b/unavailable.json"},
      "rejected": {"at": "2026-11-28T08:02:14Z", "path": "b/rejected.json"},
      "recovered": {"at": "2026-11-28T08:04:40Z", "path": "b/recovered.json"},
      "mountinfo": {"at": "2026-11-28T08:04:43Z", "path": "b/mountinfo"},
      "readback": {"at": "2026-11-28T08:04:55Z", "path": "b/readback.bin"},
      "placement_id": "第二台恢复探针回执 ID",
      "placement_at": "2026-11-28T08:04:48Z"
    }
  ]
}
```

```bash
cloud-manager operations prepare-shared-storage-release lab compute \
  --policy approved-policy.json --artifacts ./archive --draft prepared-nfs-01 \
  < selection.json > evidence.json
```

`--draft` 是归档根目录下的新目录名。命令保留原始采集文件，现有待签目录也保留原样。核对通过后，`evidence.json` 可交给独立审阅人签名。时间线和分出的事件文件须与原件一起保留。

### 签名核验

归档文件引用使用目录内相对路径 `path` 和原始字节摘要 `sha256`。时间观测使用 `{"at":"RFC3339 时间","file":{"path":"原件","sha256":"摘要"}}`。主时间线包含 `version: 1`、`trial_id`、`fault_at`、`reconnected_at`、服务端断连及恢复的 `fault_log` 引用、故障前已同步的数据观测 `data_before`，以及以下 `hosts`、`locks` 两个数组。

使用宿主机采集器时，主时间线增加 `"witness_format":"cloud-manager-kvm-v1"` 和 `checkpoint_log` 文件引用。`checkpoint_log` 保存 `checkpoint/synced` 原始行，`data_before.at` 使用该事件时间。各锁步骤引用对应原始行。命令会逐条比对宿主机、UUID、代次、池、试验 ID、时间和结果，并比对同步确认中的数据摘要。既有人工取证归档可省略这两个字段。

- 两个 `hosts` 项按批准顺序填写 `host`、`before`、`unavailable`、`withdrawal`、`rejected`、`recovered`、`mountinfo`、`readback`、`placement_id`、`placement_at`。`before`、`unavailable`、`recovered` 的原件是 `cloud-manager kvm get-host` 输出的 JSON。撤容路径使用 `reported_zero` 并保存新的零容量快照。心跳过期路径使用 `heartbeat_expired`，保存相同快照的独立原件，核对旧心跳已超过调度允许的年龄。
- 在故障期使用独立幂等键向指定宿主机提交探针预留。将 `rejected` 原件保存为具有 `status`、`request`、`response` 的 JSON，包含 HTTP 409、原请求对象和实际错误响应对象，省略认证信息。请求固定 `required_host`、`storage_pool` 和 `shared_storage_pool_id`，填写批准的 `disk_mib`，GPU 为零。恢复后使用新幂等键提交相同请求，记录成功回执的 ID 和时间并释放预留。核验会回读两条已释放的回执，对照失败请求的网络与容量。
- `mountinfo` 保存宿主机恢复后的 Linux `/proc/self/mountinfo` 原件。`readback` 保存各宿主机从同一导出重新读取的样本。两次读回各用独立文件，与故障前样本的字节相同。读回须晚于恢复后的双向锁冲突观测。
- 每个 `locks` 对象在观测字段之外填写 `host`、`action`、`outcome` 和 `witness`，同一文件标识为 `trial_id` 加 `.lock`。故障前记录第一台取得锁和第二台竞争被拒，样本在第一台持锁后同步。断连、重新连接期间保持原锁的打开描述符。恢复后依次记录第二台竞争仍被拒、第一台释放、第二台取得、第一台竞争被拒、第二台释放。保留各步原始记录，包含主机、探针文件及实际结果。

独立审阅人核对实际故障、锁和文件读写证据，按以下格式生成清单并签署原始字节。

```json
{
  "version": 1,
  "policy_sha256": "批准策略的 SHA-256",
  "trace": {"path": "trace.json", "sha256": "主时间线的 SHA-256"},
  "rollback": {"path": "rollback.log", "sha256": "现场回退记录的 SHA-256"}
}
```

```bash
openssl pkeyutl -sign -rawin -inkey "$REVIEW_KEY" -in evidence.json -out evidence.sig
cloud-manager operations verify-shared-storage-release lab compute \
  --policy approved-policy.json --artifacts ./archive --signature evidence.sig \
  < evidence.json > shared-storage-release.json
```

使用同时能读取共享池、宿主机和放置回执的项目凭据。输出包括两个宿主机的撤容和恢复耗时。撤容从记录的故障算到指定宿主机拒绝放置。恢复从重新连接算到宿主机读回数据样本、探针预留成功两者中较晚的时刻，锁交接也须在恢复阈值内。按毫秒向上取整。文件需为非空常规文件。策略最多 128 KiB，结构化证据文件各最多 256 KiB，其他归档文件各最多 16 MiB。真实 NFS 服务端的写入持久化与锁恢复以独立审阅的现场操作记录为依据。

## KVM 故障疏散签名验收

演练前批准项目、物理宿主机和 BMC UUID、目标来宾和疏散 ID、不可变备份、原 IPv4、隔离网络及恢复阈值。备份完成后从源来宾取得能代表验收恢复点的数据摘要，记录取得时间。由外部探针记录来宾首次不可用时刻。批准窗口须覆盖恢复点、故障、目标来宾数据读回和源端清理确认。

```json
{
  "version": 1,
  "tenant": "lab",
  "project": "compute",
  "site": "site-a",
  "api_base": "https://cloud-manager.example.net",
  "api_revision": "批准的 API Git 提交",
  "reviewer_public_key": "独立审阅人的 Ed25519 公钥十六进制",
  "from": "2026-11-28T08:00:00Z",
  "until": "2026-11-28T08:30:00Z",
  "vm_id": "4b97ab16-6a68-4d81-a860-1bcab1fd184b",
  "migration_id": "evacuation-1",
  "source_host": "host-one",
  "source_uuid": "feaa8a19-4765-4bb4-a383-3a1011ba0001",
  "target_host": "host-two",
  "target_uuid": "feaa8a19-4765-4bb4-a383-3a1011ba0002",
  "bmc_system_uuid": "c750f673-e41b-4dc6-8463-a3eb257322b4",
  "source_fence_generation": 2,
  "isolated_networks": ["app"],
  "ipv4": "10.24.0.10",
  "image_id": "backup-1",
  "image_sha256": "已登记备份镜像的 SHA-256",
  "guest_checkpoint_sha256": "备份恢复点来宾数据的 SHA-256",
  "max_rpo_ms": 300000,
  "max_rto_ms": 600000
}
```

隔离使用 [宿主机隔离证据](#kvm-宿主机隔离签名验收) 的同一结构化格式。隔离确认写入原始 JSON 的 SHA-256。疏散申请的 `evidence_sha256` 对应备份来源和影响范围记录。源端清理文件使用 `version: 1`、`site`、`host`、`host_uuid`、`generation`、`vm_id`、`migration_id`、`inspected_at`、`domain_absent: true`、`autostart_removed: true`、`network_mappings_removed: true` 和现场原件引用 `raw`。由独立审批人用该文件摘要登记源端清理确认。

独立审阅人核对时钟、故障观测、备份内容、物理目标、数据读回及回退记录后，对清单原始字节签名。每个归档引用包含归档内相对路径 `path` 和文件原始字节摘要 `sha256`。各用途采用独立文件，清除认证信息。来宾数据证据使用经批准的有限样本，每个文件最多 16 MiB。

```json
{
  "version": 1,
  "policy_sha256": "批准策略文件 SHA-256",
  "fence_revision": 3,
  "running_revision": 17,
  "checkpoint_at": "2026-11-28T08:01:00Z",
  "failure_at": "2026-11-28T08:02:00Z",
  "restored_at": "2026-11-28T08:09:00Z",
  "checkpoint_record": {"path": "checkpoint.log", "sha256": "恢复点记录 SHA-256"},
  "failure_record": {"path": "failure.log", "sha256": "故障探针 SHA-256"},
  "isolation": {"path": "isolation.json", "sha256": "隔离确认 SHA-256"},
  "request_evidence": {"path": "evacuation-request.log", "sha256": "疏散申请证据 SHA-256"},
  "restored_data": {"path": "guest-data.bin", "sha256": "目标来宾数据 SHA-256"},
  "source_cleanup": {"path": "source-cleanup.json", "sha256": "源端清理确认 SHA-256"},
  "rollback": {"path": "rollback.log", "sha256": "回退记录 SHA-256"}
}
```

演练窗口关闭后，使用项目只读凭据，在目标虚拟机仍处于本次演练的运行版本、源卷仍保留期间执行。

```bash
openssl pkeyutl -sign -rawin -inkey "$REVIEW_KEY" -in evidence.json -out evidence.sig
cloud-manager operations verify-evacuation-release lab compute \
  --policy approved-policy.json --artifacts ./archive --signature evidence.sig \
  < evidence.json > evacuation-release.json
```

命令按疏散 ID 读取回执，并核对指定 API 构建、审批、隔离证据、原放置释放及源卷保留、目标绑定、IPv4 和 MAC 延续、目标代理运行事件和当前镜像。RPO 从已批准恢复点算至故障观测，RTO 从故障观测算至目标来宾数据成功读回，两个值均按毫秒向上取整。物理隔离、备份正确性和来宾数据观测由现场原件及独立审阅证明。

## KVM 实时迁移现场测量

在演练前批准站点、两端宿主机、来宾、迁移 ID 和时间窗口。外部探针在派发前启动，在完成后继续采样，使用与控制面校时的时钟。探针应验证响应来自目标来宾应用，并记录每次探测的时间和结果。事先在来宾应用数据路径准备固定内容，分别在派发前及完成后从来宾读取，留存两个文件及采样时刻。独立审阅人核对站点环境、探针原始记录、内容读取和回退记录后签名。

批准策略使用以下字段。时间阈值以毫秒为单位，按目标站点的发布要求填写。

```json
{
  "version": 1,
  "tenant": "lab",
  "project": "compute",
  "site": "site-a",
  "api_base": "https://cloud-manager.example.net",
  "api_revision": "API Git 提交",
  "reviewer_public_key": "Ed25519 公钥的十六进制形式",
  "vm_id": "a0d29d46-3637-456f-8b4b-38381afc79a1",
  "migration_id": "move-01",
  "source_host": "host-one",
  "source_uuid": "feaa8a19-4765-4bb4-a383-3a1011ba0001",
  "target_host": "host-two",
  "target_uuid": "feaa8a19-4765-4bb4-a383-3a1011ba0002",
  "from": "2026-11-28T08:00:00Z",
  "until": "2026-11-28T08:05:00Z",
  "integrity_sha256": "预先批准的数据内容 SHA-256",
  "max_sample_gap_ms": 500,
  "max_success_gap_ms": 2000
}
```

探针文件使用 `version`、`vm_id`、`migration_id` 和 `samples`。每项样本为 `{"at":"2026-11-28T08:01:00.250Z","ok":true}`，按时间严格递增。使用独立审批策略中指定的密钥签署证据 JSON 原始字节。每个文件引用填写归档目录下的相对路径和原始字节的 SHA-256。

```json
{
  "version": 1,
  "policy_sha256": "批准策略原始字节的 SHA-256",
  "migration_revision": 7,
  "trace": {"path": "trace.json", "sha256": "探针文件 SHA-256"},
  "integrity_before": {"path": "before.dat", "sha256": "数据文件 SHA-256"},
  "integrity_before_at": "2026-11-28T08:01:00Z",
  "integrity_after": {"path": "after.dat", "sha256": "数据文件 SHA-256"},
  "integrity_after_at": "2026-11-28T08:01:10Z",
  "rollback": {"path": "rollback.log", "sha256": "回退记录 SHA-256"}
}
```

演练窗口结束后，用项目只读凭据执行以下命令。签名示例使用 OpenSSL 3。API 须启用迁移源端复核并提供构建版本头。

```bash
openssl pkeyutl -sign -rawin -inkey "$REVIEW_KEY" -in evidence.json -out evidence.sig
cloud-manager operations verify-live-migration lab compute \
  --policy approved-policy.json --artifacts ./archive --signature evidence.sig \
  < evidence.json > migration-verification.json
```

命令核对签名、所有归档文件、账本记录和目标宿主机登记。来宾数据的两次观测及探针首尾成功样本均须覆盖派发至完成的窗口。报告记录失败样本数、最大采样间隔和相邻成功探测的最长间隔。最长成功间隔包含探针自身的采样间隔，可用作该探针观测到的停顿上界。真实来宾的连通性和完整性仍取决于站点探测方式及审阅的原始材料。将策略、签名、原件和报告一起归档。

## 裸金属清理与隔离签名验收

演练前核准设备身份、当前归属版本、回收 ID、盘位与介质标识、每块盘适用的清理方式、隔离网络、API 构建和验收窗口。独立审阅人按站点政策复核实际介质、工具原始结果、隔离覆盖和回退记录，再签署归档清单。介质清理效果由现场审核人结合数据敏感度和原始结果判定。 [NIST 介质清理指南](https://csrc.nist.gov/pubs/sp/800/88/r2/final)

```json
{
  "version": 1,
  "tenant": "lab",
  "project": "compute",
  "account": "bmc-lab",
  "site": "site-a",
  "system_id": "ecfc2699-2cd1-433a-859c-f15353687d32",
  "reclaim_id": "reclaim-7",
  "ownership_revision": 6,
  "api_base": "https://cloud-manager.example.net",
  "api_revision": "批准的 API Git 提交",
  "reviewer_public_key": "独立审阅人的 Ed25519 公钥十六进制",
  "from": "2026-11-28T08:00:00Z",
  "until": "2026-11-28T08:30:00Z",
  "disks": [{"id":"disk-a","method":"站点批准的方式标识"}],
  "isolated_networks": ["tenant-network"]
}
```

批准恢复路径时增加 `recovery_id`，填写独立审批对应的恢复申请 ID。策略所列磁盘和网络都必须逐项覆盖，磁盘最多 128 块，网络最多 16 个。

若演练包含归属交接，先迁移到 `0321_bare_metal_reclaim_transfer` 并升级 API。在批准策略填入 `target_project`。签名门禁随后要求主库回执中存在对应的 `transfer`，并核对目的项目、递增后的归属版本和事件时间。旧回执仍可用于清理和隔离验收，交接验收需要迁移后由新 API 创建的转移关联。

`sanitization.json` 使用 `version`、`account`、`site`、`system_id`、`reclaim_id` 和 `disks`。每块磁盘填写 `id`、`method`、`started_at`、`completed_at`、布尔字段 `verified` 和原始结果文件引用 `raw`。其中 `method` 使用批准方式的同一标识。现场服务在向平台回报时使用此 JSON 原始字节的摘要。

`isolation.json` 使用相同设备及回收字段和 `networks`。每个网络填写 `network`、`from`、`through`、布尔字段 `blocked` 及包含完整观测记录的 `raw`。所有网络的共同观测窗口须覆盖清理开始至最后一盘完成。网络和磁盘的观测都须落在领取至验证的时间段内。恢复路径下，两份结构化原件还须匹配恢复记录摘要，观测结束时间不得晚于恢复申请。

每个文件引用填写归档目录下的相对路径和文件原始字节的 SHA-256。磁盘结果、网络观测、清理记录、隔离记录及回退记录各用独立原件。以下归档清单中的策略摘要和文件摘要均按原始字节计算。

```json
{
  "version": 1,
  "policy_sha256": "批准策略 SHA-256",
  "sanitization": {"path":"sanitization.json","sha256":"清理证据 SHA-256"},
  "isolation": {"path":"isolation.json","sha256":"隔离证据 SHA-256"},
  "rollback": {"path":"rollback.log","sha256":"回退记录 SHA-256"}
}
```

```bash
openssl pkeyutl -sign -rawin -inkey "$REVIEW_KEY" -in evidence.json -out evidence.sig
cloud-manager operations verify-reclaim-release lab compute \
  --policy approved-policy.json --artifacts ./archive --signature evidence.sig \
  < evidence.json > reclaim-release-verification.json
```

在演练窗口结束后用原项目的只读凭据运行，凭据须仍有该账号的读取权限。命令核对签名、API 构建、原回收及恢复回执的设备与归属版本、独立审批和时间顺序。未指定目标项目时，已验证或已消费的回执均可用于清理和隔离验收。指定目标项目时，转移和消费都须落在批准窗口内。通过后归档策略、签名、原件及输出。

交接后可用原项目的账号读权限回查该次回收前的成功操作和已安装回执。操作详情的 `handoff.reclaim_id` 应匹配已消费回执，历史核验还需同一设备、账号凭据代次和旧归属版本。缺少归属事件关联的旧回收回执无法用于这条历史核验路径。

## 裸金属部署到交接联合验收

在一次现场演练中依次完成 PXE 配置、安装、优雅关机、清理和隔离，最后交接给批准的目标项目。安装回执须早于关机前采证，关机后须观察到电源已关闭且启动覆盖已禁用。确认关机采证后再提交回收申请。

在 `operations verify-release` 策略的顶层添加 `redfish_handoffs`，引用现有的成功部署与关机用例。部署用例中的 `stage_case` 提供 PXE 证据。回收策略原件须覆盖同一设备和目标项目，其窗口位于联合验收窗口内。

```json
{
  "redfish_handoffs": [
    {
      "name": "rack-a-handoff",
      "deployment_case": "rack-a-install",
      "shutdown_case": "rack-a-shutdown",
      "reclaim_id": "approved-reclaim",
      "reclaim_policy_sha256": "<回收策略原件的 SHA-256>",
      "target_project": "successor"
    }
  ]
}
```

在联合证据的 `redfish_handoffs` 中，为同名条目填写 `policy`、`evidence` 和 `signature` 三份 `{path, sha256}` 引用，分别对应独立批准的回收策略、独立签名的回收证据清单和 Ed25519 签名。两份清单的相对路径基于同一归档目录。`operations prepare-release-evidence` 可读取原件补齐摘要，并在输出待签字节前执行联合核验。

交接完成后，门禁从原项目主库接口核对三条操作关联的回收 ID、归属版本、凭据代次和 Redfish 身份，再核对清理与隔离原件以及已消费回执的目标项目。联合结果在 `redfish_handoffs` 中记录转移版本、清理盘数、隔离网络数及失败原因。物理清理结果与回退记录仍由现场独立审阅。

回收期间账号代次变化时，先应用迁移 `0324_bare_metal_handoff_recovery`，并按回收流程取得新证据与独立审批。内层回收策略填写已批准的 `recovery_id` 和最终回执的 `ownership_revision`。门禁核对三条操作的原始代次，要求它们对应同一场换代恢复，并确认恢复记录的凭据代次和证据与最终交接一致。回收申请必须与部署及关机操作属于同一原始代次。缺少可证明原始代次的旧恢复记录无法通过换代联合验收。验收仍要求原项目持有账号读取权，账号代次与交接完成时一致。

关机证据中断后在原账号代次完成恢复时，内层策略同样填写已批准的 `recovery_id`。三条操作关联同一恢复记录，恢复和原操作的归属版本一致，签名验收报告会列出恢复 ID 与两个版本。

在隔离 PostgreSQL 上运行下面的回归。用例调用实际项目 API、Worker 和只读硬件采证，使用 TLS Redfish 夹具产生开机回执丢失，再执行安装、关机、清理回报与交接。待签名材料和正式验签读取同一主库。最后轮换账号凭据，验证原历史材料已无法用于联合验收。夹具提供构建版本和清理原件，物理效果由现场验收确认。

```sh
CLOUD_MANAGER_TEST_DATABASE_URL="$TEST_DATABASE_URL" \
  go -C reference/with-cloud-manager test -race -count=1 -timeout=4m \
  ./app/integration/cloud -run '^TestAcceptanceRedfishSignedHandoffWorkflow$' -v
```
