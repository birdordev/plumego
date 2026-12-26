package compression

import (
	"bufio"
	"compress/gzip"
	"errors"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"

	internaltransport "github.com/birdordev/plumego/internal/httputil"
	"github.com/birdordev/plumego/middleware"
)

// Config controls gzip compression middleware behavior.
type Config struct {
	// MaxBufferBytes is the maximum response size to buffer for compression.
	// Responses larger than this bypass compression only if the limit is reached
	// before gzip output starts. Once gzip output has started, the response keeps
	// streaming through the gzip writer.
	// Default: 10MB (10 << 20)
	MaxBufferBytes int
}

// DefaultConfig returns default gzip compression settings.
func DefaultConfig() Config {
	return Config{MaxBufferBytes: 10 << 20}
}

var compressedContentTypePrefixes = []string{
	"image/",
	"video/",
	"audio/",
	"application/zip",
	"application/gzip",
	"application/pdf",
	"application/octet-stream",
}

// Middleware compresses eligible HTTP responses when the client accepts gzip.
// It bypasses negotiation for upgrade requests and requests accepting
// Server-Sent Events. It skips compression for already encoded responses,
// streaming or common binary content, range responses, error responses,
// status 204 or 304, and responses that exceed [Config.MaxBufferBytes] before
// gzip output starts.
//
// Negotiated gzip and identity responses include Vary: Accept-Encoding and
// preserve other Vary values. The downstream handler can read and edit response
// headers supplied by outer middleware before commitment. Compressed responses have
// Content-Encoding: gzip. HEAD responses without a body may omit length
// and validators when the representation depends on compressed output.
//
// Example:
//
//	import "github.com/birdordev/plumego/middleware/compression"
//
//	config := compression.Config{MaxBufferBytes: 5 << 20}
//	handler := compression.Middleware(config)(myHandler)
func Middleware(cfg Config) middleware.Middleware {
	if cfg.MaxBufferBytes <= 0 {
		cfg.MaxBufferBytes = DefaultConfig().MaxBufferBytes
	}

	// Bound idle compressor memory on small instances without restricting
	// in-flight streams or blocking handlers on a pool slot.
	compressors := make(chan *gzipStream, min(4, runtime.GOMAXPROCS(0)))
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Skip WebSocket upgrades
			connection := strings.ToLower(r.Header.Get("Connection"))
			if strings.Contains(connection, "upgrade") || r.Header.Get("Upgrade") != "" {
				next.ServeHTTP(w, r)
				return
			}

			variant := internaltransport.NewVaryWriter(w, "Accept-Encoding", "Accept")
			accept := r.Header.Get("Accept")
			if strings.Contains(accept, "text/event-stream") ||
				!acceptsGzip(r.Header.Values("Accept-Encoding")) {
				next.ServeHTTP(variant, r)
				variant.Prepare()
				return
			}

			// Create wrapper
			gw := &gzipResponseWriter{
				ResponseWriter: variant,
				cfg:            cfg,
				headRequest:    r.Method == http.MethodHead,
				compressors:    compressors,
			}

			returned := false
			defer func() {
				gw.finalize(!returned)
				if returned {
					variant.Prepare()
				}
			}()

			next.ServeHTTP(gw, r)
			returned = true
		})
	}
}

func acceptsGzip(headers []string) bool {
	if len(headers) == 1 && headers[0] == "gzip" {
		return true
	}
	var (
		gzipAccepted     bool
		wildcardAccepted bool
		hasGzip          bool
	)

	// Process field lines in wire order without allocating a joined string.
	for _, header := range headers {
		for part := range strings.SplitSeq(header, ",") {
			coding, params, _ := strings.Cut(part, ";")
			coding = strings.TrimSpace(coding)
			gzipCoding := strings.EqualFold(coding, "gzip")
			if !gzipCoding && coding != "*" {
				continue
			}

			accepted := true
			if params != "" {
				for param := range strings.SplitSeq(params, ";") {
					name, value, ok := strings.Cut(strings.TrimSpace(param), "=")
					if !strings.EqualFold(strings.TrimSpace(name), "q") {
						continue
					}
					accepted = ok && positiveQualityWeight(strings.TrimSpace(value))
					break
				}
			}

			if gzipCoding {
				gzipAccepted = accepted
				hasGzip = true
			} else {
				wildcardAccepted = accepted
			}
		}
	}

	if hasGzip {
		return gzipAccepted
	}
	return wildcardAccepted
}

// positiveQualityWeight accepts nonzero HTTP qvalues (RFC 9110, section 12.4.2).
func positiveQualityWeight(value string) bool {
	whole, fraction, _ := strings.Cut(value, ".")
	if (whole != "0" && whole != "1") || len(fraction) > 3 {
		return false
	}
	positive := whole == "1"
	for i := range len(fraction) {
		digit := fraction[i]
		if digit < '0' || digit > '9' || (whole == "1" && digit != '0') {
			return false
		}
		positive = positive || digit != '0'
	}
	return positive
}

// gzipStream lets an idle compressor release its request writer without
// resetting the compressor until its next use.
type gzipStream struct {
	*gzip.Writer
	output gzipOutput
}

type gzipOutput struct{ dst io.Writer }

func (o *gzipOutput) Write(p []byte) (int, error) { return o.dst.Write(p) }

func (w *gzipResponseWriter) startGzip() {
	select {
	case w.gz = <-w.compressors:
		w.gz.output.dst = w.ResponseWriter
		w.gz.Reset(&w.gz.output)
	default:
		w.gz = &gzipStream{output: gzipOutput{dst: w.ResponseWriter}}
		w.gz.Writer = gzip.NewWriter(&w.gz.output)
	}
}

func (s *gzipStream) closeAndDetach() error {
	defer func() { s.output.dst = nil }()
	return s.Close()
}

func (w *gzipResponseWriter) closeGzip() {
	// A failed writer can retain an arbitrary downstream error until Reset.
	// Never keep that state in the idle pool.
	if err := w.gz.closeAndDetach(); err != nil {
		return
	}
	select {
	case w.compressors <- w.gz:
	default:
	}
}

// A response can wait for content detection or the first nonempty chunk.
// After commitment, the encoding never changes.
type responsePhase uint8

const (
	phaseOpen responsePhase = iota
	phaseSniff
	phaseEligible
	phaseIdentity
	phaseGzip
	phaseHijacked
)

type gzipResponseWriter struct {
	http.ResponseWriter
	cfg         Config
	headRequest bool
	gz          *gzipStream
	compressors chan *gzipStream
	phase       responsePhase
	buffer      *internaltransport.BufferedResponse
}

func (w *gzipResponseWriter) committed() bool { return w.phase >= phaseIdentity }

func (w *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *gzipResponseWriter) finalize(aborted bool) {
	if w.phase == phaseHijacked {
		return
	}
	if aborted && !w.committed() {
		return
	}
	if w.buffer != nil {
		defer func() {
			if w.gz != nil {
				removeUncompressedMetadata(w.buffer.Header())
			}
			w.buffer.CopyTrailers(w.ResponseWriter.Header())
		}()
	}
	if w.phase == phaseOpen && w.buffer != nil {
		// Header-only handlers still own a final implicit 200 response.
		w.WriteHeader(http.StatusOK)
	}
	if w.headRequest && w.buffer != nil && !w.committed() && w.shouldCompress(w.buffer.StatusCode()) {
		// A router can suppress the body before it reaches gzip. The identity
		// length and validators do not describe the negotiated representation.
		w.buffer.FinalHeader().Del("Content-Length")
		removeUncompressedMetadata(w.buffer.FinalHeader())
		removeUncompressedMetadata(w.buffer.Header())
	}
	switch w.phase {
	case phaseSniff, phaseEligible:
		w.commit(phaseIdentity)
	case phaseGzip:
		w.closeGzip()
	}
}

func (w *gzipResponseWriter) Header() http.Header {
	if w.committed() && w.buffer == nil {
		return w.ResponseWriter.Header()
	}
	w.ensureBuffer()
	return w.buffer.Header()
}

func (w *gzipResponseWriter) WriteHeader(statusCode int) {
	if w.phase != phaseOpen {
		return
	}
	if statusCode < 100 || statusCode > 999 {
		panic("invalid WriteHeader code")
	}
	if statusCode < 200 && statusCode != http.StatusSwitchingProtocols {
		// Forward a snapshot without leaving interim-only values in the
		// underlying header map, which later final commits overlay.
		dst := w.ResponseWriter.Header()
		original := dst.Clone()
		defer internaltransport.ReplaceHeaders(dst, original)
		internaltransport.ReplaceHeaders(dst, w.Header())
		w.ResponseWriter.WriteHeader(statusCode)
		return
	}
	w.ensureBuffer()
	w.buffer.WriteHeader(statusCode)
	switch {
	case w.shouldDeferCompressionDecision(statusCode):
		w.phase = phaseSniff
	case w.shouldCompress(statusCode):
		w.phase = phaseEligible
	default:
		w.commit(phaseIdentity)
	}
}

func (w *gzipResponseWriter) Write(p []byte) (int, error) {
	switch w.phase {
	case phaseHijacked:
		return 0, http.ErrHijacked
	case phaseGzip:
		return w.gz.Write(p)
	case phaseOpen:
		sniffContentType(w.Header(), p)
		w.WriteHeader(http.StatusOK)
	}
	// Empty writes freeze the status and headers but supply no media sample.
	if len(p) == 0 && !w.committed() {
		return 0, nil
	}
	if w.phase == phaseSniff {
		sniffContentType(w.buffer.FinalHeader(), p)
		if w.shouldCompress(w.buffer.StatusCode()) {
			w.phase = phaseEligible
		} else {
			w.commit(phaseIdentity)
		}
	}
	if w.phase == phaseIdentity {
		return internaltransport.SafeWrite(w.ResponseWriter, p)
	}
	if len(p) > w.cfg.MaxBufferBytes {
		w.commit(phaseIdentity)
		return internaltransport.SafeWrite(w.ResponseWriter, p)
	}
	header := w.buffer.FinalHeader()
	removeUncompressedMetadata(header)
	header.Del("Content-Length")
	header.Set("Content-Encoding", "gzip")
	w.commit(phaseGzip)
	w.startGzip()
	return w.gz.Write(p)
}

func removeUncompressedMetadata(header http.Header) {
	internaltransport.RemoveResponseFields(header, internaltransport.IsRepresentationDigestField)
	// Keep ETag declarations so a weak tag supplied after commitment can
	// still be forwarded. Strong tags are tied to the uncompressed bytes.
	for key, values := range header {
		if http.CanonicalHeaderKey(strings.TrimPrefix(key, http.TrailerPrefix)) == "Etag" &&
			(len(values) != 1 || !strings.HasPrefix(strings.TrimSpace(values[0]), "W/")) {
			delete(header, key)
		}
	}
}

func sniffContentType(header http.Header, p []byte) {
	_, hasContentType := header["Content-Type"]
	if len(p) > 0 && !hasContentType && header.Get("Content-Encoding") == "" && header.Get("Transfer-Encoding") == "" {
		header.Set("Content-Type", http.DetectContentType(p))
	}
}

func (w *gzipResponseWriter) shouldDeferCompressionDecision(statusCode int) bool {
	if !canCompressStatus(statusCode) {
		return false
	}
	header := w.buffer.FinalHeader()
	if header.Get("Content-Encoding") != "" {
		return false
	}
	_, hasContentType := header["Content-Type"]
	return !hasContentType
}

func canCompressStatus(statusCode int) bool {
	return statusCode >= http.StatusOK && statusCode < http.StatusBadRequest &&
		statusCode != http.StatusNoContent && statusCode != http.StatusNotModified
}

func (w *gzipResponseWriter) shouldCompress(statusCode int) bool {
	header := w.buffer.FinalHeader()
	if !canCompressStatus(statusCode) {
		return false
	}
	// Byte ranges describe the original representation.
	if statusCode == http.StatusPartialContent || header.Get("Content-Range") != "" {
		return false
	}

	// Check content type
	contentType := header.Get("Content-Type")
	if contentType == "" {
		return false
	}

	// Skip already compressed content
	if header.Get("Content-Encoding") != "" {
		return false
	}

	// Skip streaming content types
	lowerContentType := strings.ToLower(contentType)
	if strings.Contains(lowerContentType, "stream") ||
		strings.Contains(lowerContentType, "websocket") {
		return false
	}

	// Skip binary content
	for _, ct := range compressedContentTypePrefixes {
		if strings.HasPrefix(lowerContentType, ct) {
			return false
		}
	}

	return true
}

func (w *gzipResponseWriter) ensureBuffer() {
	if w.buffer == nil {
		w.buffer = internaltransport.NewBufferedResponse(w.cfg.MaxBufferBytes)
		internaltransport.CopyHeaders(w.buffer.Header(), w.ResponseWriter.Header())
	}
}

func (w *gzipResponseWriter) commit(phase responsePhase) {
	header := w.ResponseWriter.Header()
	internaltransport.ReplaceHeaders(header, w.buffer.FinalHeader())
	internaltransport.EnsureNoSniff(header)
	w.ResponseWriter.WriteHeader(w.buffer.StatusCode())
	w.phase = phase
}

func (w *gzipResponseWriter) Flush() { _ = w.FlushError() }

func (w *gzipResponseWriter) FlushError() error {
	switch w.phase {
	case phaseOpen:
		return w.flushImplicitResponse()
	case phaseHijacked:
		return http.ErrHijacked
	case phaseSniff, phaseEligible:
		if !hasFlushCapability(w.ResponseWriter) {
			return http.ErrNotSupported
		}
		w.commit(phaseIdentity)
	case phaseGzip:
		if err := w.gz.Flush(); err != nil {
			return err
		}
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func hasFlushCapability(dst http.ResponseWriter) bool {
	for {
		switch writer := dst.(type) {
		case *internaltransport.VaryWriter:
			dst = writer.Unwrap()
		case interface{ FlushError() error }, http.Flusher:
			return true
		case interface{ Unwrap() http.ResponseWriter }:
			dst = writer.Unwrap()
		default:
			return false
		}
	}
}

func (w *gzipResponseWriter) flushImplicitResponse() error {
	dst := w.ResponseWriter.Header()
	original := dst.Clone()
	if w.buffer != nil {
		internaltransport.ReplaceHeaders(dst, w.buffer.Header())
		internaltransport.EnsureNoSniff(dst)
	}
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if errors.Is(err, http.ErrNotSupported) {
		internaltransport.ReplaceHeaders(dst, original)
		return err
	}
	if w.buffer != nil {
		w.buffer.WriteHeader(http.StatusOK)
	}
	w.phase = phaseIdentity
	return err
}

func (w *gzipResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if w.committed() {
		return nil, nil, http.ErrNotSupported
	}
	conn, rw, err := internaltransport.HijackIfSupported(w.ResponseWriter)
	if err != nil {
		return nil, nil, err
	}
	w.phase = phaseHijacked
	return conn, rw, nil
}
