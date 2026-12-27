# x/ai/provider

> **Import path:** `github.com/birdordev/plumego/x/ai/provider` — sub-package of [`x/ai`](../README.md).

## Purpose

`x/ai/provider` owns provider-neutral completion request/response contracts,
provider routing, and concrete adapters for OpenAI and Claude. It is the stable
beta surface for connecting a Plumego service to an LLM backend.

## Status

`beta surface` — API unchanged across v1.0.0 → v1.1.0, owner sign-off recorded.  
Parent family `x/ai` remains experimental. See [`docs/concepts/extension-maturity.md`](../../../../concepts/extension-maturity.md).

## Use this module when

- connecting a service to an LLM provider (OpenAI, Claude)
- writing provider-neutral completion logic that can switch backends
- writing offline tests using the mock provider helper

## Do not use this module for

- session lifecycle management — use `x/ai/session`
- streaming coordination — use `x/ai/streaming`
- tool registry and execution policy — use `x/ai/tool`
- production import of `x/ai` root (start with the stable-tier subpackages)

## Providers

| Provider | Constructor |
|---|---|
| OpenAI | `provider.NewOpenAIProvider(apiKey, opts...)` |
| Claude (Anthropic) | `provider.NewClaudeProvider(apiKey, opts...)` |
| Mock (offline tests) | `provider.NewMockProvider(name)` |

## Notes

- All providers are tested offline via `httptest.NewServer`; no live API keys
  are needed in tests.
- Mock completion and streaming honor cancellation. The OpenAI adapter omits
  tools for `NoneToolChoice()` and reports `io.ErrUnexpectedEOF` on a stream
  that closes without `[DONE]`. Discard partial results on error, close the
  reader, and enforce tool authorization separately in the caller.

## Claude stream completion

Read through the final `message_stop` chunk. Its SSE event name and JSON type
must agree. The next call to `Next` returns `io.EOF` without waiting for the
connection to close. A text delta or a stop reason alone does not signal
completion.

Earlier versions also returned `io.EOF` on a clean disconnect before
`message_stop`. This now returns `io.ErrUnexpectedEOF`. A malformed JSON
event, transport failure or cancellation retains its own error. Treat
partial output as incomplete on failure. Close the reader on every path,
including early exit. Non-200 streaming errors report the HTTP status and
omit the upstream response body.

OpenAI and Claude omit tool definitions for `NoneToolChoice()`. Streaming
startup failures expose the HTTP status without including the upstream
response body. Cancellation between chunks takes precedence over unread
buffered frames. Mock streams have no wire-level termination marker.

## Validation

```bash
go test -race -timeout 60s ./x/ai/provider/...
go vet ./x/ai/provider/...
```
