package localruntime

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 仅限一次性站点。每组额外绑定测试引擎身份，不能用布尔开关误启用。
func isolatedKiri(t *testing.T, enable string) kiriJob {
	t.Helper()
	id := os.Getenv(enable)
	if id == "" {
		t.Skip("未授权此项隔离验收")
	}
	home := os.Getenv("CMP_TEST_KIRI_LAB")
	socket := os.Getenv("CMP_TEST_KIRI_SOCKET")
	binary := os.Getenv("CMP_TEST_KIRI_BINARY")
	if id != os.Getenv("CMP_TEST_KIRI_ID") || !cleanAbsolute(home) || !cleanAbsolute(binary) || socket != filepath.Join(home, ".kiri/run/docker.sock") {
		t.Fatal("lab")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	client, release, err := localDockerClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	j := kiriJob{kiriProfile: kiriProfile{Name: "live", Version: "v1", Home: home, Binary: binary, Docker: docker}, engine: dockerSource{Name: "lab", EngineID: id, Socket: socket}, client: client, journal: t.TempDir()}
	if !j.verify(t.Context()) {
		t.Fatal("identity")
	}
	return j
}
func TestLiveKiriEnvironments(t *testing.T) {
	for _, kind := range []string{"machine", "k3s"} {
		t.Run(kind, func(t *testing.T) {
			j := isolatedKiri(t, "CMP_TEST_KIRI_PRIVILEGED_ID")
			actions := []string{"machine-create", "machine-stop", "machine-start", "machine-delete", "machine-lease"}
			j.Target = "lab-" + strings.ToLower(rand.Text())
			j.Distro = "alpine"
			if kind == "k3s" {
				j.Target = "kiri-k8s"
				j.Distro = ""
				actions = []string{"k3s-start", "k3s-stop", "k3s-start", "k3s-delete"}
			}
			j.Action = actions[0]
			if v, err := j.instance(t.Context()); err != nil || v.ID != "" {
				t.Fatal("requires empty lab")
			}
			var owned string
			for _, action := range actions {
				j.Action = action
				if action == "machine-lease" {
					j.Seconds = 10
				}
				if !j.valid() {
					t.Fatal(action)
				}
				if _, err := j.plan(t.Context()); err != nil || j.baseline != owned {
					t.Fatal("baseline", action)
				}
				state, sent := j.environment(t.Context())
				if !sent || state != kiriState(action) {
					t.Fatal("readback", action)
				}
				v, err := j.instance(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				owned = v.ID
				if state == "running" && kind == "k3s" {
					ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
					for j.docker(ctx, "exec", owned, "k3s", "kubectl", "get", "--raw=/readyz").Run() != nil {
						if ctx.Err() != nil {
							cancel()
							t.Fatal("k3s readiness")
						}
						time.Sleep(time.Second)
					}
					cancel()
				}
			}
			if owned != "" {
				t.Fatal("residual")
			}
		})
	}
}

func TestLiveKiriPublic(t *testing.T) {
	j := isolatedKiri(t, "CMP_TEST_KIRI_PUBLIC_ID")
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	j.Port = l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	j.Action = "share"
	j.Target = "public-test"
	j.Seconds = 60
	j.Repository = filepath.Join(j.Home, "fixture")
	j.Git = "/usr/bin/git"
	j.Commit = os.Getenv("CMP_TEST_KIRI_COMMIT")
	j.AppPort = 8080
	j.PasswordFile = filepath.Join(j.journal, "password")
	j.LinkFile = filepath.Join(j.journal, "link")
	key := rand.Text() + rand.Text()
	if !j.valid() || os.WriteFile(j.PasswordFile, []byte(key), 0600) != nil {
		t.Fatal("fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	plan, err := j.plan(ctx)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() {
		state, _ := j.preview(ctx, Operation{OperationInput: OperationInput{ID: "public", Plan: plan}})
		done <- state
		close(done)
	}()
	defer func() {
		cancel()
		if <-done != "closed" {
			t.Error("cleanup")
		}
		if _, err := os.Lstat(j.LinkFile); !errors.Is(err, os.ErrNotExist) {
			t.Error("link")
		}
	}()
	var link string
	for {
		raw, err := privateFile(j.LinkFile, 512)
		if err == nil && strings.HasSuffix(string(raw), "\n") {
			link = strings.TrimSpace(string(raw))
			break
		}
		select {
		case <-done:
			t.Fatal("tunnel exited")
		case <-ctx.Done():
			t.Fatal("timeout")
		case <-time.After(100 * time.Millisecond):
		}
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, auth := range []bool{false, true} {
		req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
		if err != nil {
			t.Fatal("url")
		}
		if auth {
			req.SetBasicAuth("preview", key)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal("https")
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
		_ = resp.Body.Close()
		if err != nil || !auth && resp.StatusCode != 401 || auth && (resp.StatusCode != 200 || string(body) != "cm-preview-ok") {
			t.Fatal("unexpected public response", resp.StatusCode)
		}
	}
}
