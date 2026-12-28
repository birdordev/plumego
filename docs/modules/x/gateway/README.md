# x/gateway

## Purpose

`x/gateway` is the only app-facing extension surface for gateway and edge transport work.

## v1 Status

- `beta` in the Plumego v1 support matrix
- Included in repository release scope with beta compatibility obligations
- Promoted at `v0.2.0` after release-backed evidence showed no exported
  `x/gateway/*` API changes across refs `d2c25c3` and `ec70358`, with `edge`
  owner sign-off recorded in `docs/baselines/extension/x-gateway.md`

## Use this module when

- the task is reverse proxy behavior
- the task is gateway routing, rewriting, or balancing
- edge transport adapters or gateway-local health behavior are involved

## Do not use this module for

- application bootstrap
- reusable resource-interface conventions
- business-specific gateway policy hidden in shared helpers

## First files to read

- `x/gateway/module.yaml`
- `x/gateway/entrypoints.go`
- `specs/extension-taxonomy.yaml`

## Main risks when changing this module

- proxy behavior regression
- transport determinism regression
- hidden global state in adapters

## Boundary rules

- `x/gateway` is the only app-facing surface for edge transport work; do not duplicate gateway routing logic in stable `router` or stable `middleware`
- keep circuit breaker, retry, and balancer state instance-scoped; do not introduce package-level globals or implicit registration at import time
- keep proxy rewrite, transform, and cache adapters contained within `x/gateway/*` subpackages; do not push edge-transport policy into stable roots
- do not couple discovery (`x/gateway/discovery`) selection to gateway-only defaults; discovery backend choice belongs to the caller's wiring
- keep `RegisterRoute` and `RegisterProxy` explicit about invalid args: nil routers, blank paths, and nil handlers must return errors instead of hiding app wiring mistakes

Call `Proxy.Close` to cancel in-flight HTTP, SSE and WebSocket requests, stop
discovery and health checks, and release idle connections. Before headers,
shutdown and new requests on a closed proxy use `ErrNoHealthyBackends`
(default HTTP 503). A committed stream ends without a retry or second error
body. The application owns server shutdown and handler draining. Custom
hooks must honor the request context. The discovery provider is borrowed.

`Config.Validate` and `New` reject negative timeouts, intervals and retry
settings, overflowing retry delays, invalid expected health statuses and
out-of-range or NaN thresholds on enabled breakers with `ErrInvalidConfig`.
Static and discovered targets require a hostname and an HTTP, HTTPS, WS or
WSS scheme. Invalid discovery updates leave the previous pool intact.
Removing a target releases its idle transport. An admitted request may
finish without recreating a retained pool for the retired URL.
Zero retry count and backoff select two retries and a 100 ms base delay.

For WebSocket upgrades, HTTPS backends use TLS with the transport's
`TLSClientConfig` and HTTP/1.1 ALPN. The upgrade uses the configured proxy
timeout and validates the upstream certificate under the transport's TLS policy.

WebSocket 升级沿用 HTTP 请求修改器，转发 Cookie、Origin 等端到端头，并移除
`Connection` 指定的逐跳头。应用拒绝升级时，网关转发原来的 HTTP 状态及响应，
已发送的升级请求不会重试，因为上游可能已经消费一次性凭据。关闭网关会结束
仍在运行的 WebSocket 隧道。

For HTTP forwarding, `RetryCount` allows another attempt before the response
is committed when both the incoming and forwarded requests are bodyless and
use `GET`, `HEAD`, `OPTIONS`, or `TRACE`. A transport failure can leave an upstream
write in an unknown state. An `Idempotency-Key` or `X-Idempotency-Key` is forwarded for the
application to evaluate. A bodyless write uses a fresh upstream connection if
it carries either key or is rewritten to a safe method. This prevents an
implicit replay on a reused connection.

主动健康检查失败后，网关停止选择该后端。先前发出的请求仍可完成并计入统计，其结果不会解除主动探测造成的阻断。后续主动探测成功或显式调用 `SetHealthy(true)` 后，后端可重新接收流量。

对滚动切换或扩容时需要先验证就绪的网关，将 `GatewayConfig.RequireInitialHealth` 设为 `true`，并配置 `HealthCheck`，例如将检查路径设为 `/readyz`。静态和新发现的后端均须先通过主动检查，全部不可用时返回 503。发现新地址会触发一轮检查。已保留的后端继续使用现有健康状态。此模式下，探测与转发使用相同的上游传输配置，包括私有 TLS 信任。WebSocket 地址分别以对应的 HTTP 或 HTTPS 协议探测。自定义负载均衡器应从健康后端中选择。该选项默认关闭。

## Current test coverage

- `newBackendCircuitBreaker`: nil-config defaults (closed state), explicit config, Trip/Reset lifecycle
- `NewGateway`, `NewGatewayBackendPool` (valid URLs, invalid URL error), `NewGatewayProtocolRegistry`
- `RegisterRoute`: valid wiring (route reachable), nil router error, blank path error, nil handler error
- `RegisterProxy`: valid proxy wiring with live test server, nil router error, blank path error
- balancer, backend, health, proxy, rewrite, transform, cache, and protocolmw subpackages each have dedicated test files

## Runnable edge example

`x/gateway/example_test.go` shows the recommended app-facing path: create a
router in app-local wiring, call `RegisterProxy` with an explicit backend target,
and handle invalid dynamic configuration as an error. Discovery remains
caller-owned; the example does not install a discovery default.

Core app examples should use the current explicit lifecycle: build from
`core.DefaultConfig()`, call `core.New(cfg, core.AppDependencies{...})`, register
gateway handlers through `app.Any` or `app.AddRoute`, then prepare and serve via
`Prepare` and `Server`. Do not use removed raw router escape hatches in examples.

## Beta readiness

`x/gateway` satisfies the current coverage and boundary portions of
`docs/reference/extension-stability-policy.md`: gateway construction, backend pools,
proxy registration, route registration, circuit-breaker lifecycle, balancer,
backend, health, rewrite, transform, cache, and protocol middleware behavior
have focused tests.

The module is beta. The beta evidence in
`docs/baselines/extension/x-gateway.md` records two release refs, matching API
snapshots, no exported API changes, and `edge` owner sign-off. Discovery
backend selection remains caller-owned and must not become a gateway default.

## Canonical change shape

- keep gateway behavior explicit and adapter-local
- use `x/gateway` as the only app-facing entrypoint for edge transport work
- handle configuration errors from `NewGateway` or `RegisterProxy`
- `Backend.SetCircuitBreaker` can replace or clear a breaker during requests. Each `Execute` call uses one snapshot and releases the backend lock before calling the breaker.
- route reusable resource-interface work to `x/rest`
- protocol middleware default error responses use stable codes and safe stage details; raw adapter, transform, executor, encoder, and read errors remain available only to caller-provided error hooks

## Subordinate packages

Open subordinate packages only when the task is already narrower than the
app-facing gateway entrypoint.

### `x/gateway/discovery`

Use `x/gateway/discovery` for service lookup, resolver behavior, and explicit
discovery adapters selected by caller wiring. It is not an application
bootstrap surface and does not install gateway defaults.

Start with:

- `x/gateway/discovery/module.yaml`
- `specs/task-routing.yaml`
- `specs/extension-taxonomy.yaml`

Public constructors:

- `NewStatic`
- `NewConsul`
- `NewKubernetes`
- `NewEtcd`
- `NewDNS`

Available backends:

| Backend | Constructor | Notes |
| --- | --- | --- |
| `Static` | `NewStatic(services)` | Fixed URL map for tests and simple deployments |
| `Consul` | `NewConsul(address, ConsulConfig)` | HashiCorp Consul health API with long-poll watching |
| `Kubernetes` | `NewKubernetes(KubernetesConfig)` | Kubernetes Endpoints API with in-cluster credential auto-detection |
| `Etcd` | `NewEtcd(endpoints, EtcdConfig)` | etcd v3 HTTP gateway with explicit registration and health updates |
| `DNS` | `NewDNS(DNSConfig)` | 按服务名称轮询 A/AAAA 地址，适用于返回各副本 IP 的 DNS |

All backends implement the `Discovery` interface. `Resolve` returns backend
URLs and `Watch` delivers backend-list updates. The proxy applies the
same circuit breaker configuration to static and discovered backends. A
discovery snapshot retains health and breaker state for URLs still present;
removing a URL discards its state. `Register`,
`Deregister`, and `Health` are supported by etcd. Static, Kubernetes, and DNS return
`ErrNotSupported` for unsupported mutation operations.

在云管 API 的 Compose 网络内，用 `discovery.NewDNS(discovery.DNSConfig{Port: 8096})` 创建发现实例，把它传入 `GatewayConfig.Discovery`，并把 `ServiceName` 设为 `api`。同时启用 `RequireInitialHealth` 和 `HealthCheck: &gateway.HealthCheckConfig{Path: "/readyz"}`，让新发现的后端地址先通过主动检查再接收流量。关闭时先关闭网关，再关闭发现实例。

轮询默认每 5 秒一次，单次解析默认最多 2 秒。DNS 暂时不可用时保留最近一次确认的地址，查询确认无地址时清空后端，后续轮询仍继续。此方式需要 DNS 直接返回各副本 IP。两个轮询之间若有副本复用同一 IP，则由定期健康检查判断该地址是否就绪。上游使用 HTTPS 或 WSS 时，通过 `Transport.TLSClientConfig.ServerName` 指定证书中的服务名，并使用相应的受信任 CA。

Validate narrow discovery work with:

- `go test -race -timeout 60s ./x/gateway/discovery/...`
- `go test -timeout 20s ./x/gateway/discovery/...`
- `go vet ./x/gateway/discovery/...`

### `x/gateway/ipc`

Use `x/gateway/ipc` for explicit inter-process transport behavior and
client/server communication between processes. Do not use it as a substitute
for in-process messaging (`x/messaging/pubsub`) or durable queues
(`x/messaging/mq`).

Start with:

- `x/gateway/ipc/module.yaml`
- `x/gateway/ipc/ipc.go`
- this primer

Public entrypoints include `NewServer`, `NewHeartbeatClient`, `NewPool`,
`NewFramedClient`, `NewStreamClient`, and `NewRateLimitedServer`.

Keep IPC connection strings and socket paths out of stable roots. Transport
contracts and process-wide side effects must stay explicit and reviewable.

Validate narrow IPC work with:

- `go test -race -timeout 60s ./x/gateway/ipc/...`
- `go test -timeout 20s ./x/gateway/ipc/...`
- `go vet ./x/gateway/ipc/...`

The HTTP cache forwards responses as they are written. When the body exceeds
`MaxSize`, it releases the captured body and skips cache insertion.

Outbound HTTPS connections negotiate HTTP/2 when the upstream supports it.
The proxy flushes server-sent event responses as upstream data arrives.
Protocol middleware bypasses body buffering when the adapter registry is empty.
When adapters are registered, `protocolmw.Config.MaxBodyBytes` can set a
positive limit on the buffered request body.
