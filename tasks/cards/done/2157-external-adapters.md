# Card 2157 — 从外部应用替换发现和流式提供方

Milestone: 框架完整度 F7
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: internal/tools
Owned Files: internal/tools/adapter-smoke.mjs, internal/tools/testdata/consumer/service.go.txt, internal/tools/testdata/consumer/discovery_test.go.txt, internal/tools/testdata/consumer/provider_test.go.txt, docs/operations/agent-trials.md
Depends On: 2152、2154、2155

Goal: 从外部应用替换发现和流式提供方。
Scope: 仅改装配，业务文件按字节对比。通过公开接口挂载发现客户端，使用本地 HTTP 协议替身。
Non-goals: 保持稳定接口、依赖边界与发布状态。
Files: [adapter-smoke.mjs](../../../internal/tools/adapter-smoke.mjs)、[testdata/consumer/service.go.txt](../../../internal/tools/testdata/consumer/service.go.txt)、[testdata/consumer/discovery_test.go.txt](../../../internal/tools/testdata/consumer/discovery_test.go.txt)、[testdata/consumer/provider_test.go.txt](../../../internal/tools/testdata/consumer/provider_test.go.txt)。
Tests: 忽略空快照的错误实现必须失败。正常实现停止订阅，错误流不会提交部分文本。
Docs Sync: [操作与边界](../../../docs/operations/agent-trials.md)。
Done Definition: 通过下列验证，复核质量清单第 25、26、29、45、46、47、52 项。
Outcome: [F7 验收记录](../../framework-completeness-next.md#4-验收记录)列出本批结果和限制。

## 验证

```sh
node internal/tools/adapter-smoke.mjs
node internal/tools/extension-smoke.mjs
```
