package localruntime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestKiriApprovalScope(t *testing.T) {
	for _, action := range strings.Fields("terminal files files-write logs machine-create machine-start machine-stop machine-delete machine-lease k3s-start k3s-stop k3s-delete preview share") {
		p := OperationPlan{Kind: kiriKind, Action: action, Version: "v1", Target: "local", Resource: "a", ArtifactSHA256: digest([]byte("config")), BaselineSHA256: digest([]byte("state"))}
		if kiriState(action) == "closed" {
			p.Size = 60
			if action != "machine-lease" {
				p.Manifest = "18325"
			}
		}
		switch action {
		case "machine-create", "machine-lease":
			p.Source = "ubuntu"
		case "preview", "share":
			p.Source = strings.Repeat("a", 40)
		}
		p.SHA256 = kiriPlanHash(p)
		if !p.valid() || !p.requiresOperationManager() || !p.renewable() || !p.acceptsReceipt(OperationReceipt{SHA256: p.SHA256, Status: "succeeded", State: kiriState(action)}) {
			t.Fatal(action)
		}
		p.Resource = "swapped"
		if p.valid() {
			t.Fatal("unbound target", action)
		}
		p.Size = 3601
		p.SHA256 = kiriPlanHash(p)
		if p.valid() {
			t.Fatal("ttl", action)
		}
	}
}

func TestKiriToolsRejectCrossOrigin(t *testing.T) {
	host := "127.0.0.1:50001"
	handler := kiriTools{host: host, close: func() {}}
	for _, origin := range []string{"", "https://example.invalid", "http://" + host} {
		r := httptest.NewRequest("POST", "http://"+host+"/input", nil)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
}

func mockKiriTunnel(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "kiri")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' '{\"event\":\"live\",\"url\":\"https://demo.runkiri.cloud\"}'\nexec sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return bin
}
func TestKiriShareLink(t *testing.T) {
	dir := t.TempDir()
	j := kiriJob{kiriProfile: kiriProfile{Home: dir, Binary: mockKiriTunnel(t, dir), LinkFile: filepath.Join(dir, "link")}}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- j.share(ctx) }()
	for {
		b, err := privateFile(j.LinkFile, 256)
		if err == nil && strings.TrimSpace(string(b)) == "https://demo.runkiri.cloud" {
			break
		}
		select {
		case <-done:
			t.Fatal("tunnel exited before the link was written")
		case <-ctx.Done():
			t.Fatal("missing private link")
		case <-time.After(20 * time.Millisecond):
		}
	}
	cancel()
	if !<-done {
		t.Fatal("share failed")
	}
	if _, err := os.Lstat(j.LinkFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("link not removed")
	}
}

func TestLiveKiriOperations(t *testing.T) {
	home := os.Getenv("CMP_TEST_KIRI_LAB")
	if home == "" {
		t.Skip("需要独立的 Kiri 测试实例")
	}
	socket := os.Getenv("CMP_TEST_KIRI_SOCKET")
	if !cleanAbsolute(home) || socket != filepath.Join(home, ".kiri/run/docker.sock") {
		t.Fatal("invalid lab")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	cfg := collectorConfig{Docker: &dockerSource{Name: "test", EngineID: os.Getenv("CMP_TEST_KIRI_ID"), Socket: socket, Projects: []string{"kiri-test"}}}
	dir := t.TempDir()
	key := rand.Text() + rand.Text()
	keyPath := filepath.Join(dir, "access")
	if err := os.WriteFile(keyPath, []byte(key), 0600); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(dir, "job")
	cfg.KiriProfiles = []string{profile}
	for _, action := range []string{"files-write", "terminal", "logs", "preview", "share"} {
		t.Run(action, func(t *testing.T) {
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := l.Addr().(*net.TCPAddr).Port
			addr := "http://" + l.Addr().String()
			_ = l.Close()
			p := kiriProfile{Name: "test", Version: "v1", Action: action, Target: "kiri-test-web-1", Home: home, Binary: filepath.Join(home, "unused"), Docker: docker, Seconds: 30, User: 65532, Directory: "/tmp", Port: port, PasswordFile: keyPath}
			if action == "share" {
				p.Binary = mockKiriTunnel(t, dir)
				p.LinkFile = filepath.Join(dir, "link")
			}
			if action == "preview" || action == "share" {
				p.Git = "/usr/bin/git"
				p.Repository = filepath.Join(home, "fixture")
				p.Commit = os.Getenv("CMP_TEST_KIRI_COMMIT")
				p.AppPort = 8080
				p.Target = "test"
			}
			raw, err := json.Marshal(p)
			if err != nil || os.WriteFile(profile, raw, 0600) != nil {
				t.Fatal("profile")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			j, closeClient, err := cfg.openKiri(p.Name)
			if err != nil {
				t.Fatal(err)
			}
			defer closeClient()
			plan, err := j.plan(ctx)
			if err != nil {
				t.Fatal(err)
			}
			op := Operation{OperationInput: OperationInput{ID: "lab-" + action, Plan: plan}}
			if state, sent := kiriOperation(ctx, cfg, op, true, func(context.Context) error { return ErrConflict }); sent || state != "" {
				t.Fatal("denial bypass")
			}
			done := make(chan string, 1)
			go func() {
				state, _ := kiriOperation(ctx, cfg, op, true, func(context.Context) error { return nil })
				done <- state
			}()
			client := &http.Client{Timeout: 6 * time.Second}
			for {
				select {
				case state := <-done:
					t.Fatal("closed before ready", state)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(150 * time.Millisecond):
				}
				res, err := client.Get(addr)
				if err == nil {
					b, _ := io.ReadAll(res.Body)
					_ = res.Body.Close()
					if action == "share" {
						if res.StatusCode != http.StatusUnauthorized {
							t.Fatal("anonymous access", res.StatusCode)
						}
						if _, err := privateFile(p.LinkFile, 256); err != nil {
							continue
						}
						req, err := http.NewRequestWithContext(ctx, "GET", addr, nil)
						if err != nil {
							t.Fatal(err)
						}
						req.SetBasicAuth("preview", key)
						auth, err := client.Do(req)
						if err != nil {
							t.Fatal(err)
						}
						body, readErr := io.ReadAll(auth.Body)
						_ = auth.Body.Close()
						if readErr != nil || auth.StatusCode != 200 || !strings.Contains(string(body), "cm-preview-ok") {
							t.Fatal("preview authentication", auth.StatusCode)
						}
						break
					}
					if res.StatusCode == 200 && (action != "preview" || strings.Contains(string(b), "cm-preview-ok")) {
						break
					}
				}
			}
			request := func(path, body string) *http.Response {
				req, err := http.NewRequestWithContext(ctx, "POST", addr+path, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Origin", addr)
				req.Header.Set("X-Site-Key", key)
				req.Header.Set("X-Rows", "37")
				req.Header.Set("X-Cols", "92")
				req.Header.Set("X-File", "sample-"+strconv.Itoa(port))
				res, err := client.Do(req)
				if err != nil {
					t.Fatal(path, err)
				}
				t.Cleanup(func() { _ = res.Body.Close() })
				if res.StatusCode >= 300 {
					t.Fatal(path, res.StatusCode)
				}
				return res
			}
			switch action {
			case "files-write":
				request("/upload", "ok")
				b, err := io.ReadAll(request("/download", "").Body)
				if err != nil || string(b) != "ok" {
					t.Fatal("file round trip", err)
				}
			case "terminal":
				stream := request("/stream", "")
				request("/resize", "")
				request("/input", "stty size; test -t 0 && echo cm-shell-$(printf ok)\nexit\n")
				b, _ := io.ReadAll(stream.Body)
				if !strings.Contains(string(b), "37 92") || !strings.Contains(string(b), "cm-shell-ok") {
					t.Fatal("terminal round trip")
				}
			case "logs":
				request("/stream", "")
			}
			cancel()
			if state := <-done; state != "closed" {
				t.Fatal("session cleanup", state)
			}
			if action == "share" {
				if _, err := os.Lstat(p.LinkFile); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("link retained")
				}
			}
		})
	}
}

func TestKiriEnvironmentReadback(t *testing.T) {
	for _, action := range []string{"machine-create", "machine-start", "machine-stop", "machine-delete", "k3s-start", "k3s-stop", "k3s-delete"} {
		t.Run(action, func(t *testing.T) {
			root := t.TempDir()
			target := "dev"
			name := "machine-dev"
			labels := map[string]string{"dev.kiri.machine": "dev"}
			if strings.HasPrefix(action, "k3s-") {
				name = "kiri-k8s"
				target = name
				labels = map[string]string{"dev.kiri.k8s": "1"}
			}
			id := strings.Repeat("a", 64)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data any
				switch r.URL.Path {
				case "/info":
					data = map[string]any{"ID": "kiri", "DefaultRuntime": "kiri", "OperatingSystem": "Kiri", "KiriVersion": "0.3.3", "OSType": "linux"}
				case "/version":
					data = map[string]any{"Components": []map[string]string{{"Name": "Kiri"}}}
				case "/volumes/plumego-kiri-identity":
					data = map[string]any{"Name": "plumego-kiri-identity", "Scope": "local", "Driver": "local", "CreatedAt": "2026-01-01T00:00:00Z", "Labels": map[string]string{"dev.plumego.kiri.instance": strings.Repeat("a", 64)}}
				case "/containers/" + name + "/json":
					_, err := os.Stat(filepath.Join(root, "call"))
					if err != nil && (action == "machine-create" || action == "k3s-start") || err == nil && strings.HasSuffix(action, "delete") {
						http.NotFound(w, r)
						return
					}
					status := "running"
					if err == nil && strings.HasSuffix(action, "stop") || err != nil && action == "machine-start" {
						status = "exited"
					}
					data = map[string]any{"Id": id, "Name": "/" + name, "Config": map[string]any{"Labels": labels}, "State": map[string]string{"Status": status}}
				default:
					http.NotFound(w, r)
					return
				}
				if err := json.NewEncoder(w).Encode(data); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
			}}}
			defer client.CloseIdleConnections()
			engine, err := runtimeIdentity(t.Context(), client, "docker")
			if err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(root, "kiri")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s' \"$*\" > \"$HOME/call\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			j := kiriJob{client: client, engine: dockerSource{EngineID: engine, Socket: filepath.Join(root, "run/docker.sock")}, kiriProfile: kiriProfile{Name: "job", Target: target, Version: "v1", Action: action, Distro: "alpine", Home: root, Docker: bin, Binary: bin}}
			p, err := j.plan(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			state, sent := j.environment(t.Context())
			if !sent || !p.matchesState(state) {
				t.Fatal(state)
			}
			raw, err := os.ReadFile(filepath.Join(root, "call"))
			if err != nil || len(raw) == 0 {
				t.Fatal("missing dispatch")
			}
			if strings.HasPrefix(action, "k3s-") && string(raw) != "k8s "+strings.TrimPrefix(action, "k3s-") {
				t.Fatal("unexpected k8s command")
			}
		})
	}
}

func TestLiveKiriCrash(t *testing.T) {
	home := os.Getenv("CMP_TEST_KIRI_LAB")
	if home == "" {
		t.Skip("需要独立实例")
	}
	socket := os.Getenv("CMP_TEST_KIRI_SOCKET")
	if !cleanAbsolute(home) || socket != filepath.Join(home, ".kiri/run/docker.sock") {
		t.Fatal("lab")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	dir := os.Getenv("CMP_KIRI_CHILD")
	child := dir != ""
	if !child {
		dir = t.TempDir()
	}
	cfg := collectorConfig{OperationJournal: dir, KiriProfiles: []string{filepath.Join(dir, "job")}, Docker: &dockerSource{Name: "test", EngineID: os.Getenv("CMP_TEST_KIRI_ID"), Socket: socket}}
	if child {
		lock, err := lockKiriJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		j, release, err := cfg.openKiri("crash")
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		plan, err := j.plan(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		j.preview(t.Context(), Operation{OperationInput: OperationInput{ID: "crash", Plan: plan}})
		return
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := "http://" + l.Addr().String()
	p := kiriProfile{Name: "crash", Version: "v1", Action: "preview", Target: "test", Home: home, Binary: filepath.Join(home, "unused"), Docker: docker, Seconds: 90, Port: l.Addr().(*net.TCPAddr).Port, Git: "/usr/bin/git", Repository: filepath.Join(home, "fixture"), Commit: os.Getenv("CMP_TEST_KIRI_COMMIT"), AppPort: 8080}
	_ = l.Close()
	raw, err := json.Marshal(p)
	if err != nil || os.WriteFile(cfg.KiriProfiles[0], raw, 0600) != nil {
		t.Fatal("profile")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLiveKiriCrash$")
	cmd.Env = append(os.Environ(), "CMP_KIRI_CHILD="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	client := http.Client{Timeout: time.Second}
	for {
		res, err := client.Get(addr)
		if err == nil {
			_ = res.Body.Close()
			if res.StatusCode == 200 {
				break
			}
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	if lock, err := lockKiriJournal(dir); err == nil {
		_ = lock.Close()
		t.Fatal("concurrent recovery")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if cmd.Wait() == nil {
		t.Fatal("expected interrupted process")
	}
	lock, err := lockKiriJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	j, release, err := cfg.openKiri(p.Name)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	data, err := privateFile(j.recoveryPath(), 4096)
	var record kiriRecovery
	if err != nil || json.Unmarshal(data, &record) != nil || !validSHA(record.ID) {
		t.Fatal("missing record")
	}
	stale := record
	stale.ID = strings.Repeat("0", 64)
	if j.reclaim(ctx, stale) {
		t.Fatal("foreign replacement")
	}
	if err := cfg.recoverKiri(ctx); err != nil {
		t.Fatal(err)
	}
	if err := cfg.recoverKiri(ctx); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/containers/" + record.ID + "/json", "/images/" + record.Tag + "/json"} {
		if err := dockerGet(ctx, j.client, "http://docker", path, "", new(any)); !errors.Is(err, errDockerAbsent) {
			t.Fatal("residual", err)
		}
	}
}

func TestKiriTunnelParentCrash(t *testing.T) {
	if dir := os.Getenv("CMP_KIRI_WATCH_TEST"); dir != "" {
		j := kiriJob{kiriProfile: kiriProfile{Home: dir, Binary: filepath.Join(dir, "tunnel"), LinkFile: filepath.Join(dir, "link")}}
		j.share(t.Context())
		return
	}
	dir := t.TempDir()
	script := `#!/bin/sh
trap 'exit 0' TERM
echo '{"event":"live","url":"https://sample.runkiri.cloud"}'
while true; do echo x >> "$HOME/alive"; sleep 0.05; done
`
	if err := os.WriteFile(filepath.Join(dir, "tunnel"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestKiriTunnelParentCrash$")
	cmd.Env = append(os.Environ(), "CMP_KIRI_WATCH_TEST="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pulse := filepath.Join(dir, "alive")
	for {
		if f, err := os.Stat(pulse); err == nil && f.Size() >= 4 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	time.Sleep(250 * time.Millisecond)
	a, err := os.Stat(pulse)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	b, err := os.Stat(pulse)
	if err != nil || a.Size() != b.Size() {
		t.Fatal("orphan tunnel")
	}
}
