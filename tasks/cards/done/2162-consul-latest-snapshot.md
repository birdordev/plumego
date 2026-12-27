# Card 2162 — 让 Consul 慢订阅者取得最新快照

Milestone: 框架完整度 F9
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: x/gateway/discovery
Owned Files: x/gateway/discovery/consul.go, x/gateway/discovery/consul_test.go, docs/modules/x/gateway/discovery/README.md
Depends On: 无

Goal: Consul 发布新快照时替换仍在队列里的旧快照，慢订阅者不阻塞其他订阅者。

Scope: 只调整单槽满时的投递策略。对齐同包轮询适配器的最新值语义，保持每个接收者独占切片。先记录现有测试中保留首值的预期及兼容影响。

Non-goals: 不改变首轮查询时间、重复通知频率、代理重连或在途请求。不承诺交付每次变化。

Files: [consul.go](../../../x/gateway/discovery/consul.go)、[consul_test.go](../../../x/gateway/discovery/consul_test.go)、[发现说明](../../../docs/modules/x/gateway/discovery/README.md)。

Tests: 将 TestConsulNotificationsOwnEndpointSlices 的切片隔离断言与队列策略分离。两次发布之间仅读取快订阅者，慢订阅者应只读到 B。覆盖 A 到空、空到 B、瞬时错误、源切片修改、取消与 Close 并发。同步到发布完成再读取，避免对在途接收作假设。

Docs Sync: 说明快照可合并，消费者不能依赖中间状态。若有必须逐条投递的调用者，停下来记录兼容决策。

Done Definition: 两类订阅者都能收敛到最后一次有效状态。撤回不丢失，无共享切片、阻塞或关闭后发送。复核清单 6、28、29、32、34、35、47、52。

Outcome: 旧实现慢订阅者在 A→B 保留 A，空→B 保留空。代理按完整快照应用，无逐条事件依赖。改为持锁替换单槽内未读值，保留独立切片、首次查询时机与瞬时错误处理。快慢订阅、空撤回、恢复、取消和关闭并发经两轮竞态测试及 vet 通过。差异预检选择全仓门禁，合并至 F9 汇总。

## 验证

```sh
make fmt
go test -race -count=2 -timeout 60s ./x/gateway/discovery/...
make validate-diff
```
