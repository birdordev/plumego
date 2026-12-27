# Card 2145 — 核对扩展导入路径

Milestone: 框架完整度与扩展计划 F1
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: cmd/plumego
Owned Files: cmd/plumego/commands/add.go, cmd/plumego/commands/add_test.go
Depends On: 2144

Goal: 按解析后的 Go 路径执行精确包匹配。
Scope: 普通、原始与转义字面量，同名前缀与语法错误。
Non-goals: 不扩大禁止包集合。
Files: cmd/plumego/commands/add.go, cmd/plumego/commands/add_test.go
Tests: TestAddImportLiterals 和 TestAddForbiddenImportExitsBeforeGoGet。
Docs Sync: [扩展作者指南](../../../docs/guides/extension-authoring.md)。
Done Definition: [计划](../../framework-completeness-plan.md) F1 对应的正反例均通过，质量清单第 6、22、31、45、46、52 项适用。
Outcome: 三种等价导入均能拦截，同名前缀保持合法，解析失败返回错误。

## 验证

```sh
make fmt
(cd cmd/plumego && go test -race ./commands -run "^TestAdd")
```
