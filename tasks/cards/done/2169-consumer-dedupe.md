# Card 2169 — 从归档替换去重后端

Milestone: 框架完整度 F10
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: internal/tools
Owned Files: internal/tools/adapter-smoke.mjs, internal/tools/testdata/consumer/service.go.txt, internal/tools/testdata/consumer/dedupe_test.go.txt
Depends On: 2165–2168

Goal: 同一外部订单 Worker 在 KV 和 SQL 下通过，忽略取消的反例须命中预期断言。

Scope: 复用本地归档和独立应用已锁定的 SQLite 驱动，校验实际选版、业务源码和持久化。

Non-goals: 不联网上传，不引入主模块依赖，不声明其他数据库已验证。

Files: [adapter-smoke.mjs](../../../internal/tools/adapter-smoke.mjs)、[testdata/consumer/service.go.txt](../../../internal/tools/testdata/consumer/service.go.txt)、[testdata/consumer/dedupe_test.go.txt](../../../internal/tools/testdata/consumer/dedupe_test.go.txt)。

Tests: TestCompletion/kv、TestCompletion/sql 和 BROKEN_DEDUPE 反例。

Docs Sync: [外部验证](../../../docs/operations/agent-trials.md)。

Done Definition: 核对正常和失败终态，复核质量清单第 6、22、26、28、31、41、47、52 项。

Outcome: 315eaee59，两个后端通过，业务文件变化为零，忽略取消和忽略撤回均被拒绝。临时模块已移除。

## 验证

```sh
node --check internal/tools/adapter-smoke.mjs
node internal/tools/adapter-smoke.mjs
```
