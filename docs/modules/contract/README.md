# contract

## Purpose

`contract` defines Plumego's HTTP transport contracts: structured API errors,
success response envelopes, request metadata context helpers, request ids, and
trace metadata carriers.

## v1 Status

- `ga` in the Plumego v1 support matrix
- Public surface is intentionally small and stdlib-compatible

## Use this module when

- standardizing success or error response shape
- writing HTTP transport response helpers
- carrying router-owned request metadata needed by handlers or middleware
- carrying request id or trace metadata through `context.Context`

## Do not use this module for

- implicit or multi-source request binding
- query binding
- validation frameworks or `validate` tag processing
- protocol gateway families
- business DTO ownership
- route matching
- auth identity contracts
- middleware observability policy or field redaction

## First files to read

- `contract/module.yaml`
- `contract/errors.go`
- `contract/response.go`
- `contract/context_core.go`
- `contract/request_id.go`
- `contract/trace.go`

## Public entrypoints

- `HeaderContentType`
- `ContentTypeJSON`
- `NewErrorBuilder`
- `ErrorBuilder`
- `ErrorCategory`
- `ErrorType`
- `ErrorTypeMeta`
- `ErrorType.Meta`
- `APIError`
- `APIError.Status`
- `APIError.Code`
- `APIError.Message`
- `APIError.Category`
- `APIError.Type`
- `APIError.RequestID`
- `APIError.Details`
- `APIError.Error`
- `Code*` transport error constants
- `WriteError`
- `WriteResponse`
- `DecodeJSONRequest` and `JSONRequestOptions`
- `FieldViolation` and `ErrorBuilder.FieldViolations`
- `RequestContext`
- `WithRequestContext`
- `RequestContextFromContext`
- `RequestParamFromContext`
- `WithRequestID`
- `RequestIDFromContext`
- `RequestIDHeader`
- `WithTraceContext`
- `TraceContextFromContext`
- `TraceSpanIDFromContext` reads a valid span ID without copying baggage.
- `TraceIDsFromContext` reads a complete and valid ID pair without copying baggage.
- `TraceContext`
- `TraceContext.IsSampled`
- `TraceContext.HasTraceID`
- `TraceContext.HasSpanID`
- `TraceContext.Valid`
- `ErrHandlerNil`
- `ErrResponseWriterNil`
- `ErrInvalidResponseStatus`

## Surface Rules

`contract` owns one success response path and one structured error write path:

- success responses go through `WriteResponse`
- errors go through `NewErrorBuilder` and `WriteError`
- `WriteResponse` accepts only 2xx HTTP statuses; non-2xx responses must use
  `WriteError` or a module-owned representation when the resource intentionally
  returns a status document such as health/readiness
- `WriteResponse` writes `204` and `205` without a response body. For `205` it
  sets `Content-Length: 0` and removes `Transfer-Encoding`. Encoding
  failures for other success statuses return before the response is committed.
  A custom success encoder panic returns a fixed diagnostic that omits its value.
- Error detail names at the top level must be nonempty. Nested JSON objects
  retain their original keys, including empty strings.
- If error details cannot be encoded, `WriteError` sends the same status and
  error envelope without `details`. A custom detail encoder panic uses this
  fallback and returns a fixed diagnostic that omits the panic value.
  `WriteError` returns the encoding diagnostic and any
  write error for diagnostics. The fallback commits the response, so callers
  should log the error without attempting a second response.
- handlers decode JSON directly with `json.NewDecoder(r.Body).Decode(&dst)`
- handlers read query values directly from `r.URL.Query()`
- validation belongs in the module that owns the request DTO or business rule

`contract` intentionally does not expose a framework-style request bag, JSON
binder, query binder, validation tag framework, or bind-error translation helper.

## Error Taxonomy

`ErrorType.Meta()` is the canonical taxonomy lookup. It owns the default
`Status`, `Category`, and `Code` for every public error type. Builder and writer
normalization must converge back to this table for status and category.
Coarse status-to-category fallback is internal normalization only; callers
should choose a specific `ErrorType` whenever they know the failure shape.
`ErrorBuilder` does not expose direct status or category setters; choose an
`ErrorType` and optionally override only the machine code for registered
extension-owned refinements.

## v1 Breaking Normalization

- `WriteResponse` no longer normalizes invalid statuses or writes non-2xx
  envelopes. It returns `ErrInvalidResponseStatus` before writing.
- `APIError` remains exported as the normalized error value returned by
  `NewErrorBuilder`, but callers should construct values with
  `NewErrorBuilder` instead of literals.
- `ErrorBuilder.Build` and `APIError.Details` clone supported map and slice
  values. Each call creates a separate snapshot that preserves nested empty
  containers, nil values, and repeated references of the same container type.
  Unsupported values, such as pointers to custom JSON marshalers, remain
  caller-owned. Keep those values stable during response encoding.
  Cyclic detail values rejected by JSON encoding trigger the fallback above.
- Request ids are accepted only when the trimmed value is non-empty, valid UTF-8,
  free of control characters, and at most 128 bytes. Rejected request ids are not
  stored or echoed by `WriteResponse` or `WriteError`.
- `contract` does not own request-id generation policy; middleware or
  application wiring owns generation and header intake.

## Strict JSON request bodies

Use `DecodeJSONRequest` at a handler that explicitly accepts JSON. The decoder
requires one non-null JSON value, rejects unknown struct fields by default, and
counts trailing whitespace against the body limit. It accepts `application/json`
and concrete `application/*+json` subtypes. Supply exactly one `Content-Type`
header. Duplicate values, wildcards and empty suffix prefixes return 415.
The zero size limit means 1 MiB. Errors can be written
with `WriteError` after classification through `AsAPIError`. Invalid documents
return 400, oversized bodies 413, unsupported media types 415, and invalid
decoder configuration 500. The caller still owns the body.

A validator can declare `FieldViolations() []contract.FieldViolation` on its
error type. The builder writes these as `error.details.fields`, using input
source, field name, and code. Keep these labels developer-owned and place
private values only in the underlying error.

## Context Metadata

`RequestContext` is router metadata only:

- route params
- matched route pattern
- route name

Use `WithRequestContext`, `RequestContextFromContext`, and
`RequestParamFromContext`; do not write raw context values with exported keys.
Stored maps are defensively copied. Use `RequestParamFromContext` when a caller
needs one route param and does not need a full `RequestContext` snapshot.
Both read accessors use the complete metadata from a non-nil `RouteState`
when present, even if `WithRequestContext` was called later. They consult
the stored `RequestContext` only when there is no non-nil `RouteState`.

`WithRouteState` borrows the state pointer. Finish setting route metadata before
publication and keep it immutable while any reader still holds the context.

`RouteState` stores the first eight parameters inline and preserves additional
parameters in overflow storage. Both parameter accessors include overflow
values; snapshots detach all parameter maps. `Reset` clears both storage paths.
The router publishes immutable match metadata retained by request contexts. Explicit users of
`GetRouteState`/`PutRouteState` must keep pooled state alive until every context
reader has finished and reset it before reuse. `PutRouteState(nil)` leaves the
pool unchanged.


`TraceContext` is a string carrier only. Full tracing runtime behavior, typed
trace/span identifiers, propagation policy, collectors, samplers, and exporters
belong in `x/observability`.

## Validation

Module-owned handlers should keep transport validation explicit:

```go
var req createRequest
if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
    _ = contract.WriteError(w, r, contract.NewErrorBuilder().
        Type(contract.TypeValidation).
        Code(contract.CodeInvalidJSON).
        Message("invalid request body").
        Build())
    return
}
if strings.TrimSpace(req.Name) == "" {
    _ = contract.WriteError(w, r, contract.NewErrorBuilder().
        Type(contract.TypeRequired).
        Code(contract.CodeRequired).
        Message("name is required").
        Detail("field", "name").
        Build())
    return
}
```

Complex validation, domain policy, and service-specific error typing should
remain in the owning stable module, extension module, or reference application.

The JSON writer reuses response envelopes with its encoding buffer. It
clears references to data, metadata, error details and request IDs before
returning a buffer to the pool. Buffers larger than 64 KiB are discarded.

`ResponseEncodingError` identifies a failure before `WriteResponse`
commits headers. A handler can test the error with `errors.As` before
emitting a canonical 500. The cause remains available through `Unwrap`.
`contract.DecodeUniqueJSONRequest` rejects repeated object keys
at any depth before decoding into the destination.

External response conformance checks scan callers in the framework and reference
applications. The scan checks representative paths in both groups and applies a
150-file maintenance budget separately to each group.
