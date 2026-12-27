# with-ai Scenario Reference

`reference/with-ai` is a non-canonical scenario reference.

It shows the safe first path for AI service work using only the stable-tier
`x/ai` subpackages: `provider`, `session`, `streaming`, and `tool`.

The root `x/ai` family remains experimental. This scenario reference uses mock/offline
behavior and does not call live providers.

## What It Demonstrates

- mock-backed provider completion
- in-memory AI session state
- allow-listed tool execution
- explicit stream manager ownership
- normal Plumego route registration and `contract` responses

## Routes

- `POST /api/chat`
- `GET /api/ai/status`
- `POST /api/ai/order-summary` 流式输出模拟订单 1 的两段摘要。零长度文本会跳过，空格原样保留。客户端读到非空正文并收到 `Summary-Status: complete` 尾部字段才算成功。供应商上下文限时五秒，首字节前超时返回 504，无文本即结束返回 503。已开始输出时，失败只标记 `Summary-Status: failed`，不追加 JSON。断流或缺少成功尾字段时应丢弃结果。摘要禁止调用任何工具，聊天仅允许 echo。
- `GET /api/ai/order-summary/usage` 返回当前租户接纳、剩余、完成和失败次数。每次接纳扣一次，包括供应商失败和客户端断流。每租户限 20 次，耗尽返回 429。重启清零，计数只在单进程有效，不能用于真实模型结算。

默认使用一个公开离线演示租户。设置两个不同的非空环境变量 `SUMMARY_RED_TOKEN` 和 `SUMMARY_BLUE_TOKEN` 后，两条摘要路由均按 Bearer 凭据识别租户。只设置一个或两个值相同会阻止启动。其他演示路由仍公开。建议绑定 `APP_ADDR=127.0.0.1:8086`。

在本目录运行 `go test -race ./...` 验证预算并发、租户隔离、工具拒绝、取消和超时。测试使用固定模拟数据，无需模型账号。

## Run

```bash
cd reference/with-ai
go run .
```
