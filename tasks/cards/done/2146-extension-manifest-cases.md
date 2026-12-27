# Card 2146 — 统一清单行为样本

Milestone: 框架完整度与扩展计划 F1
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: internal/checks/community-extension
Owned Files: internal/checks/community-extension/main.go, internal/checks/community-extension/main_test.go, internal/checks/community-extension/testdata/manifests.json, cmd/plumego/commands/add.go, cmd/plumego/commands/add_test.go
Depends On: 2145

Goal: 作者与消费者按同一组样本核验共同字段。
Scope: 共用 JSON 测试表，校验必填字段、枚举、列表、声明与禁止路径。
Non-goals: 不跨模块导入解析器，不执行清单中的命令。
Files: internal/checks/community-extension/main.go, internal/checks/community-extension/main_test.go, internal/checks/community-extension/testdata/manifests.json, cmd/plumego/commands/add.go, cmd/plumego/commands/add_test.go
Tests: TestSharedManifestCases 和 TestAddSharedManifestCases。
Docs Sync: [扩展作者指南](../../../docs/guides/extension-authoring.md)。
Done Definition: [计划](../../framework-completeness-plan.md) F1 对应的正反例均通过，质量清单第 6、22、31、45、46、52 项适用。
Outcome: 两端均通过 20 个样本，包括空白维护者和空白命令。覆盖共同规则，不承诺支持所有 YAML 语法。

## 验证

```sh
make fmt
go test ./internal/checks/community-extension
(cd cmd/plumego && go test ./commands -run TestAddSharedManifestCases)
```
