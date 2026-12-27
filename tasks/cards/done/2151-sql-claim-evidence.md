# Card 2151 — SQL 重复占用必须有同键证据

Milestone: 框架完整度 F5
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: x/data/idempotency
Owned Files: x/data/idempotency/sql.go, x/data/idempotency/sql_test.go, docs/modules/x/data/idempotency/README.md
Depends On: 2148

Goal: SQL 重复占用必须有同键证据。
Scope: 分类器只触发复读。查不到同一规范键的有效记录时保留插入错误，确认失败同时保留两个错误。
Non-goals: 保持稳定接口、依赖边界与发布状态。
Files: [sql.go](../../../x/data/idempotency/sql.go)、[sql_test.go](../../../x/data/idempotency/sql_test.go)。
Tests: TestSQLClaimRequiresEvidence 区分主键冲突、其他唯一约束、取消、连接与复读错误。
Docs Sync: [操作与边界](../../../docs/modules/x/data/idempotency/README.md)。
Done Definition: 通过下列验证，复核质量清单第 25、26、30、31、41、45、46、52 项。
Outcome: [F5 验收记录](../../framework-completeness-next.md#4-验收记录)列出本批结果和限制。

## 验证

```sh
go test -race ./x/data/idempotency ./x/messaging/mq
```
