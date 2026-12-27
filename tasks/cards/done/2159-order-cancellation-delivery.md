# Card 2159 — 将订单取消和待投递事件原子落库

Milestone: 框架完整度 F8
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: reference/with-sql/internal/orders
Owned Files: reference/with-sql/internal/orders/orders.go, reference/with-sql/internal/orders/cancel.go, reference/with-sql/internal/orders/jobs.go, reference/with-sql/internal/orders/outbox.go, reference/with-sql/internal/orders/outbox_test.go
Depends On: 2158

Goal: 将订单取消和待投递事件原子落库。
Scope: 取消、审计、入队在同一事务提交，Worker 按组织和订单去重，确认与消费分开落库。
Non-goals: 保持稳定接口、依赖边界与发布状态。
Files: [orders.go](../../../reference/with-sql/internal/orders/orders.go)、[cancel.go](../../../reference/with-sql/internal/orders/cancel.go)、[jobs.go](../../../reference/with-sql/internal/orders/jobs.go)、[outbox.go](../../../reference/with-sql/internal/orders/outbox.go)、[outbox_test.go](../../../reference/with-sql/internal/orders/outbox_test.go)。
Tests: TestOrderDeliveryRestart 在三个边界中断子进程。两次投递只有一张回执，另一租户不能读取或重放。
Docs Sync: [操作与边界](../../../reference/with-sql/README.md)。
Done Definition: 通过下列验证，复核质量清单第 28、31、32、40、41、46、47、52 项。
Outcome: [F8 验收记录](../../framework-completeness-next.md#4-验收记录)列出本批结果和限制。

## 验证

```sh
go -C reference/with-sql test -race ./...
```
