# Card 2152 — 核对生成项目实际使用的框架版本

Milestone: 框架完整度 F6
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: internal/tools
Owned Files: internal/tools/local-module.mjs, internal/tools/local-module.test.mjs, internal/tools/reference-upgrade.mjs, internal/tools/application-smoke.mjs, docs/operations/agent-trials.md
Depends On: 无

Goal: 核对生成项目实际使用的框架版本。
Scope: 从同一个 CLI 生成两组应用，归档仅来自干净提交，逐项核对构建列表。
Non-goals: 保持稳定接口、依赖边界与发布状态。
Files: [local-module.mjs](../../../internal/tools/local-module.mjs)、[local-module.test.mjs](../../../internal/tools/local-module.test.mjs)、[reference-upgrade.mjs](../../../internal/tools/reference-upgrade.mjs)、[application-smoke.mjs](../../../internal/tools/application-smoke.mjs)。
Tests: 选错版本、路径替换或缺失业务探针必须失败。两组均验证 canonical 二次启动和订单变更。
Docs Sync: [操作与边界](../../../docs/operations/agent-trials.md)。
Done Definition: 通过下列验证，复核质量清单第 29、45、46、50、52 项。
Outcome: [F6 验收记录](../../framework-completeness-next.md#4-验收记录)列出本批结果和限制。

## 验证

```sh
node --test internal/tools/local-module.test.mjs
node internal/tools/application-smoke.mjs --matrix
node internal/tools/reference-upgrade.mjs
```
