# Card 2182 — 统一租期截止与接管条件

Milestone: 框架完整度 F13
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: x/messaging/mq
Owned Files: x/messaging/mq/store/mem_store.go, x/messaging/mq/store/sql_store.go, x/messaging/mq/store/sql_batch.go, x/messaging/mq/store/sql_reservation.go, x/messaging/mq/store/lease_contract_test.go
Depends On: 2181

Goal: 在到期瞬间拒绝旧执行者的续租和终态写入，允许竞争者立即恢复。

Scope: 在内存和 SQL 存储中同步修改领取与终态操作的时间条件。

Files: [mem_store.go](../../../x/messaging/mq/store/mem_store.go)、[sql_store.go](../../../x/messaging/mq/store/sql_store.go)、[sql_batch.go](../../../x/messaging/mq/store/sql_batch.go)、[sql_reservation.go](../../../x/messaging/mq/store/sql_reservation.go)、[lease_contract_test.go](../../../x/messaging/mq/store/lease_contract_test.go)。

Non-goals: 不改变任务表结构，也不代替跨节点时间同步。

Tests: TestAcceptanceLeaseDeadline，修复前旧续租和确认均成功，接管返回零行。

Docs Sync: [F13 验收](../../framework-completeness-f13.md)。

Done Definition: 验证上述行为并复核质量清单第 6、28、31、32、45、47 项。

Outcome: c0c41b05b。验证通过，执行条件及范围见阶段验收。

## 验证

```sh
go test -race -timeout 60s ./x/messaging/mq/store
```
