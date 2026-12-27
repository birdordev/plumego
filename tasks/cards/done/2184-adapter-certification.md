# Card 2184 — 独立消费者复用可靠性契约

Milestone: 框架完整度 F13
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: internal/tools
Owned Files: internal/tools/adapter-contract.mjs, internal/tools/adapter-smoke.mjs, internal/tools/dialect-smoke.mjs, internal/tools/testdata/consumer/reliability_test.go.txt, internal/tools/testdata/consumer/dialect_test.go.txt
Depends On: 2183

Goal: 核对具名终态，在共享 KV 和独立数据库连接上验证相同请求哈希与不同哈希的迟到写入，竞争领取只能有一个胜者。

Scope: 从合成归档装配相同的契约测试，要求具名通过事件。

Files: [adapter-contract.mjs](../../../internal/tools/adapter-contract.mjs)、[adapter-smoke.mjs](../../../internal/tools/adapter-smoke.mjs)、[dialect-smoke.mjs](../../../internal/tools/dialect-smoke.mjs)、[reliability_test.go.txt](../../../internal/tools/testdata/consumer/reliability_test.go.txt)、[dialect_test.go.txt](../../../internal/tools/testdata/consumer/dialect_test.go.txt)。

Non-goals: 不接入生产数据，不在主模块引入驱动。

Tests: TestLocalContracts、TestSQLContracts。

Docs Sync: [F13 验收](../../framework-completeness-f13.md)。

Done Definition: 验证上述行为并复核质量清单第 4、6、26、31、45、46、47 项。

Outcome: 5eac9f2ce。验证通过，执行条件及范围见阶段验收。

## 验证

```sh
node internal/tools/adapter-smoke.mjs\nnode internal/tools/dialect-smoke.mjs /path/to/dbadmin
```
