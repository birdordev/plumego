# accesslog — HTTP Access Log Middleware

Records structured access logs for every HTTP request.

## Import

```go
import "github.com/birdordev/plumego/middleware/accesslog"
```

## Overview

`accesslog.Middleware` captures request metadata (method, path, status code, duration, bytes sent, client IP, user agent) and emits a structured log entry via a `log.StructuredLogger`.

Request metadata is normalized before logging. Carriage returns and newlines become visible escape sequences. Other control characters, Unicode bidirectional controls, and line and paragraph separators become spaces. Invalid UTF-8 is replaced with U+FFFD. A text field exceeding 4096 bytes before or after normalization is logged as `[oversized]`. This limit applies to each metadata field before logger serialization. It does not change the request or limit its size.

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

- Each entry owns its field map. The request ID comes from the prepared observation, and route and span fields are included when available.
- Access logs are written in the log format determined by the provided `StructuredLogger` (text or JSON).

Use `MiddlewareWithClientIP` to share an explicit resolver with rate limiting.
Passing nil uses only the directly connected peer address.
