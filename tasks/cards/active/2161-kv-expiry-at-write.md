# Card 2161 — 阻止已到期的 KV 占用和完成写入

Milestone: 框架完整度 F9
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: active
Primary Module: x/data/idempotency
Owned Files: x/data/idempotency/kv.go, x/data/idempotency/kv_test.go, docs/modules/x/data/idempotency/README.md
Depends On: 无

Goal: KV 适配器在提交写请求前已观察到过期时，不返回成功，不把有限期限转成底层的永久记录。

Scope: 在共享锁内检查最终写入所需的剩余时间。区分未设期限、仍有效和恰好或已经到期。占用与完成共用判断，保留现有错误分类和取消传播。

Non-goals: 不改稳定 Store、KV 引擎、SQL 或历史数据。不承诺底层排队或落盘完成时租期仍有效。

Files: [kv.go](../../../x/data/idempotency/kv.go)、[kv_test.go](../../../x/data/idempotency/kv_test.go)、[使用说明](../../../docs/modules/x/data/idempotency/README.md)。

Tests: 先用真实临时 KV 和分步时钟重现。首次检查未到期，写前时间恰达期限或超过期限。断言 PutIfAbsent 返回 false 和 ErrExpired，原始键不存在。对已有占用，在读取后跨过期限，Complete 必须匹配 ErrNotFound，不能写入已完成的响应。另测无期限、正 TTL、取消和两个包装器并发竞争。用通道同步，禁止真实等待。

Docs Sync: 写明调用者可判断的提交边界，以及成功之后键仍可能自然过期。

Done Definition: 原始键、适配器读回和返回值三者一致。合法重试仅一个赢家。复核质量清单 6、22、26、28、31、32、41、47、52。单独提交可回退。

Outcome: 待执行。3210332d4 上占用返回 true，随后 Get 未命中，底层 Get 成功。完成分支待验证。

## 验证

```sh
make fmt
go test -race -count=2 -timeout 60s ./x/data/idempotency/...
make validate-diff
```
