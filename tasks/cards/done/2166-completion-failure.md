# Card 2166 — 去重失败和确认恢复

Milestone: 框架完整度 F10
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: x/messaging/mq
Owned Files: x/messaging/mq/queue_worker.go, x/messaging/mq/queue_dedupe_test.go
Depends On: 2165

Goal: 查询失败不执行，标记失败不确认，已完成任务重投时只确认。

Scope: 按领取解析一次键，查询失败走现有重试策略，标记失败请求死信，保留终态错误钩子。

Non-goals: 不自动重做已成功的业务，不承诺业务与确认原子提交。

Files: [queue_worker.go](../../../x/messaging/mq/queue_worker.go)、[queue_dedupe_test.go](../../../x/messaging/mq/queue_dedupe_test.go)。

Tests: TestAcceptanceWorkerCompletionFailures。

Docs Sync: [去重和迁移说明](../../../x/messaging/mq/README.md#duplicate-protection-optional)。

Done Definition: 核对正常和失败终态，复核质量清单第 6、22、26、28、31、41、47、52 项。

Outcome: fc25daf30，覆盖查询恢复、耗尽、标记失败和连续两次确认失败。分别核对执行、钩子、回执和队列终态。

## 验证

```sh
make fmt
go test -race -count=2 -timeout 60s ./x/messaging/mq/...
go vet ./x/messaging/mq/...
```
