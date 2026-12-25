# router

## Purpose

`router` owns route matching, params, groups, and reverse routing.

## v1 Status

- `ga` in the Plumego v1 support matrix
- Public compatibility is expected for the stable package surface

## Use this module when

- adding matching or grouping behavior
- changing path parameter extraction
- working on reverse routing or mount primitives
- registering routes directly with `Router.AddRoute(method, path, handler, opts...)`
- mounting a small static directory or `http.FileSystem` without frontend asset policy

## Do not use this module for

- JSON responses
- auth policy
- route parameter validation policy
- logger lookup or logger carriage
- service construction
- middleware ownership or middleware execution policy
- frontend asset policy such as cache headers, SPA fallback, precompressed assets, or ETag generation

## First files to read

- `router/module.yaml`
- `router/router.go`
- `router/registration.go`

## Public entrypoints

- `NewRouter`
- `MethodAny`
- `Router`
- `RouterOption`
- `RouteOption`
- `RouteMeta`
- `RouteInfo`
- `NamedRoute`
- `Group`
- `AddRoute`
- `Freeze`
- `HasRoute`
- `MethodNotAllowedEnabled`
- `NamedRoutes`
- `Param`
- `Print`
- `Routes`
- `ServeHTTP`
- `SetMethodNotAllowed`
- `URL`
- `URLMust`
- `WithRouteName`
- `WithMethodNotAllowed`
- `Static`
- `StaticFS`

## Main risks when changing this module

- dispatch regression
- param extraction regression
- reverse routing regression
- lifecycle ambiguity between mutable registration and immutable serving

## Canonical change shape

- preserve deterministic dispatch
- keep explicit method-plus-path registration behavior
- require non-empty registered route paths and group prefixes to be explicit
  leading-slash patterns, while repeated leading slashes collapse to one stored
  leading slash and internal empty segments remain invalid
- reject empty or invalid HTTP token methods, and keep route parameter names to
  unique ASCII identifiers such as `:id`, `:userID`, or `*rest_path`
- treat route registration failures as returned `error` values; do not model
  duplicate/conflict/frozen registration through panic-oriented helpers
- keep router APIs stdlib-shaped instead of alias-heavy
- use `net/http` method constants for standard HTTP methods
- keep one public param helper (`Param`)
- keep route metadata attached through `AddRoute(..., WithRouteName(...))`
- avoid bleeding response or middleware policy into router internals
- keep static serving as a small file-mount primitive; use `x/frontend` for frontend asset policy

## Lifecycle Contract

Direct `router.Router` callers own the build-and-serve boundary:

- register routes before serving traffic
- keep using the `*Router` returned by `NewRouter` or `Group`; Router values
  are not intended to be copied
- call `Freeze()` before serving when the runtime route table and router policy
  must be immutable
- do not call `AddRoute`, `Static`, `StaticFS`, or group registration while
  requests are concurrently being served
- treat `SetMethodNotAllowed` and direct `WithMethodNotAllowed(...)` option
  application after `Freeze()` as no-ops
- treat registration after `Freeze()` as a normal returned error, not a panic
  path
- lifecycle errors for uninitialized or frozen routers take precedence over
  route input validation errors
- `Static` and `StaticFS` follow the same lifecycle precedence before
  static prefix validation, filesystem resolution, or filesystem input work

`core.App` owns this boundary for app-managed routers. `core.App.Prepare()` and
the first `core.App.ServeHTTP(...)` path freeze the owned router before building
the handler chain, so callers using `core` do not call `Router.Freeze()`
directly.

## Boundary notes

- `router` does not own middleware registration or middleware chains.
- App-wide middleware belongs to `core.App.Use(...)` and the stable `middleware` package.
- Router stable imports are limited to stdlib plus `contract`; middleware
  integration stays outside this package.
- `router.MethodAny` is the reserved fallback method sentinel for wildcard
  method dispatch; it is not available as a separate exact custom HTTP method.
  Incoming `ANY` requests are treated like other uncommon methods and can be
  served by `MethodAny` fallback routes.
- Callers should prefer `core.App.Any(...)` for app-level catch-all routes.
- HEAD requests suppress response bodies for all matched routes while
  preserving handler-visible write counts; when no explicit HEAD route matches,
  HEAD can fall back to matching GET handlers.
- Route misses use the standard-library `http.NotFound` plain-text response.
- Nil or zero-value routers and nil requests are rejected with
  standard-library 503 plain-text `router not initialized` output.
- Router matching and match-cache keys are host-agnostic; dispatch is based on
  request method and normalized path.
- Requests with nil `URL` are rejected with standard-library 400 plain-text
  `bad request` output instead of panicking.
- When 405 handling is enabled, method mismatches use `contract.WriteError`
  with `method_not_allowed` and a sorted `Allow` header; a matching `GET`
  route also advertises implicit `HEAD`.
- Named route collisions fail registration; route names must be unique.
- `WithTags` snapshots its input labels when the option is created, so the same
  option can be reused independently of later changes to the input slice.
- Route registration rejects nil handler interfaces and nil `http.HandlerFunc`
  values with `contract.ErrHandlerNil` before publishing the route or its name.
- `URL` consumes params as key/value pairs, percent-escapes segment params,
  preserves interior slash boundaries for wildcard params, rejects leading or
  trailing slashes in wildcard values, and returns empty string for
  unknown routes, incomplete params, duplicate keys, unknown keys, empty
  required params, or malformed key/value param lists; `URLMust` panics on any
  URL generation error with the
  specific reverse-routing failure reason. Literal path segments are URL-escaped
  so reserved characters round-trip through request parsing.
- `Router.Mount` atomically delegates a non-root static prefix and its
  descendants to an HTTP handler. The most specific mount wins before
  ordinary routes for every method. The handler receives the original path.
  The exact and wildcard registrations appear as ANY entries in snapshots.
- `router.Static` and `router.StaticFS` are primitive GET mounts. Cache headers, SPA fallback, precompressed files, custom headers, and MIME policy belong to `x/frontend`.
- Static request paths are cleaned with slash-based URL semantics before local
  directory serving converts them to platform filesystem paths.
- Static mounts serve regular files only; directory requests return 404 and do
  not provide listing, index, or fallback behavior.
- Local static mounts resolve symlinks before opening files and reject resolved
  paths outside the static root at check time. They are intended for read-only
  or trusted roots; portable stdlib serving does not make concurrently mutated
  directories race-free.
- Static prefixes are canonicalized before registration: relative static
  prefixes gain a leading slash, trailing slashes are removed, and root mounts
  register as `/*filepath`.
- `Static` and `StaticFS` validate lifecycle first, then the normalized static
  route prefix, then filesystem-specific inputs. `Static` resolves and validates
  its local root during registration; missing roots and file roots fail fast.
- For embedded directories, pass a filesystem rooted at the mounted directory
  to `StaticFS`, for example `sub, _ := fs.Sub(public, "public")` followed by
  `r.StaticFS("/assets", http.FS(sub))`.
- `StaticFS` closes files returned by the provided file system, including a
  file returned alongside an open error.

## Frozen behavior matrix

These behaviors are part of the current stable-root freeze baseline:

| Surface | Behavior |
| --- | --- |
| Registration | one method, one normalized path, one handler per route |
| Path normalization | non-empty route paths and group prefixes must start with `/`; repeated leading slashes collapse, all trailing slashes are removed from non-root paths, and internal double slashes remain invalid |
| Params | route parameter names are unique per pattern; `Param(r, name)` and `contract.RequestContextFromContext` expose matched params |
| Groups | nested groups compose normalized prefixes and preserve named route metadata. An empty group prefix inherits the parent prefix without adding a segment |
| Matching | among complete matches, static segments take precedence over params, and params take precedence over wildcards. A branch with no matching handler falls back to the next candidate. Cached dispatch and `Allow` use the same matching rules. |
| Match cache | cache keys use method and normalized path; host does not participate in router matching. Successful registration invalidates cached matches, including when requests are served concurrently. |
| Reverse routing | `URL` percent-escapes params and returns empty string for unknown routes, missing params, empty params, duplicate keys, unknown keys, slash-containing single-segment values, or malformed params; `URLMust` panics with the specific reason |
| Route snapshots | `Routes` returns method/path-sorted route metadata snapshots; uninitialized routers return non-nil empty `Routes` and `NamedRoutes` snapshots |
| 404 handling | unmatched routes use standard-library `http.NotFound` |
| Defensive request guard | nil request URL uses standard-library 400 plain-text `bad request` output |
| 405 handling | disabled by default; when enabled, returns sorted `Allow` including implicit `HEAD` for matching `GET` routes, with a canonical `contract` error representation |
| HEAD fallback | HEAD suppresses response body writes for matched routes and router-generated 400, 404, 405, and 503 responses. It can use matching GET handlers when no explicit HEAD route exists. |
| Freeze | Direct router users call `Freeze` before immutable serving; route registration fails and later runtime policy toggles, including direct option application, are ignored; `core.App` freezes owned routers during prepare/first serve |
| Static mounts | `Static` and `StaticFS` are small GET regular-file mounts, not frontend asset policy; local roots should be read-only or trusted for containment guarantees |

Focused regression coverage lives in `router/freeze_test.go`,
`router/router_contract_test.go`, `router/reverse_routing_group_test.go`, and
`router/static_test.go`. Lightweight seed-based fuzz coverage for path
normalization and reverse routing lives in `router/fuzz_test.go` and runs under
normal `go test`.

A full frozen match cache considers new dynamic paths after repeated use.
If the cache is busy, dispatch uses the local result without waiting to insert it.
A fixed table of 256 bucket counts skips the map read for definite misses.
On cache misses the trie reads one segment at a time. It captures parameters
only after a branch succeeds. Up to eight temporary values fit on the stack.
Larger matches allocate scratch space for the winning route. The cache uses
a structured key containing the method, path and segment decoding mode.
A 64-slot atomic index references FIFO entries. Every hit checks the entire
key. Collisions fall back to the locked map and eviction invalidates the
corresponding index entry. Reads never promote entries. Each published
result owns its cache key, so index publication needs no separate object.

Unescaped paths can traverse a chain of single literal children iteratively.
With 405 handling enabled, freeze indexes literal first segments for method
lookup. Methods with dynamic first segments retain full fallback matching.

Measure uncached traversal, method detection, cache lookup and parallel hits
before changing these internals with
`go test -run '^$' -bench 'Benchmark(Traversal|FrozenAllowLookup|OptCacheKey|OptParallelStatic)' -benchmem ./router`.


## Request metadata and response ownership

Matched routing metadata is immutable and prepared before match-cache publication.
Request contexts retain it even after cache eviction or an inner timeout returns
before its worker. It is never reset or returned to a pool while readers exist.
Parameters beyond the eight inline slots are retained, including wildcard
parameters; cold and warm cache lookups expose the same complete values.
`RequestContextFromContext` remains the detached mutable snapshot accessor.
Cache hits reuse the immutable match metadata without a per-request state allocation.

Route options run before the registration lock is acquired, so they can read
router snapshots. If the router freezes while an option is running, the pending
registration is rejected before publication.

`Routes()` copies mutable tag slices. Registration also copies tags supplied
by route options, so neither registration inputs nor returned snapshots can
mutate the registered route table.

HEAD suppresses body bytes while preserving implicit 200 commitment, final
status, content-type detection, and small-response content-length inference.
When the handler writes no body bytes, automatic inference leaves the length
unspecified. An explicit Content-Length, including zero, is preserved.
When the handler leaves the content type unspecified, detection can use up to
512 bytes across body writes before a flush or handler completion.
Final headers are snapshotted at commitment; later header edits do not replace
them. `ReadFrom` counts and discards body bytes through the same path; explicit
flush commits the selected status without inferring a buffered content length.
When a writer has no flush capability, HEAD leaves its response open for
fallback. A writer that implements `FlushError` can still decline the operation.
Before HEAD selects a final status, this leaves the response open. After a
status is selected, HEAD must send it before asking that writer to flush.
A runtime refusal at that point cannot restore automatic content length or
content type detection.
Declared trailers and `http.TrailerPrefix` entries skip automatic length
inference. An explicit `Content-Length` takes precedence.

Static mounts serve seekable files through the standard library, including
range and conditional request handling. A sequential file is served as a full
response with its known length. Byte-range and conditional headers are ignored
for this fallback. A recognized file extension supplies the media type when no
`Content-Type` was set. HEAD sends the headers without reading the body.

Successful matches publish immutable route identity to optional response observers through Unwrap-compatible wrappers. The router does not mutate the incoming request; downstream contexts retain their matched metadata.

## Standard request metadata and unmatched routes

A matched handler receives the registered pattern in `r.Pattern`. Call
`EnableStandardPathValues` before freeze to make dynamic parameters available
through `r.PathValue` as well as `router.Param`. The app exposes
`app.EnableStandardPathValues` before preparation. Dynamic routes allocate
private path-value storage in this mode so the input request remains unchanged.

Use `WithNotFoundHandler` or `SetNotFoundHandler` before freezing a router.
An app exposes the same policy with `app.SetNotFoundHandler` before
preparation. Standard-library 404 is the default. An enabled 405 and its
`Allow` header take precedence over the custom fallback.

### Escaped path segments

Before freezing, `EnableEscapedPathSegments` opts into splitting the escaped
path at literal separators and decoding each segment once for matching.
A named single-segment parameter can then contain a slash. Reverse URL
generation escapes it, and a terminal wildcard still captures the full suffix.
Enable standard path values separately if handlers use `r.PathValue`.
The default uses the decoded URL path.
