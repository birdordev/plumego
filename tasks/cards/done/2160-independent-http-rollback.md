# Card 2160 — 独立应用经授权写入并由旧版复读

Milestone: 框架完整度 F8
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: internal/tools
Owned Files: internal/tools/mini-saas-upgrade.mjs, internal/tools/cloud-manager-upgrade.mjs, internal/tools/testdata/upgrade/http_test.go.txt, internal/tools/testdata/upgrade/project_test.go.txt, docs/operations/agent-trials.md
Depends On: 2153、2159

Goal: 独立应用经授权写入并由旧版复读。
Scope: 固定业务提交后在临时副本运行，升级前保留基线数据。版本不兼容时恢复备份，整批仍记失败。
Non-goals: 保持稳定接口、依赖边界与发布状态。
Files: [mini-saas-upgrade.mjs](../../../internal/tools/mini-saas-upgrade.mjs)、[cloud-manager-upgrade.mjs](../../../internal/tools/cloud-manager-upgrade.mjs)、[testdata/upgrade/http_test.go.txt](../../../internal/tools/testdata/upgrade/http_test.go.txt)、[testdata/upgrade/project_test.go.txt](../../../internal/tools/testdata/upgrade/project_test.go.txt)。
Tests: Mini SaaS 通过应用 HTTP 路由更新项目，Cloud Manager 通过回环 API 创建项目，旧版复读。
Docs Sync: [操作与边界](../../../docs/operations/agent-trials.md)。
Done Definition: 通过下列验证，复核质量清单第 25、29、30、31、41、46、52 项。
Outcome: [F8 验收记录](../../framework-completeness-next.md#4-验收记录)列出本批结果和限制。

## 验证

```sh
make upgrade-matrix CASES="$CASES" HISTORY="$HISTORY"
make upgrade-review CASES="$CASES" HISTORY="$HISTORY"
```
