# Card 2155 — 统一工具禁用和流取消处理

Milestone: 框架完整度 F7
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: x/ai/provider
Owned Files: x/ai/provider/claude.go, x/ai/provider/openai.go, x/ai/provider/adapters_test.go, docs/modules/x/ai/provider/README.md
Depends On: 2149

Goal: 统一工具禁用和流取消处理。
Scope: Claude 遵守禁用工具的显式选择。OpenAI 在取下一段前检查取消，启动错误不回显上游正文。
Non-goals: 保持稳定接口、依赖边界与发布状态。
Files: [claude.go](../../../x/ai/provider/claude.go)、[openai.go](../../../x/ai/provider/openai.go)、[adapters_test.go](../../../x/ai/provider/adapters_test.go)。
Tests: 本地协议夹具核对流关闭、取消、禁用工具、完整终止与截断。
Docs Sync: [操作与边界](../../../docs/modules/x/ai/provider/README.md)。
Done Definition: 通过下列验证，复核质量清单第 25、26、29、45、46、52 项。
Outcome: [F7 验收记录](../../framework-completeness-next.md#4-验收记录)列出本批结果和限制。

## 验证

```sh
go test -race ./x/ai/provider
```
