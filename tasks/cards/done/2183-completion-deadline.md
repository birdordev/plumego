# Card 2183 — 限定任务回执写入预算

Milestone: 框架完整度 F13
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: x/messaging/mq
Owned Files: x/messaging/mq/queue_worker.go, x/messaging/mq/queue_worker_limits_test.go
Depends On: 2182

Goal: 停止续租后，将最后一次确认的租期用于限制回执和确认。慢写入到期后停止，不由旧执行者转死信。

Scope: 核对处理器返回后续租结果的传递和慢回执的错误路径。

Files: [queue_worker.go](../../../x/messaging/mq/queue_worker.go)、[queue_worker_limits_test.go](../../../x/messaging/mq/queue_worker_limits_test.go)。

Non-goals: 不强制终止忽略上下文的适配器。

Tests: TestWorkerCompletionUsesLastRenewal。

Docs Sync: [F13 验收](../../framework-completeness-f13.md)。

Done Definition: 验证上述行为并复核质量清单第 26、28、29、31、32、47 项。

Outcome: c0c41b05b。验证通过，执行条件及范围见阶段验收。

## 验证

```sh
go test -race -timeout 60s ./x/messaging/mq
```
