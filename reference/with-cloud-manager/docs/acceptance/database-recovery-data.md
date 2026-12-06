# 数据库恢复数据见证

发布策略同时要求厂商控制面报告和来自隔离目标的样本结果。数据见证人独立核对源、目标实例 ID 和地域，并使用各自经批准、启用证书校验的只读连接导出样本。通过 `database-recovery-data` 校验导出，再用独立于发布复核人的 Ed25519 密钥签名。

## 准备样本与恢复点

1. 在沙箱为本次演练生成 16 字节随机运行 ID，按小写十六进制记录。选择与待验收应用有关的确定性记录，用唯一键和记录内容的 SHA-256 表示。将样本限制在同一可恢复的数据范围，已有目标的 SQL Server 选库用例须从批准恢复后的目标库导出。
2. 在备份或时间点之前导出源库样本，立刻登记基线。直到备份完成或到达选择的时间点，保持这些样本的内容和集合稳定。
3. 在选定的恢复点之后、恢复派发之前，在源库提交同运行 ID 的 `post-cut` 行，记录实际提交的 UTC 时间和标记内容的 SHA-256。时间点恢复使用申请中的精确 UTC 时间。备份集或备份文件恢复使用经核对的快照时点，且标记须晚于该备份完成。
4. 恢复成功后重新读取源库和隔离目标。源库须保留同一批基线样本与标记，目标须恢复同一批基线样本。记录两个只读导出的 UTC 时间。

每个导出只保留运行 ID、样本键和内容摘要，格式为 `RUN_ID|ROW_KEY|PAYLOAD_SHA256`，每行一条，UTF-8，无标题。样本键以小写字母或数字开头，可包含小写字母、数字、下划线和短横线，最长 64 字符。每次最多 1024 条基线记录，读取时检查内容和数量，允许不同的排序和换行。下面以 `restore_probe` 表中 ASCII 文本样本为例。应用记录应先由业务方定义统一序列化，包括字段边界、空值与时间格式。

```sql
-- PostgreSQL
SELECT run_id || '|' || row_key || '|' || encode(sha256(convert_to(payload, 'UTF8')), 'hex')
FROM restore_probe WHERE run_id = '<RUN_ID>';

-- MySQL
SELECT CONCAT(run_id, '|', row_key, '|', LOWER(SHA2(CAST(payload AS BINARY), 256)))
FROM restore_probe WHERE run_id = '<RUN_ID>';

-- SQL Server
SET NOCOUNT ON;
SELECT CONCAT(run_id, '|', row_key, '|', LOWER(CONVERT(varchar(64), HASHBYTES('SHA2_256', CONVERT(varbinary(max), payload)), 2)))
FROM restore_probe WHERE run_id = '<RUN_ID>';
```

使用 PostgreSQL `psql -X -A -t -v ON_ERROR_STOP=1`、MySQL `mysql --batch --raw --skip-column-names` 或 SQL Server `sqlcmd -b -h -1 -W` 导出查询的单列结果。SQL Server 示例的 `payload` 使用 `varchar`。保留客户端失败状态，出现失败时重新导出。 [PostgreSQL 二进制函数](https://www.postgresql.org/docs/17/functions-binarystring.html) · [MySQL 客户端选项](https://dev.mysql.com/doc/refman/8.4/en/mysql-command-options.html) · [SQL Server HASHBYTES](https://learn.microsoft.com/en-us/sql/t-sql/functions/hashbytes-transact-sql) · [SQL Server sqlcmd](https://learn.microsoft.com/sql/tools/sqlcmd-utility)

## 生成证据并签名

签名使用支持 Ed25519 原始输入的 OpenSSL 3。运行基线命令后将 `baseline.json` 写入演练记录，再发起恢复。

```sh
cloud-manager database-recovery-data baseline "$RUN_ID" < baseline.rows > baseline.json
cloud-manager database-recovery-data attest < capture.json > database-recovery-data.json
openssl pkeyutl -sign -rawin -inkey "$DATA_WITNESS_KEY" \
  -in database-recovery-data.json -out database-recovery-data.sig
```

`capture.json` 的 `plan.baseline` 复制事前生成的 `baseline.json` 对象，`plan.recovery_point` 填批准的 UTC 恢复点，`plan.post_cut_sha256` 填批准的标记摘要。`control_plane` 指向 `verify-database-recovery` 的原始 JSON。`post_cut_committed_at` 为源库标记的 UTC 提交时间。`source` 和 `target` 分别填写 `file` 和 `captured_at`。必须使用正确的源库和隔离目标连接，导出内容本身由独立数据见证人负责核实。

将同一个 `plan` 写入发布策略的 `database_recovery.data.plan`。`database_recovery.data.witness_public_key` 使用独立见证公钥的 32 字节原始值，以小写十六进制填写。证据清单对应用例的 `database_recovery_data.evidence` 和 `database_recovery_data.signature` 分别指向生成的 JSON 和二进制签名。沿用发布流程的归档相对路径和文件 SHA-256。

在 `database_recovery.data` 中预先批准结案和目标取样时限。签验以这份见证的目标取样时间和在线账本复算耗时。 [托管资源恢复计时](release.md#托管资源恢复计时)

待签和正式验签都会比较样本基线、恢复点、目标 ID、原始控制面报告摘要及数据见证签名。时间点恢复还会与在线账本中的恢复点作精确比较。原始数据、导出的逐行摘要和数据库连接配置均在隔离站点保管，发布包只含校验报告和签名。 [发布签名流程](release.md#目标环境操作发布证据)
