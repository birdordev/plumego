// Package httputil handles HTTP response recording, commitment, and request metadata for internal callers.
// Buffered recorders defer writes. Pass-through recorders write directly to the underlying writer.
// See docs/concepts/internal-httputil-scope.md for scope and exclusions.
package httputil
