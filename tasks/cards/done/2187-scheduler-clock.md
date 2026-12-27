# Card 2187 — 让即时领取使用与入队一致的时钟

Milestone: 框架完整度 F13
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: reference/with-scheduler
Owned Files: reference/with-scheduler/queue_postgres_test.go, reference/with-scheduler/execution_overlap_test.go, reference/with-scheduler/worker_finalization_test.go, reference/with-scheduler/scheduler_slo_test.go
Depends On: 2186

Goal: 由数据库产生入队时刻的测试，领取时也显式传入数据库时刻。

Scope: 为依赖即时入队的测试显式指定时间，保留其他时钟路径。

Files: [queue_postgres_test.go](../../../reference/with-scheduler/queue_postgres_test.go)、[execution_overlap_test.go](../../../reference/with-scheduler/execution_overlap_test.go)、[worker_finalization_test.go](../../../reference/with-scheduler/worker_finalization_test.go)、[scheduler_slo_test.go](../../../reference/with-scheduler/scheduler_slo_test.go)。

Non-goals: 不使用真实等待补偿宿主机与容器的时钟偏差。

Tests: TestPostgresExecutionSlotCompetitionAndRecovery、TestPostgresFinalizerReportsExpiredClaimAndHonorsCancellation、TestPostgresSchedulerSLOIdleBacklogAndStorageFailure。

Docs Sync: [F13 验收](../../framework-completeness-f13.md)。

Done Definition: 验证上述行为并复核质量清单第 26、28、32、45、47 项。

Outcome: PostgreSQL 17。验证通过，执行条件及范围见阶段验收。

## 验证

```sh
: "${PLUMEGO_TEST_POSTGRES_DSN:?Provide a disposable PostgreSQL database}"
go -C reference/with-scheduler test -race -count=1 -v -run "TestPostgres(ExecutionSlotCompetitionAndRecovery|FinalizerReportsExpiredClaimAndHonorsCancellation|SchedulerSLOIdleBacklogAndStorageFailure)" .
```
