# Card 2177 — 分离固定消费项目与当前应用

Milestone: 框架完整度 F12
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: internal/tools
Owned Files: internal/tools/reference-upgrade.mjs
Depends On: 2176

Goal: 用同一候选验证六个固定版本应用和三份当前应用源码。

Scope: 检查基线、候选、回退的实际版本。独立核对当前应用的关键测试已执行。

Non-goals: 不将当前应用计入固定消费组，不接入生产数据库。

Files: [reference-upgrade.mjs](../../../internal/tools/reference-upgrade.mjs)。

Tests: TestSummaryEmptyDeltas、TestSummaryEmptyDeltaThenTimeout、TestResultDeduperRejectsInvalidScope、TestTwoProcessCancellationRecovery、TestAcceptanceFailureIsolation。

Docs Sync: [升级操作手册](../../../docs/operations/agent-trials.md)、[阶段验收](../../framework-completeness-f9-f12.md)。

Done Definition: 核对实际消费方式和失败证据，复核质量清单第 4、6、26、31、47、52 项。

Outcome: 候选 04a26c0d3。固定消费项目 18/18、当前应用 3/3，调度器丢失确认的独立 PostgreSQL 17 竞态测试通过两轮。

## 验证

```sh
node internal/tools/reference-upgrade.mjs 3210332d45929645da6837ed2ec937a477fbb23d
```
