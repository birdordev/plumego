package localruntime

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func nativeLNMPFixtureLogDirectory(site string) string {
	return "/var/log/plumego-lnmp-" + site + "-nginx"
}

func reserveNativeLNMPFixtureLogs(t *testing.T, site string) {
	t.Helper()
	dir := nativeLNMPFixtureLogDirectory(site)
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fixture log directory must be unused: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
}

func verifyNativeLNMPTrafficLog(t *testing.T, site string, port int) {
	t.Helper()
	const query = "plumego-private-fixture-value"
	dir := nativeLNMPFixtureLogDirectory(site)
	source := websiteTrafficSource{Name: site, Format: "nginx", Path: filepath.Join(dir, "access.jsonl"),
		Routes: map[string]string{"/index.html": "landing"}}
	ctx := t.Context()
	client := &http.Client{Timeout: 3 * time.Second}
	unit := "plumego-lnmp-" + site + "-nginx.service"
	get := func() {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/index.html?token=%s", port, query), nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_, readErr := io.Copy(io.Discard, response.Body)
		if err := errors.Join(readErr, response.Body.Close()); err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("probe native site: status=%d err=%v", response.StatusCode, err)
		}
	}
	checkpoint := WebsiteTrafficCheckpoint{}
	collect := func(step string, grace time.Duration) {
		t.Helper()
		// 响应正文读完时，工作进程可能尚未追加日志。只推进采集游标，不重发业务请求。
		deadline := time.Now().Add(3 * time.Second)
		for {
			now := time.Now().Add(grace)
			batch, changed, err := nextWebsiteTrafficBatch(source, checkpoint, now)
			if err != nil || !batch.valid(now) || batch.Gap || batch.Dropped != 0 || len(batch.Buckets) > 1 {
				t.Fatalf("%s: collect native site access log: changed=%v gap=%v dropped=%d buckets=%d err=%v", step, changed, batch.Gap, batch.Dropped, len(batch.Buckets), err)
			}
			if changed {
				checkpoint = WebsiteTrafficCheckpoint{Revision: checkpoint.Revision + 1, Format: source.Format, Cursor: batch.Cursor}
			}
			if len(batch.Buckets) == 1 {
				b := batch.Buckets[0]
				if !changed || b.Route != "landing" || b.Requests != 1 || b.PageViews != 1 {
					t.Fatalf("%s: unexpected site counters: %+v", step, b)
				}
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: missing request after reading %d bytes of the current log", step, batch.Cursor.Offset)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	get()
	collect("initial", 0)
	before, err := os.Stat(source.Path)
	if err != nil {
		t.Fatal(err)
	}
	folder, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if before.Mode().Perm() != 0600 || folder.Mode().Perm() != 0700 {
		t.Fatal("systemd did not protect native site access logs")
	}
	if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "restart", unit).Run(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		response, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/readyz", port))
		if err == nil {
			if err := response.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if response.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("site did not return after Nginx restart: %v", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	get()
	collect("restart", 0)
	after, err := os.Stat(source.Path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("Nginx restart replaced its access log: %v", err)
	}
	if err := os.Rename(source.Path, source.Path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := exec.CommandContext(ctx, "/usr/bin/systemctl", "kill", "--kill-whom=main", "--signal=USR1", unit).Run(); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(source.Path); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) || time.Now().After(deadline) {
			t.Fatalf("access log reopen failed: %v", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	get()
	collect("rotation", trafficRotateGrace+time.Second)
	for index, path := range []string{source.Path, source.Path + ".1"} {
		data, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(data), query) {
			t.Fatalf("native access log unavailable or exposed the query: %v", err)
		}
		if count := strings.Count(string(data), `"uri":"/index.html"`); count != index+1 {
			t.Fatalf("log %s contains %d landing requests, want %d", filepath.Base(path), count, index+1)
		}
	}
}
