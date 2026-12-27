# Card 2176 — 预检临时空间与记录目录峰值

Milestone: 框架完整度 F12
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: internal/tools
Owned Files: internal/tools/upgrade-workspace.mjs, internal/tools/upgrade-matrix.test.mjs
Depends On: 无

Goal: 验证磁盘不足时在展开模块前停止。

Scope: 按可用空间和采样预算计算余量，分组创建目录并在结束时清理。

Non-goals: 不清理共享缓存，不把采样值视为整机占用。

Files: [upgrade-workspace.mjs](../../../internal/tools/upgrade-workspace.mjs)、[upgrade-matrix.test.mjs](../../../internal/tools/upgrade-matrix.test.mjs)。

Tests: Temporary space includes headroom and cannot fall below the measured budget。

Docs Sync: [升级操作手册](../../../docs/operations/agent-trials.md)、[阶段验收](../../framework-completeness-f9-f12.md)。

Done Definition: 核对实际消费方式和失败证据，复核质量清单第 4、6、26、31、47、52 项。

Outcome: 候选 04a26c0d3。预检拒绝模拟的空间不足，异常路径清理测试通过。实测最大采样值 798.9 MiB，来自 Cloud Manager 归档组。

## 验证

```sh
node --test internal/tools/upgrade-matrix.test.mjs
```
