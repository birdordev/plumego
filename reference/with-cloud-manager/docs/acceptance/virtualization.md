# KVM 隔离、重新接入与迁移验收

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
