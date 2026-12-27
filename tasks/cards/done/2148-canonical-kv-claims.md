# Card 2148 — 统一 KV 幂等键的查重与落盘

Milestone: 框架完整度 F5
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: x/data/idempotency
Owned Files: x/data/idempotency/kv.go, x/data/idempotency/kv_test.go, x/data/idempotency/conformance_test.go, docs/modules/x/data/idempotency/README.md
Depends On: 无

Goal: 同一逻辑键无论是否带首尾空白，只能成功占用一次，并可完成、读取和删除。
Scope: 修正 KV 写入前的键规范化，复用 SQL 行为作对照。先读[清单](../../../x/data/idempotency/module.yaml)。
Non-goals: 不修改稳定接口、依赖、锁机制、请求哈希策略或历史数据。
Files: kv.go、kv_test.go、conformance_test.go 和[模块说明](../../../docs/modules/x/data/idempotency/README.md)。
Tests: 先在共用测试中用带空格键连续写两次，复现两次成功且均读不到。补充反序、全空白、内部空格、跨包装器并发和文件重开。
Docs Sync: 明确新写入规则和旧原始键的人工核查步骤。
Done Definition: 以下验收全部通过。适用质量清单第 28、31、32、41、45–47、52 项。
Outcome: KV 在查重、序列化和写入前统一去除键两端空白。修复前第二次占用仍然成功，完成时返回找不到记录。修复后 KV 与 SQL 共用断言、32 次跨包装器并发抢占、历史记录隔离、重开复读、取消和写入失败测试均通过。未迁移历史原始键。

## 影响和验收

[本地复现](../../framework-completeness-next.md)已确认查重与落盘键不一致。保持存储成功返回为占用确认点，写入报错时允许调用者复读。不要在日志中输出业务键或响应正文。

- [x] 规范化后的键用于查重、记录内容和物理键。混合请求并发占用只有一个赢家，完成后重开可读取同一结果。
- [x] 规范键与历史原始键并存时，完成、删除规范键均不触碰原始记录。保留 SQL 对照测试。
- [x] 操作取消或存储失败不报告成功。测试通过后记录实测结果。

## 验证

```sh
make fmt
go test -race -timeout 60s ./x/data/idempotency
make validate-diff
```
