# Card 2153 — 拒绝过期或拼接的升级记录

Milestone: 框架完整度 F6
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: internal/tools
Owned Files: internal/tools/upgrade-matrix.mjs, internal/tools/upgrade-matrix.test.mjs, internal/tools/local-module.mjs, Makefile, docs/operations/agent-trials.md
Depends On: 2152

Goal: 拒绝过期或拼接的升级记录。
Scope: 在批次开始前锁定两个业务提交。逐阶段核对消费者、选版、替换场景及业务探针。
Non-goals: 保持稳定接口、依赖边界与发布状态。
Files: [upgrade-matrix.mjs](../../../internal/tools/upgrade-matrix.mjs)、[upgrade-matrix.test.mjs](../../../internal/tools/upgrade-matrix.test.mjs)、[local-module.mjs](../../../internal/tools/local-module.mjs)。
Tests: 跨批次、旧提交、重跑失败、错序、错误来源和缺项的复核结果均为失败。
Docs Sync: [操作与边界](../../../docs/operations/agent-trials.md)。
Done Definition: 通过下列验证，复核质量清单第 28、45、46、50、52 项。
Outcome: [F6 验收记录](../../framework-completeness-next.md#4-验收记录)列出本批结果和限制。

## 验证

```sh
node --test internal/tools/upgrade-matrix.test.mjs
```
