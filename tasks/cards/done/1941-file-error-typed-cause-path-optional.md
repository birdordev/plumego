# Card 1941 — 核对文件错误分类和路径省略组合

Milestone: 稳定模块质量复审
Recipe: specs/change-recipes/add-acceptance-tests.yaml
Context Package: implementation
Priority: P2
State: done
Primary Module: store
Owned Files: `store/file/coverage_test.go`
Depends On: 无

Goal: 文本形状和原因可按现有契约分类，空路径不会填入其他字段。
Scope: 使用普通虚拟路径和哨兵，不访问磁盘，检查 fmt 与 errors.Is/As。
Non-goals: 维持稳定公开签名与标准库依赖，将验证限于本卡范围。
Files: `store/file/coverage_test.go`。
Tests: 文本形状和原因可按现有契约分类，空路径不会填入其他字段。
Docs Sync: 记录核验结论；只在现有契约文字需要澄清时另提文档变更。
Done Definition: 完成下列验收，记录验证命令、状态及剩余限制。
Outcome: 文件错误的可选路径和固定文本形状明确，typed cause 与底层原因可分别分类，nil receiver 安全。

## 证据与影响

第 9 节检查号为 6,22,25,41。证据状态为补证。

file.Error 带操作、路径与原始原因。需比较 nil wrapper、无路径且有 typed cause 与正常失败记录。 [store/file/errors.go:58](../../../store/file/errors.go#L58)

[复审报告](../../../docs/baselines/stable-quality-review-2b94cf86.md)

## 验收与验证

- [x] 文本形状和原因可按现有契约分类，空路径不会填入其他字段。
- [x] 记录挂载入口、具体断言和结果。已有测试能覆盖时复用并注明。

```sh
go test -race -timeout 60s ./store/file
```

## 实施证据

- [TestFileErrorKeepsOptionalPathAndTypedClassification](../../../store/file/coverage_test.go#L331)

[批次验证与基准](../review-2b94cf86/README.md)
