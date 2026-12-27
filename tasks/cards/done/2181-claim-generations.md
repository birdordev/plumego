# Card 2181 — 隔离幂等键的占用代次

Milestone: 框架完整度 F13
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: x/data/idempotency
Owned Files: x/data/idempotency/claim.go, x/data/idempotency/kv.go, x/data/idempotency/sql.go, x/data/idempotency/module.yaml, x/data/idempotency/claim_test.go
Depends On: 2180

Goal: KV 与 SQL 都拒绝过期、已释放、已完成以及同键重占后的旧句柄，读取时保持原有逻辑状态。

Scope: 仅变更扩展中的持久化提供者，保留按键调用。

Files: [claim.go](../../../x/data/idempotency/claim.go)、[kv.go](../../../x/data/idempotency/kv.go)、[sql.go](../../../x/data/idempotency/sql.go)、[module.yaml](../../../x/data/idempotency/module.yaml)、[claim_test.go](../../../x/data/idempotency/claim_test.go)。

Non-goals: 不修改稳定 Store，不承诺业务副作用只执行一次。

Tests: TestClaimOwnership。

Docs Sync: [F13 验收](../../framework-completeness-f13.md)。

Done Definition: 验证上述行为并复核质量清单第 4、6、22、26、28、31、32、41、46 项。

Outcome: e51253a33。验证通过，执行条件及范围见阶段验收。

## 验证

```sh
go test -race -timeout 60s ./x/data/idempotency
```
