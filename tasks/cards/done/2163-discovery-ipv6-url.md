# Card 2163 — 让 etcd 发现的 IPv6 实例可被 HTTP 客户端解析

Milestone: 框架完整度 F9
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P1
State: done
Primary Module: x/gateway/discovery
Owned Files: x/gateway/discovery/discovery.go, x/gateway/discovery/discovery_test.go, x/gateway/discovery/etcd_test.go, docs/modules/x/gateway/discovery/README.md
Depends On: 无

Goal: 由 Instance.URL 和 Etcd.Resolve 返回的 IPv6 地址带一对方括号，主机、端口和协议均可回读。

Scope: 复用标准库的主机端口拼接能力，核对裸地址和历史已带括号的地址。保留 IPv4、域名、默认 http 和显式协议。

Non-goals: 不修改发现接口、健康判定、持久数据格式、代理路由或注册校验策略。不依赖真实 etcd 集群。

Files: [discovery.go](../../../x/gateway/discovery/discovery.go)、[discovery_test.go](../../../x/gateway/discovery/discovery_test.go)、[etcd_test.go](../../../x/gateway/discovery/etcd_test.go)、[发现说明](../../../docs/modules/x/gateway/discovery/README.md)。

Tests: 对 2001:db8::1 和端口 8080，验证 url.Parse、Hostname、Port 和 net.SplitHostPort。用 etcdRangeBody 和 newTestEtcd 从健康实例读回同一 URL。加入已括起的地址、IPv4、域名、https 和不健康实例对照。

Docs Sync: 给出 Address 输入约定和完整 URL 示例。与 2162 各自更新对应说明段落。

Done Definition: 公开方法与 etcd 解析结果一致，现有 Consul、Kubernetes、DNS 的 IPv6 测试保持通过。复核清单 6、16、45、46、52。

Outcome: 修复前裸 IPv6 直接调用及 etcd 本地 HTTP 替身均返回无括号的地址。现由标准库构造主机端口和 URL，支持已括起地址及原始区域标识。url.Parse、Hostname、Port、SplitHostPort、健康过滤及发现包全量竞态和 vet 通过。差异预检选择全仓门禁，合并至 F9 汇总。

## 验证

```sh
make fmt
go test -race -timeout 60s ./x/gateway/discovery/...
make validate-diff
```
