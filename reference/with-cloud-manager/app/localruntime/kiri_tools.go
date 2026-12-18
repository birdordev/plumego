package localruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed kiri_tools.html
var kiriToolsPage string

type kiriTools struct {
	job      kiriJob
	host     string
	key      [32]byte
	close    context.CancelFunc
	active   atomic.Bool
	failures atomic.Int32
	mu       sync.Mutex
	input    io.WriteCloser
	execID   string
}

func kiriKey(path string) ([32]byte, error) {
	b, err := privateFile(path, 512)
	b = bytes.TrimSuffix(b, []byte("\n"))
	if err != nil || len(b) < 32 || bytes.ContainsAny(b, " \t\r\n:") {
		return [32]byte{}, errConfig
	}
	return sha256.Sum256(b), nil
}

func (j kiriJob) serveTools(ctx context.Context) (string, bool) {
	key, err := kiriKey(j.PasswordFile)
	if err != nil {
		return "", false
	}
	host := "127.0.0.1:" + strconv.Itoa(j.Port)
	listener, err := net.Listen("tcp4", host)
	if err != nil {
		return "", false
	}
	session, cancel := context.WithTimeout(ctx, time.Duration(j.Seconds)*time.Second)
	defer cancel()
	tools := &kiriTools{job: j, host: host, key: key, close: cancel}
	srv := &http.Server{Handler: tools, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 12 * time.Second, IdleTimeout: 8 * time.Second, MaxHeaderBytes: 8192,
		BaseContext: func(net.Listener) context.Context { return session }}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener); cancel() }()
	<-session.Done()
	if srv.Close() != nil || !errors.Is(<-done, http.ErrServerClosed) {
		return "", true
	}
	return "closed", true
}

var kiriFileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,126}$`)

func (t *kiriTools) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	if r.Host != t.host || r.URL.RawQuery != "" {
		w.WriteHeader(403)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, strings.ReplaceAll(kiriToolsPage, "__ACTION__", t.job.Action))
		return
	}
	if r.Method != "POST" || r.Header.Get("Origin") != "http://"+t.host {
		w.WriteHeader(403)
		return
	}
	key := sha256.Sum256([]byte(r.Header.Get("X-Site-Key")))
	if subtle.ConstantTimeCompare(key[:], t.key[:]) != 1 {
		if t.failures.Add(1) >= 8 {
			t.close()
		}
		w.WriteHeader(403)
		return
	}
	if r.URL.Path == "/close" {
		w.WriteHeader(http.StatusNoContent)
		_ = http.NewResponseController(w).Flush()
		t.close()
		return
	}
	j := t.job
	ctx := r.Context()
	current, err := kiriKey(j.PasswordFile)
	if err != nil || subtle.ConstantTimeCompare(current[:], t.key[:]) != 1 || !j.verify(ctx) {
		w.WriteHeader(409)
		t.close()
		return
	}
	v, err := j.instance(ctx)
	if err != nil || v.ID != j.baseline || v.State.Status != "running" || v.State.StartedAt != j.started {
		w.WriteHeader(409)
		t.close()
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if r.URL.Path == "/resize" && j.Action == "terminal" {
		t.resize(w, r)
		return
	}
	if r.URL.Path == "/input" && j.Action == "terminal" {
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
		if err != nil {
			w.WriteHeader(413)
			return
		}
		t.mu.Lock()
		input := t.input
		t.mu.Unlock()
		if input == nil {
			w.WriteHeader(409)
			return
		}
		if _, err := input.Write(b); err != nil {
			w.WriteHeader(409)
			return
		}
		w.WriteHeader(204)
		return
	}
	if !t.active.CompareAndSwap(false, true) {
		w.WriteHeader(409)
		return
	}
	defer t.active.Store(false)
	if r.URL.Path == "/stream" && (j.Action == "logs" || j.Action == "terminal") {
		t.stream(ctx, w)
		return
	}
	if !strings.HasPrefix(j.Action, "files") {
		w.WriteHeader(403)
		return
	}
	t.file(ctx, w, r)
}

func (t *kiriTools) stream(parent context.Context, w http.ResponseWriter) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	j := t.job
	var out io.Reader
	if j.Action == "terminal" {
		stream, id, err := j.pty(ctx)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		t.mu.Lock()
		t.input, t.execID = stream, id
		t.mu.Unlock()
		stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
		defer func() {
			t.mu.Lock()
			t.input, t.execID = nil, ""
			t.mu.Unlock()
			if stop() {
				_ = stream.Close()
			}
		}()
		out = stream
	} else {
		cmd := j.docker(ctx, "logs", "--timestamps", "--tail", "100", "--follow", j.baseline)
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			w.WriteHeader(502)
			return
		}
		cmd.Stderr = cmd.Stdout
		if cmd.Start() != nil {
			w.WriteHeader(502)
			return
		}
		defer func() { cancel(); _ = cmd.Wait() }()
		out = pipe
	}
	controller := http.NewResponseController(w)
	_ = controller.Flush()
	go func() {
		tick := time.NewTicker(3 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				current, err := kiriKey(j.PasswordFile)
				v, check := j.instance(ctx)
				if err != nil || subtle.ConstantTimeCompare(current[:], t.key[:]) != 1 || check != nil || v.ID != j.baseline || v.State.StartedAt != j.started || !j.verify(ctx) {
					cancel()
					return
				}
			}
		}
	}()
	buf := make([]byte, 8192)
	for total := 0; total < 16<<20; {
		n, err := out.Read(buf)
		if n > 0 {
			total += n
			_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, e := w.Write(buf[:n]); e != nil || controller.Flush() != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	cancel()
}

func (t *kiriTools) file(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	j := t.job
	name := r.Header.Get("X-File")
	if r.URL.Path != "/list" && !kiriFileName.MatchString(name) {
		w.WriteHeader(400)
		return
	}
	// 只允许指定目录下的普通文件。上传采用排他创建，不覆盖已有文件。
	script := `cd -P "$1" && [ "$(pwd -P)" = "$1" ] || exit 1; `
	switch r.URL.Path {
	case "/list":
		script += `for f in *; do [ -f "$f" ] && [ ! -L "$f" ] && printf '%s\n' "$f"; done; exit 0`
	case "/download":
		script += `[ -f "$2" ] && [ ! -L "$2" ] && cat "$2"`
	case "/upload":
		if j.Action != "files-write" {
			w.WriteHeader(403)
			return
		}
		script += `umask 077; set -C; [ ! -e "$2" ] && [ ! -L "$2" ] && cat > "$2"`
	default:
		w.WriteHeader(403)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := j.docker(ctx, "exec", "-i", "--user", strconv.Itoa(j.User), j.baseline, "/bin/sh", "-ec", script, "sh", j.Directory, name)
	if r.URL.Path == "/upload" {
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
		if err != nil {
			w.WriteHeader(413)
			return
		}
		cmd.Stdin = bytes.NewReader(b)
	}
	output := limitedOutput{left: 4 << 20}
	cmd.Stdout = &output
	if cmd.Run() != nil {
		w.WriteHeader(409)
		return
	}
	if r.URL.Path == "/download" {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment; filename="+name)
	}
	_, _ = w.Write(output.Bytes())
}
