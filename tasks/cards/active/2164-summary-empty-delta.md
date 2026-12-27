# Card 2164 — 空文本增量不应完成订单摘要

Milestone: 框架完整度 F9
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P1
State: active
Primary Module: reference/with-ai
Owned Files: reference/with-ai/internal/handler/summary.go, reference/with-ai/internal/handler/summary_test.go, reference/with-ai/README.md
Depends On: 无

Goal: 订单摘要仅在成功写出至少一个文本字节、正常结束且上下文有效时报告 complete。

Scope: 遵守 [应用说明](../../../reference/with-ai/AGENTS.md)。跳过零长度文本，保留有意义的空格。首字节前仍可返回规范错误，已提交响应后仅用失败尾字段。接纳、完成和失败各自只记一次。

Non-goals: 不改通用 StreamReader、供应商协议、预算扣减、其他路由或认证。无需线上模型、凭据或新依赖。

Files: [summary.go](../../../reference/with-ai/internal/handler/summary.go)、[summary_test.go](../../../reference/with-ai/internal/handler/summary_test.go)、[应用文档](../../../reference/with-ai/README.md)。

Tests: 通过现有 open 注入离线流。仅空文本后 EOF 与无分段相同，返回 503，无 complete。空文本后正常文本可成功，空文本后超时为 504。首段后失败不混入 JSON。覆盖工具拒绝、取消及两租户用量隔离。

Docs Sync: 写明客户端须同时检查正文与尾字段，失败请求仍消耗已接纳的预算。

Done Definition: 四类流的状态码、正文、尾字段和使用量一致，拒绝工具的分支先于跳过空文本。复核清单 21、23、24、25、26、45、46、52。

Outcome: 待执行。3210332d4 注入单个空文本增量后，响应为 200、零字节、complete，完成数 1、失败数 0。应用默认离线示例有两段非空文本。

## 验证

```sh
make fmt
(cd reference/with-ai && go test -race -timeout 60s ./...)
make validate-diff
```
