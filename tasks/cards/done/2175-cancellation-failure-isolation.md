# Card 2175 — 隔离持续失败事件并验证后续投递

Milestone: 框架完整度 F11
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: reference/with-sql
Owned Files: reference/with-sql/cmd/orders/main.go, reference/with-sql/internal/orders/orders.go, reference/with-sql/internal/orders/outbox.go, reference/with-sql/internal/orders/outbox_failure_test.go, reference/with-sql/README.md
Depends On: 2171

Goal: 持续失败的取消事件不能让其他租户一直等待，也不能在缺少回执时确认。

Scope: SQLite 记录失败阶段与重试时间。后续领取跳过退避和隔离事件。确认时原子清理失败记录，保留存储错误。

Non-goals: 不自动重放已隔离事件，不吞掉停机和数据库故障。

Files: [main.go](../../../reference/with-sql/cmd/orders/main.go)、[orders.go](../../../reference/with-sql/internal/orders/orders.go)、[outbox.go](../../../reference/with-sql/internal/orders/outbox.go)、[outbox_failure_test.go](../../../reference/with-sql/internal/orders/outbox_failure_test.go)。

Tests: TestAcceptanceFailureIsolation、TestCancellationRetryRecovery、TestCancellationStorageFailure、TestCancellationIgnoredReceipt。

Docs Sync: [订单任务与回执恢复](../../../reference/with-sql/README.md)。

Done Definition: 重启保持隔离，瞬时失败恢复后只有一张回执，持久化异常可见。复核质量清单第 6、22、26、28、31、41、47、52 项。

Outcome: 945381198，回执和确认两种约束错误原本都会退出 Worker。现在下一轮即可处理另一租户，三次失败后停止领取。

## 验证

```sh
go -C reference/with-sql test -race -timeout 60s -count=2 ./...
go -C reference/with-sql vet ./...
```
