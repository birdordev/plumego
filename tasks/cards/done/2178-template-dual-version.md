# Card 2178 — 验证同一 CLI 的双版本模板

Milestone: 框架完整度 F12
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: internal/tools
Owned Files: internal/tools/application-smoke.mjs
Depends On: 2176

Goal: 用同一份 CLI 验证 11 个模板的默认依赖和候选归档。

Scope: 复核模板清单、生成项目、选版、门禁、就绪、业务请求、退出。标准模板增加重启与业务交接。

Non-goals: 不向公共代理发布。

Files: [application-smoke.mjs](../../../internal/tools/application-smoke.mjs)。

Tests: 模板双版本矩阵与标准模板故意破坏路由和测试的负例。

Docs Sync: [升级操作手册](../../../docs/operations/agent-trials.md)、[阶段验收](../../framework-completeness-f9-f12.md)。

Done Definition: 核对实际消费方式和失败证据，复核质量清单第 4、6、26、31、47、52 项。

Outcome: 候选 04a26c0d3。首次放入仓库内，默认组被自动添加替换，11 项拒绝。恢复在仓库外运行后，两个版本各 11 项通过。

## 验证

```sh
node internal/tools/application-smoke.mjs --matrix
```
