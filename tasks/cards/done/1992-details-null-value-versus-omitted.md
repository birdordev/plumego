# Card 1992 — 核对健康详情中显式 null 和空详情的 JSON 差异

Milestone: 稳定模块质量复审
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P3
State: done
Primary Module: health
Owned Files: `health/json_contract_test.go`
Depends On: 无

Goal: 省略与显式 null 符合公开模型，结果可确切解码。
Scope: 编码 nil map、空 map 和带 nil 值普通键三种健康状态。
Non-goals: 维持稳定公开签名与标准库依赖，将验证限于本卡范围。
Files: `health/json_contract_test.go`。
Tests: 省略与显式 null 符合公开模型，结果可确切解码。
Docs Sync: 记录核验结论；只在现有契约文字需要澄清时另提文档变更。
Done Definition: 完成下列验收，记录验证命令、状态及剩余限制。
Outcome: 克隆后的 nil 与空 Details 均省略。非空 Details 仍可以显式输出 null 条目。

## 证据与影响

第 9 节检查号为 6,16,31,42，当前证据状态为补证。 [质量规则第 9 节](../../../docs/operations/agent-code-quality-rules.md#L267)

Details 的容器可省略，容器内的合法 nil 值仍有字段语义。Clone 后的编码需核对。 [health/core.go:45](../../../health/core.go#L45)

[复审报告](../../../docs/baselines/stable-quality-review-999d5e4d.md)

## 验收与验证

- [x] 省略与显式 null 符合公开模型，结果可确切解码。
- [x] 记录挂载入口、具体断言和结果。已有测试能覆盖时复用并注明。

```sh
go test -race -timeout 60s ./health
```

## 实施证据

- [TestHealthDetailsExplicitNullSurvivesCloneAndEncoding](../../../health/json_contract_test.go#L299)
