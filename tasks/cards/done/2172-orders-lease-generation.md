# Card 2172 — 拒绝失效订单租约的迟到提交

Milestone: 框架完整度 F11
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: reference/with-sql
Owned Files: reference/with-sql/internal/orders/jobs.go, reference/with-sql/internal/orders/jobs_test.go, reference/with-sql/README.md
Depends On: 无

Goal: 区分更新成功和租约失效，防止旧执行者误报成功。

Scope: 在数据库写入时复核代次、状态和期限，检查影响行数。Worker 遇到失效租约继续运行。

Non-goals: 不改变稳定 Store，不删除重建代次。

Files: [jobs.go](../../../reference/with-sql/internal/orders/jobs.go)、[jobs_test.go](../../../reference/with-sql/internal/orders/jobs_test.go)。

Tests: TestAcceptanceLostLease、TestOrderDelivery。

Docs Sync: [订单任务与回执恢复](../../../reference/with-sql/README.md)。

Done Definition: 精确到期、被取消和接管后均拒绝迟到写入，当前执行者可完成。复核质量清单第 6、22、26、28、31、41、47、52 项。

Outcome: b53f369de，修复前更新零行仍返回成功。双连接接管后，旧执行者在新回执写入前后均得到租约失效。

## 验证

```sh
go -C reference/with-sql test -race -count=2 -timeout 60s -run 'TestAcceptanceLostLease|TestOrderDelivery$' ./internal/orders
```
