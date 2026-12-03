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
cloud-manager operations verify-reclaim-release lab compute +  --policy approved-policy.json --artifacts ./archive --signature evidence.sig +  < evidence.json > reclaim-release-verification.json
```

在演练窗口结束后用项目只读凭据运行。命令核对签名、API 构建、原回收及恢复回执的设备与归属版本、独立审批和时间顺序。完成或已消费的回执均可核验；消费发生在当前批准窗口内时计入该轮。通过后归档策略、签名、原件及输出，报告记录已覆盖磁盘数、网络数和共同隔离时间窗。
