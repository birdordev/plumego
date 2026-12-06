# Redis 恢复数据见证

缓存恢复的发布门禁要求厂商控制面读回和独立的数据见证。数据见证人先确认接入的是批准的源、目标实例和数据库编号，再使用各自受限的只读身份读取样本。生产候选环境应使用验证证书的 TLS 连接，Cluster 重定向仅访问批准的集群节点。见证人单独持有 Ed25519 密钥，发布复核人使用另一把密钥。

## 准备备份样本

1. 为演练生成 16 字节随机运行 ID，以小写十六进制记录。选择与应用有关且在演练期间稳定的 String 样本。每个已覆盖分片都应有样本键和一个独立标记键。可使用 `CLUSTER KEYSLOT` 确认键落入预期分片，避免所有样本使用同一个哈希标签。演练期间须保留源库的样本及已提交的标记，目标库的还原样本也须保持可读。
2. 在备份开始前读取源库样本并登记基线。键名可采用 `cmp:restore:RUN_ID:LABEL`。`LABEL` 以小写字母或数字开头，可含小写字母、数字、短横线和下划线，最长 64 字符。普通样本标签和 `post-cut`、`post-cut-<分片标签>` 分开。基线最多包含 1024 个样本，单个 `GET` 值最多 64 KiB。
3. 生成或选择已批准的备份。阿里云经典分片场景等到相关 RDB 文件全部生成后，再在源库写入本次演练的标记。在所有备份完成后、派发恢复前提交标记，记录最后一次标记实际提交的 UTC 时间。标记最多 256 个，每个标记的值应能区分本次演练。读取包含这些标记的源端样本记录并登记标记集合摘要。
4. 恢复结案后，从隔离目标重新读取同一批样本与全部标记。每个目标标记键必须有一次明确的空结果。空字符串会作为实际值计算摘要。缺失普通样本、漏查标记、记录重复或任一字节变化都无法通过。

## 收集与归档

使用支持 `--quoted-json` 的 `redis-cli` 查询。以下函数从一个经批准的只读连接取得单键结果，根据 `GET` 返回的原始字节计算摘要，正常响应与不存在键的响应采用不同记录。`redis_connection` 是该连接的 shell 参数数组。Cluster 可使用 `-c`，查询失败时应停止采集。 [Redis CLI 参数](https://redis.io/docs/latest/develop/tools/cli/)

```bash
capture_sample() {
  local label=$1 reply
  reply=$(redis-cli "${redis_connection[@]}" -e -2 --quoted-json \
    GET "cmp:restore:${RUN_ID}:${label}") || return
  printf '%s\n' "$reply" | cloud-manager cache-recovery-data sample "$RUN_ID" "$label"
}
```

对每批数据将函数输出写入独立文件，生成 `baseline.rows`、`source.rows` 和 `target.rows`。文件留在隔离站点。命令也接受经应用客户端导出的样本行。每行采用 `RUN_ID|LABEL|PAYLOAD_SHA256`，内容摘要使用小写十六进制，明确查询为不存在的标记写作 `RUN_ID|LABEL|missing`。源端和目标端的标记标签集合必须与批准集合一致。

```sh
cloud-manager cache-recovery-data baseline "$RUN_ID" < baseline.rows > baseline.json
cloud-manager cache-recovery-data markers "$RUN_ID" < source.rows > post-cut.sha256
cloud-manager cache-recovery-data attest < capture.json > cache-recovery-data.json
openssl pkeyutl -sign -rawin -inkey "$DATA_WITNESS_KEY" \
  -in cache-recovery-data.json -out cache-recovery-data.sig
```

`capture.json` 沿用数据库恢复数据见证的字段结构。`plan.baseline` 使用 Redis 的基线，`plan.post_cut_sha256` 填入标记集合摘要，`plan.recovery_point` 填批准的备份时间。`control_plane` 指向 `verify-cache-recovery` 的原始报告。`source` 和 `target` 各自填写 `file` 和 `captured_at`，`post_cut_committed_at` 填入源库最后一个标记的实际提交时间。 [数据库数据见证](database-recovery-data.md)

发布策略的 `cache_recovery.data.plan` 绑定同一个计划，`cache_recovery.data.witness_public_key` 填数据见证公钥的 32 字节小写十六进制值。签名归档在 `cache_recovery_data.signature`，见证报告归档在 `cache_recovery_data.evidence`，两者均使用相对路径及文件 SHA-256。候选版本的待签和正式验签会校验数据签名、批准计划、目标、原始厂商报告摘要和复核时间。报告包含集合摘要、实例 ID 和采证时间。键值原文、连接信息和逐键摘要留在见证站点。

在 `cache_recovery.data` 中预先批准结案和目标取样时限。签验以这份见证的目标取样时间和在线账本复算耗时。 [托管资源恢复计时](release.md#托管资源恢复计时)
