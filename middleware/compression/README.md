# compression — Gzip Response Compression Middleware

Conditionally compresses HTTP responses with gzip.

## Import

```go
import "github.com/birdordev/plumego/middleware/compression"
```

## Overview

`compression.Middleware` uses the negotiated encoding and response content type to choose compression. Gzip output streams once it starts.

## Exports

| Symbol | Description |
|--------|-------------|
| `Middleware(cfg Config)` | Constructor |
| `DefaultConfig()` | Default pre-stream buffer limit: 10 MiB |
| `Config{MaxBufferBytes}` | Buffer limit before gzip output starts |

## Usage

```go
app.Use(compression.Middleware(compression.DefaultConfig()))
```

## Notes

- The middleware ignores already-compressed content types (`image/*`, `video/*`, `application/gzip`, etc.).
- `Content-Encoding: gzip` is set only when compression is actually applied.
- Repeated `Accept-Encoding` lines are evaluated in order. An explicit gzip
  preference takes priority over a wildcard. The last gzip entry wins.
- Each middleware instance retains at most four idle compressors, capped by
  `GOMAXPROCS` at construction. Active streams never wait for an idle slot.
  Streams detach their destination on close. Failed streams are discarded.
- An empty write fixes the status and headers. Content detection waits for
  the first nonempty write unless a flush commits the response first.
- There is no minimum-size threshold. A response that exceeds `MaxBufferBytes`
  before gzip starts is passed through; once gzip starts, later writes stay in
  the same compressed stream.
- Informational 100/103 responses are forwarded without committing the final
  status or choosing compression. A later final success or error keeps its
  status and appropriate encoding. A 101 protocol switch is a final transition.
  Each informational response uses a temporary header snapshot; headers deleted
  afterward do not leak into later informational or final responses. Normal
  header-only completion commits the final headers with an implicit 200, even
  after an informational response. Empty responses are not gzip-encoded.
- The wrapped `ResponseWriter` supports `Unwrap()` for access to the underlying writer.
- Abnormal handler exit leaves an uncommitted response open for outer
  handling. A gzip stream that already started is finalized.
- If the underlying writer has no flush capability, an uncommitted
  response stays eligible for compression after Flush returns unsupported.

## Selecting endpoints

Keep fixed small responses outside the compression wrapper. Wrap only handlers
whose measured traffic benefits from compression. Avoid stacking this wrapper
with proxy compression. For example, given two standard HTTP handlers:

```go
mux := http.NewServeMux()
mux.Handle("GET /ready", ready)
mux.Handle("GET /reports", compression.Middleware(compression.DefaultConfig())(reports))
```

Run the following from the repository root. The matrix varies input size,
repetition, write count and parallelism. It verifies decompressed output and
reports encoded body bytes without HTTP framing.

```sh
go test ./middleware/compression -run '^$' -bench CompressionMatrix -cpu=1,4 -benchmem -benchtime=50ms -count=10
```

On an M1 Pro with Go 1.26.0, four workers and one write, the 64-byte
repetitive fixture compressed to 27 bytes and the mixed fixture grew to
88 bytes. The 512-byte mixed fixture saved 37 bytes. Include header cost,
available bandwidth and CPU budget when deciding where to enable gzip.
