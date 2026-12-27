# Card 2173 — 跨数据库验证相同与不同请求的代次隔离

Milestone: 框架完整度 F11
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: internal/tools
Owned Files: internal/tools/testdata/consumer/dialect_test.go.txt, internal/tools/dialect-smoke.mjs, docs/operations/agent-trials.md
Depends On: 2172

Goal: 验证同一业务键在接管后只允许当前执行者提交。

Scope: 在临时 PostgreSQL 与 MySQL 应用表中用双连接、固定时间和提交屏障验证接管。

Non-goals: 不改驱动，不将应用表的保证推及框架通用接口。

Files: [dialect_test.go.txt](../../../internal/tools/testdata/consumer/dialect_test.go.txt)、[dialect-smoke.mjs](../../../internal/tools/dialect-smoke.mjs)。

Tests: TestGenerationFence 的 original 和 replacement 子测试。

Docs Sync: [独立消费验证](../../../docs/operations/agent-trials.md)。

Done Definition: 旧执行者影响零行，新执行者影响一行，原连接复读新代次和回执。复核质量清单第 6、22、26、28、31、41、47、52 项。

Outcome: c2994db80，PostgreSQL 17 与 MySQL 8.4 各两组通过。原有幂等和任务完成用例也通过。

## 验证

```sh
node internal/tools/dialect-smoke.mjs /path/to/dbadmin
```
