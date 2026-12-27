# Card 2171 — 双进程重复领取与崩溃接管

Milestone: 框架完整度 F11
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: reference/with-sql
Owned Files: reference/with-sql/internal/orders/outbox.go, reference/with-sql/internal/orders/outbox_process_test.go, reference/with-sql/README.md
Depends On: 无

Goal: 用独立进程验证回执落盘后、确认前退出不会重复产生业务回执。

Scope: 分离领取、接收和确认。两个进程持有同一事件时杀掉写入者，再放行第二个进程并重开 SQLite 文件。

Non-goals: 不要求全局单次投递，不推断远端副作用。

Files: [outbox.go](../../../reference/with-sql/internal/orders/outbox.go)、[outbox_process_test.go](../../../reference/with-sql/internal/orders/outbox_process_test.go)。

Tests: TestTwoProcessCancellationRecovery、TestOrderDeliveryRestart。

Docs Sync: [订单任务与回执恢复](../../../reference/with-sql/README.md)。

Done Definition: 重开后两租户的同号订单各有一张回执、一条审计和一个已确认事件。复核质量清单第 6、22、26、28、31、41、47、52 项。

Outcome: daac800fd，首个事件领取两次，另一个事件领取一次。三轮竞态测试通过。

## 验证

```sh
go -C reference/with-sql test -race -timeout 60s -count=3 -run 'TestTwoProcessCancellationRecovery|TestOrderDeliveryRestart' ./internal/orders
```
