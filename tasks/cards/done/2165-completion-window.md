# Card 2165 — 统一去重窗口

Milestone: 框架完整度 F10
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: x/messaging/mq
Owned Files: x/messaging/mq/dedupe.go, x/messaging/mq/dedupe_kv.go, x/messaging/mq/dedupe_sql.go, x/messaging/mq/dedupe_kv_test.go, x/messaging/mq/dedupe_sql_test.go
Depends On: 无

Goal: 同一业务键在首次成功后按原始期限到期，预取消操作不写入。

Scope: 共享键和默认期限规则，KV 同一实例串行提交，SQL 重复插入后复核完成状态、记录归属和键。

Non-goals: 不续租，不覆盖已有占用，不引入分布式互斥。

Files: [dedupe.go](../../../x/messaging/mq/dedupe.go)、[dedupe_kv.go](../../../x/messaging/mq/dedupe_kv.go)、[dedupe_sql.go](../../../x/messaging/mq/dedupe_sql.go)、[dedupe_kv_test.go](../../../x/messaging/mq/dedupe_kv_test.go)、[dedupe_sql_test.go](../../../x/messaging/mq/dedupe_sql_test.go)。

Tests: TestAcceptanceKVCompletionWindow、TestAcceptanceSQLConflictingRecord。

Docs Sync: [去重和迁移说明](../../../x/messaging/mq/README.md#duplicate-protection-optional)。

Done Definition: 核对正常和失败终态，复核质量清单第 6、22、26、28、31、41、47、52 项。

Outcome: 8dcc4d907，取消、过期重用、未完成行、不同哈希及大小写不一致回归通过。

## 验证

```sh
make fmt
go test -race -count=2 -timeout 60s ./x/messaging/mq/...
go vet ./x/messaging/mq/...
```
