# Card 2174 — 验证流与服务发现协同排空

Milestone: 框架完整度 F11
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: internal/tools
Owned Files: internal/tools/adapter-smoke.mjs, internal/tools/testdata/consumer/drain_test.go.txt, docs/operations/agent-trials.md
Depends On: 无

Goal: 验证停止接流、撤回服务地址、终态持久化和关闭依赖的先后顺序。

Scope: 独立消费模块中运行回环 HTTP 服务、网关、受控发现客户端和文件 KV。用首帧和关闭信号控制两种退出。

Non-goals: 不修改生产参考的依赖边界，不扩大核心 API。

Files: [adapter-smoke.mjs](../../../internal/tools/adapter-smoke.mjs)、[drain_test.go.txt](../../../internal/tools/testdata/consumer/drain_test.go.txt)。

Tests: TestStreamDrain 的 complete 和 cancelled 子测试。

Docs Sync: [独立消费验证](../../../docs/operations/agent-trials.md)。

Done Definition: 新请求受拒，在途请求写一次终态，关闭响应体并取消订阅，按顺序释放依赖，重开可读。复核质量清单第 6、22、26、28、31、41、47、52 项。

Outcome: 21e06d350，两组各复跑五次，并通过独立归档消费验证。业务文件未改动。

## 验证

```sh
node internal/tools/adapter-smoke.mjs
```
