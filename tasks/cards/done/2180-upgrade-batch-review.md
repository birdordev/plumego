# Card 2180 — 拒绝混用批次和错误选版

Milestone: 框架完整度 F12
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: internal/tools
Owned Files: internal/tools/upgrade-matrix.mjs, internal/tools/upgrade-matrix.test.mjs
Depends On: 2179

Goal: 只认可同一候选、同一组消费提交和同一工具链的四项完整记录。

Scope: 复核组别、应用顺序、选版、回退、业务探针和数据类型。历史比较也区分场景。

Non-goals: 不将本地历史当成签名证明。

Files: [upgrade-matrix.mjs](../../../internal/tools/upgrade-matrix.mjs)、[upgrade-matrix.test.mjs](../../../internal/tools/upgrade-matrix.test.mjs)。

Tests: Archive selection must match the candidate and cannot borrow source results、Review requires a single complete latest batch for current application heads。

Docs Sync: [升级操作手册](../../../docs/operations/agent-trials.md)、[阶段验收](../../framework-completeness-f9-f12.md)。

Done Definition: 核对实际消费方式和失败证据，复核质量清单第 4、6、26、31、47、52 项。

Outcome: 候选 04a26c0d3。修复前源码证据可冒充归档结果。修复后当前四项完整批次通过，8 个实测记录变体均被拒绝。

## 验证

```sh
node --test internal/tools/upgrade-matrix.test.mjs
make upgrade-review CASES=/path/to/plumego-cases HISTORY=.local/upgrade-history.jsonl
```
