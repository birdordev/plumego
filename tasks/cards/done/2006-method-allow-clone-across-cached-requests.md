# Card 2006 — 核对匹配缓存预热前后的 Allow 响应头所有权

Milestone: 稳定模块质量复审
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P3
State: done
Primary Module: router
Owned Files: `router/router_contract_test.go`
Depends On: 无

Goal: 两次响应独立，结果与冻结后的路由清单一致。
Scope: 冻结后先请求一次 405，修改该 writer 的 Allow，再用已登记方法将同路径预热，重新发送同样的 405。
Non-goals: 维持稳定公开签名与标准库依赖，将验证限于本卡范围。
Files: `router/router_contract_test.go`。
Tests: 两次响应独立，结果与冻结后的路由清单一致。
Docs Sync: 记录核验结论；只在现有契约文字需要澄清时另提文档变更。
Done Definition: 完成下列验收，记录验证命令、状态及剩余限制。
Outcome: 405 的允许方法无需缓存成功匹配结果，正常方法预热后仍返回相同 Allow，也隔离首次 writer 的改动。

## 证据与影响

第 9 节检查号为 13,23,31,32,37,47，当前证据状态为补证。 [质量规则第 9 节](../../../docs/operations/agent-code-quality-rules.md#L267)

405 的匹配缺失不会写入缓存，允许方法通过 trie 重新计算。可用合法方法预热同路径的正向缓存，核对之后的 Allow。 [router/dispatch.go:324](../../../router/dispatch.go#L324)

[复审报告](../../../docs/baselines/stable-quality-review-999d5e4d.md)

## 验收与验证

- [x] 两次响应独立，结果与冻结后的路由清单一致。
- [x] 记录挂载入口、具体断言和结果。已有测试能覆盖时复用并注明。

```sh
go test -race -timeout 60s ./router
```

## 实施证据

- [TestAllowHeaderDetachedAfterPositiveCacheWarms](../../../router/router_contract_test.go#L1738)
