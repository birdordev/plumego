# Card 2144 — 固定社区扩展校验与安装使用的模块版本

Milestone: 框架完整度与扩展计划 F1
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: cmd/plumego
Owned Files: cmd/plumego/commands/add.go, cmd/plumego/commands/add_test.go, docs/guides/extension-authoring.md
Depends On: 无

Goal: 同一次添加扩展时，下载、校验、传入 go get 的目标和成功报告都使用同一对已解析的模块路径与版本。
Scope: 仅调整 AddCmd 的模块身份校验、命令参数与回归测试。独立模块说明见 [MODULE.md](../../../cmd/plumego/MODULE.md)。
Non-goals: 不修改稳定 API、依赖、清单格式和扩展装配方式。不自动恢复可能包含本地修改的模块文件。
Files: [add.go](../../../cmd/plumego/commands/add.go)、[add_test.go](../../../cmd/plumego/commands/add_test.go)、[作者指南](../../../docs/guides/extension-authoring.md)。
Tests: 先用 fakeAddRunner 复现默认 latest 在安装步骤重新传入，再覆盖显式版本、路径不一致、空版本和下载结果版本不一致。校验失败时断言未执行 go get。
Docs Sync: 在作者指南说明浮动查询的解析时机与失败条件，保留原命令和输出字段。
Done Definition: 下列断言和验证全部通过，固定版本的现有成功路径与清单拒绝测试无回归。
Outcome: 解析、下载、安装及结果均核对同一模块身份。拒绝工作区和目标模块替换。选中版本偏移时返回失败并报告模块文件变化。TestAddPinsResolvedVersion、TestAddRejectsOverridesAndWrongIdentity 和 TestAddReportsConsumerChangesOnMismatch 均通过。

## 依据与验收

[计划](../../framework-completeness-plan.md) · 质量清单第 6、22、31、45、46、52 项。
修复前 add 以 resolvedVersion 下载，却把最初的 target 传给 runGoGet。校验和安装之间若发布新版本，两个目标可能不同。

- [x] 默认或显式 latest 解析为 v0.1.0 时，后续下载和安装目标均为同一路径的 @v0.1.0。报告返回 v0.1.0。
- [x] 解析结果缺少具体版本、模块路径不符或下载结果与解析结果不符时，命令失败，不返回成功报告。不得用 latest 补齐缺失的版本。
- [x] 使用本地模拟执行器，无需公共代理。避免声称 go get 之前的 Go 命令绝不触及 go.sum。

## 验证

从仓库根目录依次执行。

```sh
make fmt
(cd cmd/plumego && go test -race -timeout 60s ./commands -run '^TestAdd')
make validate-diff
```
