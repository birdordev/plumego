# Card 2147 — 验证社区扩展示例

Milestone: 框架完整度与扩展计划 F1
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: internal/checks/community-extension
Owned Files: docs/guides/extending-plumego.md, docs/guides/extension-authoring.md, internal/checks/community-extension/main_test.go, internal/tools/extension-smoke.mjs
Depends On: 2146

Goal: 让唯一的清单示例通过校验和真实安装。
Scope: 在本地文件代理准备两个版本，验证显式挂载、升级和移除。
Non-goals: 不创建远端版本，不引入插件自动装配。
Files: docs/guides/extending-plumego.md, docs/guides/extension-authoring.md, internal/checks/community-extension/main_test.go, internal/tools/extension-smoke.mjs
Tests: TestAuthoringManifest 与本地消费应用。
Docs Sync: [扩展作者指南](../../../docs/guides/extension-authoring.md)。
Done Definition: [计划](../../framework-completeness-plan.md) F1 对应的正反例均通过，质量清单第 6、22、31、45、46、52 项适用。
Outcome: 两个版本的请求均返回预期结果，移除后路由返回 404，构建列表已无该依赖。

## 验证

```sh
make fmt
go test ./internal/checks/community-extension -run TestAuthoringManifest
node internal/tools/extension-smoke.mjs
```
