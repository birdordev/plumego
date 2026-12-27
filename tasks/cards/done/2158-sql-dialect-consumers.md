# Card 2158 — 验证真实 SQL 方言下的抢占与回收

Milestone: 框架完整度 F8
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: internal/tools
Owned Files: internal/tools/dialect-smoke.mjs, internal/tools/testdata/consumer/dialect_test.go.txt, docs/operations/agent-trials.md
Depends On: 2151、2152

Goal: 验证真实 SQL 方言下的抢占与回收。
Scope: 在临时模块中复用已锁定的驱动版本。每次只运行一个回环测试数据库，退出时销毁容器。
Non-goals: 保持稳定接口、依赖边界与发布状态。
Files: [dialect-smoke.mjs](../../../internal/tools/dialect-smoke.mjs)、[testdata/consumer/dialect_test.go.txt](../../../internal/tools/testdata/consumer/dialect_test.go.txt)。
Tests: PostgreSQL 和 MySQL 各有两个竞争连接，覆盖其他唯一索引、时区、延迟清理、重连与取消。
Docs Sync: [操作与边界](../../../docs/operations/agent-trials.md)。
Done Definition: 通过下列验证，复核质量清单第 26、29、31、41、47、52 项。
Outcome: [F8 验收记录](../../framework-completeness-next.md#4-验收记录)列出本批结果和限制。

## 验证

```sh
node internal/tools/dialect-smoke.mjs "$CASES/dbadmin"
```
