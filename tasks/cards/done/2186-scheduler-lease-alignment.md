# Card 2186 — 统一调度器排空后的租期判定

Milestone: 框架完整度 F13
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: reference/with-scheduler
Owned Files: reference/with-scheduler/queue_finalization.go, reference/with-scheduler/scheduler_slo.go, reference/with-scheduler/queue_wake_test.go, reference/with-scheduler/queue_capacity_test.go, reference/with-scheduler/queue_expiration_test.go
Depends On: 2185

Goal: 到期瞬间允许清理和唤醒，保留仍有效的租期，跳过带锁记录。

Scope: 仅覆盖 PostgreSQL 调度器的到期条件、清理和唤醒。

Files: [queue_finalization.go](../../../reference/with-scheduler/queue_finalization.go)、[scheduler_slo.go](../../../reference/with-scheduler/scheduler_slo.go)、[queue_wake_test.go](../../../reference/with-scheduler/queue_wake_test.go)、[queue_capacity_test.go](../../../reference/with-scheduler/queue_capacity_test.go)、[queue_expiration_test.go](../../../reference/with-scheduler/queue_expiration_test.go)。

Non-goals: 不改变调度表结构和待确认任务隔离。

Tests: TestPostgresBoundedExpiryAndStableClaims、TestPostgresQueueNextAvailability、TestPostgresQueueClaimPlans。

Docs Sync: [F13 验收](../../framework-completeness-f13.md)。

Done Definition: 验证上述行为并复核质量清单第 26、28、31、32、46、47 项。

Outcome: PostgreSQL 17。验证通过，执行条件及范围见阶段验收。

## 验证

```sh
: "${PLUMEGO_TEST_POSTGRES_DSN:?Provide a disposable PostgreSQL database}"
PLUMEGO_TEST_QUEUE_CAPACITY=1 go -C reference/with-scheduler test -race -count=1 -v -run "TestPostgres(BoundedExpiryAndStableClaims|QueueNextAvailability|QueueClaimPlans)" .
```
