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
	collect := func(now time.Time) {
		t.Helper()
		batch, changed, err := nextWebsiteTrafficBatch(source, checkpoint, now)
		if err != nil || !changed || !batch.valid(now) || batch.Gap || batch.Dropped != 0 || len(batch.Buckets) != 1 {
			t.Fatalf("collect native site access log: changed=%v gap=%v dropped=%d buckets=%d err=%v", changed, batch.Gap, batch.Dropped, len(batch.Buckets), err)
		}
		b := batch.Buckets[0]
		if b.Route != "landing" || b.Requests != 1 || b.PageViews != 1 {
			t.Fatalf("unexpected site counters: %+v", b)
		}
		checkpoint = WebsiteTrafficCheckpoint{Revision: checkpoint.Revision + 1, Format: source.Format, Cursor: batch.Cursor}
	}
	get()
	collect(time.Now())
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
	collect(time.Now())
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
	collect(time.Now().Add(trafficRotateGrace + time.Second))
	for _, path := range []string{source.Path, source.Path + ".1"} {
		data, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(data), query) {
			t.Fatalf("native access log unavailable or exposed the query: %v", err)
		}
	}
}
