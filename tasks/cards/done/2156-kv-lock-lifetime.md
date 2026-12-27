# Card 2156 — 释放短命 KV 实例的共享锁

Milestone: 框架完整度 F7
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: x/data/idempotency
Owned Files: x/data/idempotency/kv.go, x/data/idempotency/kv_lifetime_test.go, docs/modules/x/data/idempotency/README.md
Depends On: 2148

Goal: 释放短命 KV 实例的共享锁。
Scope: 弱引用按底层实例标识锁。仅实例不可达后清理映射，存活的包装器保持互斥。
Non-goals: 保持稳定接口、依赖边界与发布状态。
Files: [kv.go](../../../x/data/idempotency/kv.go)、[kv_lifetime_test.go](../../../x/data/idempotency/kv_lifetime_test.go)。
Tests: 三个批次的存储可回收。共享计数没有丢失，混合键并发占用仅一个赢家。
Docs Sync: [操作与边界](../../../docs/modules/x/data/idempotency/README.md)。
Done Definition: 通过下列验证，复核质量清单第 29、32、35、47、48、52 项。
Outcome: [F7 验收记录](../../framework-completeness-next.md#4-验收记录)列出本批结果和限制。

## 验证

```sh
go test -race ./x/data/idempotency
go test -bench=BenchmarkKVSharedLock -benchmem ./x/data/idempotency
```
