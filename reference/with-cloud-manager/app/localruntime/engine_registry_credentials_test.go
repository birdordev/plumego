package localruntime

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEngineRegistryCredentialBindingAndRotation(t *testing.T) {
	const authority = "registry.example.test:5443"
	const oldSecret = "fixture-first-token"
	const newSecret = "fixture-next-token"
	ref := authority + "/team/app@sha256:" + strings.Repeat("a", 64)
	path := filepath.Join(t.TempDir(), "secret.json")
	profile := PodmanResourceProfile{
		Name: "site", Images: map[string]string{"app": ref}, RegistryCredentials: map[string]string{authority: path},
	}
	writeEngineRegistryCredential(t, path, registryCredential{authority, "fixture", oldSecret})
	for _, runtime := range []string{"docker", "podman"} {
		t.Run(runtime, func(t *testing.T) {
			engine := resourceEngine{PodmanResourceProfile: profile, runtime: runtime}
			target := engine.target("image", "app")
			plan := assertRegistryPullPlan(t, engine, target, authority)
			for _, password := range []string{oldSecret, newSecret} {
				writeEngineRegistryCredential(t, path, registryCredential{authority, "fixture", password})
				assertRegistryPullHeader(t, engine, target, authority, password)
				current := assertRegistryPullPlan(t, engine, target, authority)
				if current != plan {
					t.Fatal("credential rotation changed the approved plan")
				}
			}
			otherPath := filepath.Join(filepath.Dir(path), "rebound.json")
			engine.RegistryCredentials = map[string]string{authority: otherPath}
			if rebound := assertRegistryPullPlan(t, engine, target, authority); rebound.ArtifactSHA256 == plan.ArtifactSHA256 {
				t.Fatal("changing the credential binding kept the original approval fingerprint")
			}
			other := target
			other.registry = "other.example.test"
			if forged, err := engine.plan("pull-image", other, ""); err != nil || forged.valid() {
				t.Fatalf("accepted credentials for a different registry: %v", err)
			}
		})
	}
}

func assertRegistryPullPlan(t *testing.T, engine resourceEngine, target engineResourceTarget, authority string) OperationPlan {
	t.Helper()
	plan, err := engine.plan("pull-image", target, "")
	state, valid := plan.engineResourceBaseline()
	if err != nil || !plan.valid() || !plan.renewable() || !valid || state.Registry != authority ||
		strings.Contains(plan.Manifest, engine.RegistryCredentials[authority]) {
		t.Fatalf("invalid authenticated approval: %v", err)
	}
	return plan
}

func assertRegistryPullHeader(t *testing.T, engine resourceEngine, target engineResourceTarget, authority, password string) {
	t.Helper()
	const user = "fixture"
	requests := 0
	engine.client = &http.Client{Transport: leaseTestTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		header := req.Header.Get("X-Registry-Auth")
		if req.Method == http.MethodPost && req.URL.Path == "/images/create" {
			data, err := base64.URLEncoding.DecodeString(header)
			var auth struct {
				Username      string `json:"username"`
				Password      string `json:"password"`
				ServerAddress string `json:"serveraddress"`
			}
			if err != nil || json.Unmarshal(data, &auth) != nil || auth.Username != user || auth.Password != password || auth.ServerAddress != authority {
				t.Error("image pull did not use the expected registry credentials")
			}
		} else if header != "" {
			t.Error("sent image registry credentials to a different engine operation")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})}
	auth, err := engine.pullAuthorization(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.mutate(t.Context(), target, engineResourceState{}, "operation", true, auth); err != nil {
		t.Fatal(err)
	}
	if err := engine.sendResource(t.Context(), http.MethodPost, "/volumes/create", nil, false, auth); err != nil {
		t.Fatal(err)
	}
	if requests != 2 {
		t.Fatalf("expected both engine requests, got %d", requests)
	}
}

func TestEngineRegistryCredentialFailsClosed(t *testing.T) {
	const authority = "docker.io"
	path := filepath.Join(t.TempDir(), "credential.json")
	engine := resourceEngine{PodmanResourceProfile: PodmanResourceProfile{
		Images:              map[string]string{"app": authority + "/team/app@sha256:" + strings.Repeat("a", 64)},
		RegistryCredentials: map[string]string{authority: path},
	}}
	target := engine.target("image", "app")
	if !engine.validRegistryCredentials() || target.registry != authority {
		t.Fatal("valid explicit Docker Hub registry binding was rejected")
	}
	assertDenied := func() {
		t.Helper()
		if auth, err := engine.pullAuthorization(target); auth != "" || !errors.Is(err, errRegistryCredential) {
			t.Fatal("invalid binding should fail with a redacted error and no auth header")
		}
	}
	assertDenied()
	for _, invalid := range []registryCredential{
		{"other.example.test", "fixture", "misbound"},
		{authority, "test:invalid", "fixture"},
		{authority, "fixture", ""},
		{authority, "fixture", "newline\n"},
	} {
		writeEngineRegistryCredential(t, path, invalid)
		assertDenied()
	}
	writeEngineRegistryCredential(t, path, registryCredential{authority, "fixture", "fixture-secret"})
	auth, err := engine.pullAuthorization(target)
	data, decodeErr := base64.URLEncoding.DecodeString(auth)
	if err != nil || decodeErr != nil || !strings.Contains(string(data), `"serveraddress":"https://index.docker.io/v1/"`) {
		t.Fatal("Docker Hub did not get the canonical server address")
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	assertDenied()
	engine.Images["app"] = "team/app@sha256:" + strings.Repeat("a", 64)
	if engine.validRegistryCredentials() {
		t.Fatal("accepted credentials with no explicit image registry")
	}
	if auth, err := (resourceEngine{}).pullAuthorization(engineResourceTarget{}); auth != "" || err != nil {
		t.Fatalf("anonymous pull changed: %v", err)
	}
}

func writeEngineRegistryCredential(t *testing.T, path string, credential registryCredential) {
	t.Helper()
	data, err := json.Marshal(credential)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
