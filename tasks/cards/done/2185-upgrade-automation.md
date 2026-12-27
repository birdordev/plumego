# Card 2185 — 串行复核固定消费者和双版本模板

Milestone: 框架完整度 F13
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: internal/tools
Owned Files: internal/tools/compatibility.mjs, internal/tools/compatibility.test.mjs, internal/tools/local-module.mjs, internal/tools/application-smoke.mjs, internal/tools/upgrade-workspace.mjs
Depends On: 2184

Goal: 核对消费提交、实际依赖、模板分母和业务阶段，分离仓库内与完整批次，回收临时目录。

Scope: 独立复核每个阶段的实际选版、提交、业务探针和资源清理。

Files: [compatibility.mjs](../../../internal/tools/compatibility.mjs)、[compatibility.test.mjs](../../../internal/tools/compatibility.test.mjs)、[local-module.mjs](../../../internal/tools/local-module.mjs)、[application-smoke.mjs](../../../internal/tools/application-smoke.mjs)、[upgrade-workspace.mjs](../../../internal/tools/upgrade-workspace.mjs)。

Non-goals: 不推送远端，不把个人机器上的业务应用纳入公共 CI。

Tests: compatibility.test.mjs、upgrade-matrix.test.mjs。

Docs Sync: [F13 验收](../../framework-completeness-f13.md)。

Done Definition: 验证上述行为并复核质量清单第 6、29、35、46、50、52 项。

Outcome: f195d1b64、dad65cf26。验证通过，执行条件及范围见阶段验收。

## 验证

```sh
node --test internal/tools/compatibility.test.mjs internal/tools/upgrade-matrix.test.mjs\nmake compatibility-full CASES=/path/to/plumego-cases
```
