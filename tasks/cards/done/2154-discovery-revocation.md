# Card 2154 — 撤回终止订阅中的旧目标

Milestone: 框架完整度 F7
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: x/gateway
Owned Files: x/gateway/proxy.go, x/gateway/proxy_test.go, docs/modules/x/gateway/discovery/README.md
Depends On: 2150

Goal: 撤回终止订阅中的旧目标。
Scope: 在订阅退出时撤回全部发现目标，未发布更新时保留最近一次有效快照。
Non-goals: 保持稳定接口、依赖边界与发布状态。
Files: [proxy.go](../../../x/gateway/proxy.go)、[proxy_test.go](../../../x/gateway/proxy_test.go)。
Tests: TestClosedDiscoveryRevokesLastSnapshot 通过订阅退出信号同步，检查目标数归零。
Docs Sync: [操作与边界](../../../docs/modules/x/gateway/discovery/README.md)。
Done Definition: 通过下列验证，复核质量清单第 26、28、29、42、47、52 项。
Outcome: [F7 验收记录](../../framework-completeness-next.md#4-验收记录)列出本批结果和限制。

## 验证

```sh
go test -race ./x/gateway/...
```
