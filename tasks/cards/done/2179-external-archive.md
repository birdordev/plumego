# Card 2179 — 验证独立业务项目归档升级与回退

Milestone: 框架完整度 F12
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: internal/tools
Owned Files: internal/tools/local-module.mjs, internal/tools/mini-saas-upgrade.mjs, internal/tools/cloud-manager-upgrade.mjs
Depends On: 2176

Goal: 从固定的应用提交验证源码替换和无替换归档的授权写入与回退复读。

Scope: 两组各自保留临时业务状态跨越三个版本阶段。Cloud Manager 另有缺库拒绝探针。

Non-goals: 不写入外部项目，不承诺生产数据降级。

Files: [local-module.mjs](../../../internal/tools/local-module.mjs)、[mini-saas-upgrade.mjs](../../../internal/tools/mini-saas-upgrade.mjs)、[cloud-manager-upgrade.mjs](../../../internal/tools/cloud-manager-upgrade.mjs)。

Tests: TestUpgradeHTTP、TestUpgradeProject、临时 PostgreSQL 授权项目接口和缺库验证。

Docs Sync: [升级操作手册](../../../docs/operations/agent-trials.md)、[阶段验收](../../framework-completeness-f9-f12.md)。

Done Definition: 核对实际消费方式和失败证据，复核质量清单第 4、6、26、31、47、52 项。

Outcome: 候选 04a26c0d3。源码替换和归档各两项通过。Mini SaaS 通过测试 KV 桥接数据，Cloud Manager 使用独立 PostgreSQL 17 临时库。

## 验证

```sh
make upgrade-matrix CASES=/path/to/plumego-cases HISTORY=.local/upgrade-history.jsonl
```
