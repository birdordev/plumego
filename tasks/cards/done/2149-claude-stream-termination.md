# Card 2149 — 区分 Claude 流正常终止和提前断开

Milestone: 框架完整度 F5
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: x/ai/provider
Owned Files: x/ai/provider/claude.go, x/ai/provider/adapters_test.go, x/ai/provider/conformance_test.go, docs/modules/x/ai/provider/README.md
Depends On: 无，行为修改前须完成下述兼容性检查

Goal: 调用者能够区分收到 message_stop 的完整结果和仅收到部分内容的中断。
Scope: 限于 [provider](../../../x/ai/provider/module.yaml) 的 Claude 解析器及本地协议测试。
Non-goals: 不改变通用 StreamReader、公开签名、工具授权、计费和重试策略。不访问真实模型。
Files: claude.go、adapters_test.go、conformance_test.go 和[模块说明](../../../docs/modules/x/ai/provider/README.md)。
Tests: 使用可控 HTTP 传输构造完整帧、无结束帧、半帧、解析错误、读取失败、取消与重复 Next。
Docs Sync: 说明调用方何时可认定完成、如何处理部分结果和关闭响应。
Done Definition: 兼容性结论明确、负例能检出旧行为且验证通过。适用质量清单第 28–30、45–47、52 项。
Outcome: Claude 解析器只在交付匹配的 message_stop 后返回 EOF。旧实现将缺少末帧的断流视为成功，并可能把读取失败误报为 JSON 解析错误。完整帧、截断、错误传播、取消、重复读取、关闭和本地 HTTP 对照均通过，未访问真实模型。

## 影响和验收

[原始复现](../../framework-completeness-next.md)使用的单段文本现作为截断负例。原生命周期测试补齐结束事件。通用 [StreamReader](../../../x/ai/provider/provider.go) 缓存终态，[多模态包装器](../../../x/ai/multimodal/provider.go) 透传错误，[摘要示例](../../../reference/with-ai/internal/handler/summary.go) 只在写入内容并读到 EOF 后确认成功。没有发现要求截断返回成功的公开契约。依赖旧行为的外部消费者应将 io.ErrUnexpectedEOF 视为不完整输出。

- [x] 保留正常流的最后一个事件及后续 EOF。将旧生命周期测试改为完整流，原始输入独立保留为截断负例。
- [x] 明确支持的终止条件。缺少终止标记的干净断流预期为 io.ErrUnexpectedEOF，真实取消、传输和解析错误须保留。
- [x] 重复读取终态稳定，调用者关闭后底层资源释放。错误信息不包含请求内容或凭据。

## 验证

```sh
make fmt
go test -race -timeout 60s ./x/ai/provider
make validate-diff
```
