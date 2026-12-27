# Card 2150 — 用可编译示例替换失效的发现接入说明

Milestone: 框架完整度 F5
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: x/gateway/discovery
Owned Files: x/gateway/discovery/discovery.go, x/gateway/discovery/example_test.go, docs/modules/x/gateway/discovery/README.md
Depends On: 无

Goal: 外部开发者能从包说明找到使用现有公开构造函数的可运行示例。
Scope: 核对[发现清单](../../../x/gateway/discovery/module.yaml)和[网关入口](../../../x/gateway/entrypoints.go)，以外部测试包演示静态发现、资源关闭和正确的 Consul 构造签名。
Non-goals: 不改变网关的 Watch 失败策略、公开接口或成熟度。不依赖外部集群。
Files: discovery.go、新增 example_test.go 和[发现说明](../../../docs/modules/x/gateway/discovery/README.md)。
Tests: 使用标准 Go Example 的确定性输出验证静态解析。网关装配须可编译，禁止通过固定休眠等待首次快照。
Docs Sync: 删除过期 middleware/proxy 引用与错误的单参数 NewConsul，说明装配方负责关闭代理和发现客户端。
Done Definition: 使用者只需公开 API 即可编译示例。适用质量清单第 29、45、47、52 项。
Outcome: 已用外部测试包的 [ExampleNewStatic 和 ExampleNewConsul](../../../x/gateway/discovery/example_test.go) 替换过期示例。验证静态解析、显式装配和关闭顺序。本地 HTTP 监听器确认 Consul 构造与关闭均无请求，未连接真实集群。

## 影响和验收

[包注释](../../../x/gateway/discovery/discovery.go)已与当前构造签名一致。仅外部测试包引用网关装配入口。

- [x] 对静态地址作确定性断言，区分成功构造和后端就绪。
- [x] 检查构造错误，明确资源所有者与关闭顺序。验证 Consul 构造时不发送外部请求。
- [x] 包说明和模块文档指向同一个可编译示例。

## 验证

```sh
make fmt
go test -race -timeout 60s ./x/gateway/discovery
make validate-diff
```
