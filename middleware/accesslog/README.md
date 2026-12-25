# accesslog — HTTP Access Log Middleware

Records structured access logs for every HTTP request.

## Import

```go
import "github.com/birdordev/plumego/middleware/accesslog"
```

## Overview

`accesslog.Middleware` captures request metadata (method, path, status code, duration, bytes sent, client IP, user agent) and emits a structured log entry via a `log.StructuredLogger`.

Request metadata is normalized before logging. Carriage returns and newlines become visible escape sequences. Other control characters and Unicode line and paragraph separators become spaces. The request itself is unchanged.

## Exports

| Symbol | Description |
|--------|-------------|
| `Middleware(config Config)` | Constructor |
| `Config{Logger}` | Configuration; `Logger` is required |
| `ErrNilLogger` | Returned when `Logger` is nil |

## Usage

```go
mw, err := accesslog.Middleware(accesslog.Config{Logger: logger})
if err != nil {
    return err
}
app.Use(mw)
```

## Notes

- The middleware uses `internaltelemetry` for efficient response tracking without allocating per-request wrappers in the hot path.
- Access logs are written in the log format determined by the provided `StructuredLogger` (text or JSON).

Use `MiddlewareWithClientIP` to share an explicit resolver with rate limiting.
Passing nil uses only the directly connected peer address.
