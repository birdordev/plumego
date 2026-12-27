# Card 2167 — 隔离租户入队索引和完成键

Milestone: 框架完整度 F10
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: x/messaging/mq
Owned Files: x/messaging/mq/queue_worker.go, x/messaging/mq/queue_worker_test.go, x/messaging/mq/queue_dedupe_test.go, x/messaging/mq/store/mem_store.go, x/messaging/mq/store/mem_store_test.go
Depends On: 2166

Goal: 不同租户和键的组合不能误拒入队或跳过执行。

Scope: 内存索引按二元组比较。Worker 为默认键、任务 ID 和自定义键统一编码。

Non-goals: 不迁移旧记录，不改 SQL 入队唯一索引。部署与回退须配套 2168。

Files: [queue_worker.go](../../../x/messaging/mq/queue_worker.go)、[queue_worker_test.go](../../../x/messaging/mq/queue_worker_test.go)、[queue_dedupe_test.go](../../../x/messaging/mq/queue_dedupe_test.go)、[store/mem_store.go](../../../x/messaging/mq/store/mem_store.go)、[store/mem_store_test.go](../../../x/messaging/mq/store/mem_store_test.go)。

Tests: TestAcceptanceTenantDedupeIndex、TestAcceptanceWorkerTenantIsolation。

Docs Sync: [去重和迁移说明](../../../x/messaging/mq/README.md#duplicate-protection-optional)。

Done Definition: 核对正常和失败终态，复核质量清单第 6、22、26、28、31、41、47、52 项。

Outcome: 36eb8205b，单独复现并修复两处碰撞，保留同租户重复拦截。

## 验证

```sh
make fmt
go test -race -count=2 -timeout 60s ./x/messaging/mq/...
go vet ./x/messaging/mq/...
```
