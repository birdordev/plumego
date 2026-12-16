//go:build linux

package delivery

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestLiveNativeNginxReloadDrainsAndRollsBack(t *testing.T) {
	binary := os.Getenv("CMP_TEST_NATIVE_NGINX")
	if binary == "" || os.Geteuid() != 0 {
		t.Skip("requires a dedicated root Linux fixture with an Nginx binary")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 45*time.Second)
	t.Cleanup(cancel)
	releaseStream := make(chan struct{})
	finish := sync.OnceFunc(func() { close(releaseStream) })
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.WriteString(w, "first\n"); err != nil {
			t.Error(err)
			return
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
			return
		}
		select {
		case <-releaseStream:
			if _, err := io.WriteString(w, "last\n"); err != nil {
				t.Error(err)
			}
		case <-r.Context().Done():
			t.Error("Nginx cancelled the in-flight request")
		}
	}))
	defer upstream.Close()
	defer finish()

	dir := t.TempDir()
	root, err := openLNMPConfigRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	first := nginxReloadFixture(dir, upstream.URL, port, "v1", http.StatusNoContent)
	next := nginxReloadFixture(dir, upstream.URL, port, "v2", http.StatusNoContent)
	bad := nginxReloadFixture(dir, upstream.URL, port, "bad", http.StatusServiceUnavailable)
	for _, r := range []nativeLNMPRelease{first, next, bad} {
		path := filepath.Join(dir, r.site.Version+".conf")
		if err := os.WriteFile(path, []byte(r.files["nginx.conf"]), 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.CommandContext(ctx, binary, "-p", dir, "-c", path, "-t").CombinedOutput(); err != nil {
			t.Fatalf("validate fixture config: %v %s", err, out)
		}
	}
	if err := replaceLNMPUnits(root, first.nginxConfigFiles(), first.files, nil); err != nil {
		t.Fatal(err)
	}
	if err := replaceLNMPUnits(root, first.units, first.files, nil); err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	command := exec.CommandContext(ctx, binary, "-p", dir, "-c", filepath.Join(dir, "nginx.conf"), "-g", "daemon off;")
	command.Stdout, command.Stderr = logs, logs
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	t.Cleanup(func() {
		if err := command.Process.Signal(syscall.SIGQUIT); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Error(err)
		}
		if err := <-done; err != nil && !t.Failed() {
			t.Errorf("Nginx failed to exit gracefully: %v %s", err, logs.String())
		}
	})
	if err := first.awaitNginxRevision(ctx); err != nil {
		t.Fatalf("initial Nginx revision did not become ready: %v", err)
	}
	pid := fmt.Sprint(command.Process.Pid)
	signals := 0
	control := lnmpNginxControl{
		invocations: func(context.Context, []string) (string, error) {
			return pid, command.Process.Signal(syscall.Signal(0))
		},
		signal: func(_ context.Context, unit string) error {
			if unit != "fixture-nginx.service" {
				return fmt.Errorf("unexpected unit %q", unit)
			}
			signals++
			return command.Process.Signal(syscall.SIGHUP)
		},
	}
	wantBaseline, err := nativeLNMPBootBaseline(pid)
	if err != nil {
		t.Fatal(err)
	}
	if _, started, err := control.resumeBaseline(ctx, root, next, first); err != nil || started {
		t.Fatalf("untouched release entered the continuation path: started=%t err=%v", started, err)
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/stream", port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := stream.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	reader := bufio.NewReader(stream.Body)
	line, err := reader.ReadString('\n')
	if err != nil || line != "first\n" || stream.Header.Get(lnmpNginxRevisionHeader) != first.site.nginxRevision() {
		t.Fatalf("the original request did not start under the first revision: %q %v", line, err)
	}
	// 在首次原子替换后、发送 HUP 前模拟中断。
	if err := writeLNMPInstalledFile(root, "nginx.conf", "# unapproved configuration\n", true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := control.resumeBaseline(ctx, root, next, first); !errors.Is(err, errLNMPRelease) {
		t.Fatalf("unapproved configuration reached the continuation baseline: %v", err)
	}
	if err := writeLNMPInstalledFile(root, "nginx.conf", next.files["nginx.conf"], true); err != nil {
		t.Fatal(err)
	}
	unit := first.units[2]
	if err := writeLNMPInstalledFile(root, unit, "# unapproved unit\n", true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := control.resumeBaseline(ctx, root, next, first); !errors.Is(err, errLNMPRelease) {
		t.Fatalf("unapproved unit reached the continuation baseline: %v", err)
	}
	if err := writeLNMPInstalledFile(root, unit, first.files[unit], true); err != nil {
		t.Fatal(err)
	}
	restarted := control
	reads := 0
	restarted.invocations = func(context.Context, []string) (string, error) {
		reads++
		return fmt.Sprint(reads), nil
	}
	if _, _, err := restarted.resumeBaseline(ctx, root, next, first); !errors.Is(err, errLNMPRelease) || reads != 2 {
		t.Fatalf("service restart during continuation: reads=%d err=%v", reads, err)
	}
	baseline, started, err := control.resumeBaseline(ctx, root, next, first)
	if err != nil || !started || baseline.digest != wantBaseline || baseline.invocations != pid || signals != 0 {
		t.Fatalf("partial configuration could not reuse the original approval: %+v %t %v, HUP=%d", baseline, started, err, signals)
	}
	state, err := control.switchRelease(ctx, root, next, first, pid)
	if state != "active" || err != nil || signals != 1 {
		t.Fatalf("healthy replacement did not become ready: %s %v, HUP=%d", state, err, signals)
	}
	finish()
	body, err := io.ReadAll(reader)
	if err != nil || string(body) != "last\n" {
		t.Fatalf("the original stream did not finish after cutover: %q %v", body, err)
	}

	// 模拟现场已恢复健康，但上一次确认回执丢失。
	state, err = control.switchRelease(ctx, root, next, first, pid)
	if state != "active" || err != nil || signals != 1 {
		t.Fatalf("healthy retry reloaded an already active revision: %s %v, HUP=%d", state, err, signals)
	}

	// 模拟 HUP 已生效，但候选版尚未就绪时中断。
	if err := replaceLNMPUnits(root, bad.nginxConfigFiles(), bad.files, next.files); err != nil {
		t.Fatal(err)
	}
	if err := control.signal(ctx, bad.units[2]); err != nil {
		t.Fatal(err)
	}
	if loaded, err := bad.awaitNginxRevisionOrStaged(ctx, bad.site.nginxRevision()); err != nil || !loaded {
		t.Fatalf("the previously signalled revision did not load: %v", err)
	}
	baseline, started, err = control.resumeBaseline(ctx, root, bad, next)
	if err != nil || !started || baseline.digest != wantBaseline {
		t.Fatalf("could not recognize the unhealthy approved revision for continuation: %+v %t %v", baseline, started, err)
	}
	state, err = control.switchRelease(ctx, root, bad, next, pid)
	if state != "rolled_back" || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "HTTP 503") ||
		signals != 3 {
		t.Fatalf("unhealthy replacement was not restored to the previous revision: %s %v, HUP=%d", state, err, signals)
	}
	if err := next.awaitNginxRevision(ctx); err != nil {
		t.Fatalf("restored Nginx revision did not become ready: %v", err)
	}
	for _, path := range next.nginxConfigFiles() {
		body, found, err := readLNMPInstalledFile(root, path)
		if err != nil || !found || body != next.files[path] {
			t.Fatalf("rollback did not restore %s: %v", path, err)
		}
	}
}

func nginxReloadFixture(dir, upstream string, port int, version string, status int) nativeLNMPRelease {
	site := NativeLNMPProfile{Name: "fixture", Version: version, WebPort: port, Content: filepath.Join(dir, version), Config: dir}
	config := fmt.Sprintf(`
pid "%s";
error_log stderr;
events {}
http {
  access_log off;
  client_body_temp_path "%s";
  proxy_temp_path "%s";
  fastcgi_temp_path "%s";
  uwsgi_temp_path "%s";
  scgi_temp_path "%s";
  server {
    listen 127.0.0.1:%d;
    add_header %s %s always;
    location = /readyz { return %d; }
    location = /stream { proxy_buffering off; proxy_pass %s; }
  }
}
`, filepath.Join(dir, "nginx.pid"), filepath.Join(dir, "body"), filepath.Join(dir, "proxy"), filepath.Join(dir, "fastcgi"),
		filepath.Join(dir, "uwsgi"), filepath.Join(dir, "scgi"), port, lnmpNginxRevisionHeader, site.nginxRevision(), status, upstream)
	return nativeLNMPRelease{
		site: site, units: []string{"fixture-mysql.service", "fixture-php.service", "fixture-nginx.service"},
		files: map[string]string{"nginx.conf": config, "fixture-nginx.sha256": sum([]byte(config)),
			"fixture-mysql.service": "# mysql fixture\n", "fixture-php.service": "# php fixture\n", "fixture-nginx.service": "# nginx fixture\n"},
	}
}
