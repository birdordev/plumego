# Card 2170 — 验证两种数据库的任务完成行为

Milestone: 框架完整度 F10
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: internal/tools
Owned Files: internal/tools/dialect-smoke.mjs, internal/tools/testdata/consumer/dialect_test.go.txt, docs/operations/agent-trials.md
Depends On: 2165、2169

Goal: 从独立归档消费模块验证 SQL 完成记录的可见性、冲突和期限。

Scope: 本地回环容器使用已缓存的驱动、镜像和专用临时数据库。任务表只对键设唯一约束。原有幂等占用测试保留额外唯一索引。

Non-goals: 不写外部项目，不接入业务数据库，不把两个数据库计为两个外部用户。

Files: [运行器](../../../internal/tools/dialect-smoke.mjs)、[测试](../../../internal/tools/testdata/consumer/dialect_test.go.txt)、[操作说明](../../../docs/operations/agent-trials.md)。

Tests: TestDialect 和 TestTaskCompletion。分别使用两个连接，校验未完成行原状、到期后可复用、重复标记不续期和第三个连接复读。

Docs Sync: 记录镜像和外部驱动版本来源，结果按后端分列。

Done Definition: 两种驱动均从本地归档选择指定版本，原断言和新增断言同时通过。复核质量清单第 4、6、26、31、47、52 项。

Outcome: 7da78098b 的 PostgreSQL 17 和 MySQL 8.4 均通过。临时容器已停止，独立模块与专用缓存已清理。

## 验证

```sh
node --check internal/tools/dialect-smoke.mjs
node internal/tools/dialect-smoke.mjs /path/to/dbadmin
```
