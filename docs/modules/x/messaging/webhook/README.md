# x/messaging/webhook — Webhook Ingress and Egress

> **Import path:** `github.com/birdordev/plumego/x/messaging/webhook` — sub-package of [`x/messaging`](../README.md). This primer mirrors the package path under `docs/modules/x/`.

**Purpose:** Webhook ingress, egress, and bridge primitives within the `x/messaging` family. Handles inbound signature verification (GitHub, Stripe, HMAC), outbound delivery service with retry and store, and a pub/sub bridge for routing inbound events to outbound targets.

**Status:** Experimental — API may change. Start app-facing messaging feature discovery from [`x/messaging`](../README.md) before opening this package directly.

---

## First files to read

- `x/messaging/webhook/module.yaml`
- `x/messaging/webhook/in.go` — `Inbound` (inbound receiver and route registrar)
- `x/messaging/webhook/out.go` — `Outbound` (outbound management endpoints)
- `x/messaging/webhook/bridge.go` — `WebhookBridge` (pubsub-to-webhook routing)
- `x/messaging/module.yaml`

---

## Key types

| Type / Constructor | Description |
|---|---|
| `Service` / `NewService` | Outbound webhook delivery service with queue and retry |
| `Inbound` | Inbound webhook receiver with HMAC/provider signature verification |
| `Outbound` / `NewOutbound` | Management endpoint handler for outbound webhooks |
| `WebhookBridge` | Routes inbound pubsub events to outbound webhook targets |
| `NewMemStore` | In-memory webhook subscription store for local dev and tests |
| `VerifyHMAC` | Generic HMAC-SHA256 signature verification |
| `VerifyGitHub` | GitHub webhook signature verification (`X-Hub-Signature-256`) |
| `VerifyStripe` | Stripe webhook signature verification with timestamp tolerance |

---

## Outbound lifecycle and receipts

Start with `DefaultConfig()` and check `Config.Validate()` before calling
`NewService`. Strict settings allow 1 to 4,096 workers and 1 to 1,048,576
queue slots. Invalid settings match `os.ErrInvalid`. `ConfigFromReader`
validates after applying reader defaults. `ConfigFromEnv` disables delivery
on validation failure. For compatibility, direct construction still permits
zero workers or an unbuffered queue. Negative or excessive capacities disable
the service and `NewQueue` returns a closed queue for an invalid size.

Call `Service.Start(ctx)` directly. It returns after starting a single run.
Cancel the parent or call `Stop` to cancel workers and the retry scheduler.
Concurrent stops wait on the same run for up to `DrainMax` each. A timeout
does not allow another run to overlap blocked workers. Once the run exits,
the service releases idle HTTP connections and may be started again. The
store remains caller-owned. Use cancellation-aware store methods.

Shutdown bounds the wait for workers. It does not guarantee that queued work
was delivered. The queue and delayed retries are in memory. Reconcile pending
and ambiguous receipts from durable storage before replaying them. A failed
delivery update increments `SentFail` and prevents reporting success or
scheduling a retry from uncommitted state. Use idempotent receivers because
an HTTP request can succeed before the local update fails.

## Boundary rules

- Fail closed on verification errors; do not allow unverified events to be published.
- Never log secrets, signatures, or raw payloads; scrub before logging.
- Route registration must be explicit; no auto-discovery or reflection-based mounting.
- Keep this as a subordinate entry point; start new app-facing messaging work from `x/messaging`.
- Keep business-specific webhook workflows in application code, not in this package.

---

## Validation

```bash
go test -race -timeout 60s ./x/messaging/webhook/...
go vet ./x/messaging/webhook/...
```
