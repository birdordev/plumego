# x/gateway/discovery — Service Discovery

> **Import path:** `github.com/birdordev/plumego/x/gateway/discovery` — sub-package of [`x/gateway`](../README.md). This primer mirrors the package path under `docs/modules/x/`.

**Purpose:** Service discovery primitives and adapters within the `x/gateway` family. Resolves logical service names to backend instance URLs via static config, Consul, etcd, or Kubernetes Endpoints.

**Status:** Experimental — API may change. Start feature discovery from [`x/gateway`](../README.md) before opening this package directly.

---

## First files to read

- `x/gateway/discovery/module.yaml`
- `x/gateway/discovery/discovery.go` — `Discovery` interface and `Instance` type
- `x/gateway/module.yaml`

---

## Key types

| Type / Constructor | Description |
|---|---|
| `Discovery` | Interface: `Resolve(ctx, serviceName) ([]string, error)` and `Watch` |
| `Instance` | Resolved backend with `URL()` and health metadata |
| `Static` / `NewStatic` | Fixed service-to-URL map; useful for local dev and tests |
| `Consul` / `NewConsul` | HashiCorp Consul health-passing service discovery |
| `Etcd` / `NewEtcd` | etcd v3 HTTP gateway service discovery |
| `Kubernetes` / `NewKubernetes` | Kubernetes Endpoints API discovery |

---

## Boundary rules

- Start new gateway/proxy work from `x/gateway`, not here.
- Keep transport concerns out of discovery; `Discovery` resolves names to URLs only.
- Do not require `core` knowledge or inject tenant policy.
- Static discovery is the safe default for tests and fixed-topology deployments.

---

Static resolution honors a canceled context. Static Watch sends an initial
snapshot only. Consul polls for updates. Cancel the watch context or close
the discovery client to release subscriptions.

Consul keeps the latest unread snapshot per subscriber. A new list replaces
any queued list, including an empty withdrawal or a subsequent recovery.
Earlier versions could retain the first unread list when a nonempty update
arrived. Treat each snapshot as the full current set. Slow consumers may
skip intermediate states. A transient resolution error leaves the pending
snapshot intact. Each subscriber can modify its own slice independently.

## Instance addresses

Set `Instance.Address` to a hostname or IP without the scheme or port.
For example, `2001:db8::1` with port `8080` resolves through `Instance.URL`
and the etcd adapter as `http://[2001:db8::1]:8080`. Already bracketed IPv6
addresses work too. Supply a zone as `fe80::1%eth0` without URL escaping.
The URL uses `%25eth0`. Set `Scheme` explicitly for HTTPS.

## Application wiring

The [NewStatic and NewConsul examples](../../../../../x/gateway/discovery/example_test.go)
use public APIs. Pass the discovery client and service name to
`gateway.NewGateway`. The gateway starts watching asynchronously. A successful
constructor or static lookup does not prove that a backend is ready to serve.
On shutdown, close the gateway first to cancel its watch, then close the
application-owned discovery client after all of its consumers have stopped.
Constructing a Consul client alone does not contact the agent.

The proxy has no targets until the first valid snapshot. A failed or nil
watch leaves it unavailable. A transient lookup error without a snapshot
preserves the last valid set. Empty snapshots and watch termination revoke
all discovered targets as soon as the watcher processes the event. New
requests then receive 503 with the default error handler. In-flight requests
can finish. One-shot adapters must keep their channel open until cancellation.
Recreate the proxy to start a new subscription after a terminal failure.

## Validation

```bash
go test -race -timeout 60s ./x/gateway/discovery/...
go vet ./x/gateway/discovery/...
```
