package oci

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestOfflineImportVerifiesGraphBeforeRegistryAccess(t *testing.T) {
	for _, name := range []string{"corrupt layer", "missing manifest", "wrong platform", "byte limit", "symlink"} {
		t.Run(name, func(t *testing.T) {
			f := createLayout(t)
			var requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(server.Close)
			platform := Platform{"linux", "amd64"}
			limit := int64(4 << 20)
			switch name {
			case "corrupt layer":
				f.write(t, f.layer.path(), []byte("forged"))
			case "missing manifest":
				f.remove(t, f.arm.path())
			case "wrong platform":
				platform.Architecture = "s390x"
			case "byte limit":
				limit = f.index.Size
			case "symlink":
				f.remove(t, f.layer.path())
				f.write(t, "replacement", []byte("layer!"))
				if err := os.Symlink("../../replacement", filepath.Join(f.dir, f.layer.path())); err != nil {
					t.Fatal(err)
				}
			}
			_, err := Import(t.Context(), f.dir, []string{f.index.Digest}, platform, limit, testDestination(t, server))
			if err == nil || requests.Load() != 0 {
				t.Fatalf("layout should be rejected before network access: err=%v requests=%d", err, requests.Load())
			}
		})
	}
}

func TestOfflineImportPublishesDependenciesAndRetries(t *testing.T) {
	f := createLayout(t)
	storage := &testRegistry{objects: map[string]testObject{}, failManifest: f.index.Digest}
	server := httptest.NewTLSServer(http.HandlerFunc(storage.serve))
	t.Cleanup(server.Close)
	p := Platform{"linux", "arm64"}
	dest := testDestination(t, server)
	run := func() (ImportReport, error) {
		return Import(t.Context(), f.dir, []string{f.index.Digest, f.index.Digest}, p, 4<<20, dest)
	}
	if _, err := run(); err == nil {
		t.Fatal("expected the first index write to fail")
	}
	report, err := run()
	if err != nil {
		t.Fatal(err)
	}
	if report.UploadedBlobs != 0 || report.UploadedManifests != 1 || report.VerifiedBlobs != 3 || report.VerifiedManifests != 3 ||
		report.Platform != p || !slices.Equal(report.Images, []string{dest.Authority + "/site/offline@" + f.index.Digest}) {
		t.Fatalf("unexpected import report %+v", report)
	}
	replay, err := run()
	if err != nil || replay.UploadedBlobs != 0 || replay.UploadedManifests != 0 {
		t.Fatalf("unexpected replay %+v err=%v", replay, err)
	}
	if storage.writes.Load() != 7 {
		t.Fatalf("expected three blobs, three manifests and one retention tag, got %d writes", storage.writes.Load())
	}
}

func TestOfflineImportDoesNotFollowUploadRedirects(t *testing.T) {
	for _, status := range []int{http.StatusAccepted, http.StatusTemporaryRedirect} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			f := createLayout(t)
			var foreignRequests atomic.Int32
			foreign := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				foreignRequests.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(foreign.Close)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					w.Header().Set("Location", foreign.URL+"/v2/site/offline/blobs/uploads/escaped?sig=test-upload-token")
					w.WriteHeader(status)
					return
				}
				w.WriteHeader(http.StatusNotFound)
			}))
			t.Cleanup(server.Close)
			_, err := Import(t.Context(), f.dir, []string{f.index.Digest}, Platform{"linux", "arm64"}, 4<<20, testDestination(t, server))
			if err == nil || strings.Contains(err.Error(), "test-upload-token") || foreignRequests.Load() != 0 {
				t.Fatalf("unsafe upload location handling: %v, foreign requests %d", err, foreignRequests.Load())
			}
		})
	}
}

func TestOfflineImportCancellationKeepsRegistryUntouched(t *testing.T) {
	f := createLayout(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Import(ctx, f.dir, []string{f.index.Digest}, Platform{"linux", "arm64"}, 4<<20, Destination{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

type layoutFixture struct {
	dir      string
	index    descriptor
	layer    descriptor
	amd, arm descriptor
}

func createLayout(t *testing.T) layoutFixture {
	t.Helper()
	f := layoutFixture{dir: t.TempDir()}
	if err := os.Chmod(f.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.dir, "blobs", "sha256"), 0700); err != nil {
		t.Fatal(err)
	}
	f.layer = f.blob(t, "application/vnd.oci.image.layer.v1.tar+gzip", []byte("layer!"))
	makeManifest := func(arch string) descriptor {
		config := f.blob(t, "application/vnd.oci.image.config.v1+json", rawJSON(t, Platform{"linux", arch}))
		d := f.blob(t, imageManifest, rawJSON(t, manifest{SchemaVersion: 2, MediaType: imageManifest, Config: &config, Layers: []descriptor{f.layer}}))
		d.Platform = Platform{"linux", arch}
		return d
	}
	f.amd, f.arm = makeManifest("amd64"), makeManifest("arm64")
	f.index = f.blob(t, imageIndex, rawJSON(t, manifest{SchemaVersion: 2, MediaType: imageIndex, Manifests: []descriptor{f.amd, f.arm}}))
	f.write(t, "index.json", rawJSON(t, manifest{SchemaVersion: 2, MediaType: imageIndex, Manifests: []descriptor{f.index}}))
	f.write(t, "oci-layout", []byte(`{"imageLayoutVersion":"1.0.0"}`))
	return f
}

func rawJSON(t *testing.T, source any) []byte {
	t.Helper()
	raw, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (f layoutFixture) blob(t *testing.T, media string, data []byte) descriptor {
	t.Helper()
	d := descriptor{Digest: checksum(data), Size: int64(len(data)), MediaType: media}
	f.write(t, d.path(), data)
	return d
}

func (f layoutFixture) write(t *testing.T, file string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, file), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func (f layoutFixture) remove(t *testing.T, file string) {
	t.Helper()
	if err := os.Remove(filepath.Join(f.dir, file)); err != nil {
		t.Fatal(err)
	}
}

func testDestination(t *testing.T, server *httptest.Server) Destination {
	t.Helper()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return Destination{Authority: target.Host, Repository: "site/offline", Roots: roots, Username: "site", Password: "test-password"}
}

type testObject struct {
	content []byte
	media   string
}

type testRegistry struct {
	mu           sync.Mutex
	objects      map[string]testObject
	failManifest string
	writes       atomic.Int32
}

func (r *testRegistry) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	user, secret, ok := req.BasicAuth()
	if !ok || user != "site" || secret != "test-password" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	target := strings.TrimPrefix(req.URL.Path, "/v2/site/offline")
	switch req.Method {
	case http.MethodPost:
		w.Header().Set("Location", "/v2/site/offline/blobs/uploads/fixture?state=abc")
		w.WriteHeader(http.StatusAccepted)
	case http.MethodPut:
		r.put(w, req, target)
	default:
		obj, ok := r.objects[target]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Docker-Content-Digest", checksum(obj.content))
		w.Header().Set("Content-Length", strconv.Itoa(len(obj.content)))
		w.Header().Set("Content-Type", obj.media)
		if req.Method == http.MethodGet {
			if _, err := w.Write(obj.content); err != nil {
				panic(http.ErrAbortHandler)
			}
		}
	}
}

func (r *testRegistry) put(w http.ResponseWriter, req *http.Request, target string) {
	data, err := io.ReadAll(req.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	got := checksum(data)
	switch {
	case strings.HasPrefix(target, "/blobs/uploads/"):
		if req.URL.Query().Get("state") != "abc" || req.URL.Query().Get("digest") != got {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		target = "/blobs/" + got
	case strings.HasPrefix(target, "/manifests/"):
		if strings.TrimPrefix(target, "/manifests/") == r.failManifest {
			r.failManifest = ""
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if !r.dependenciesExist(data) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	r.objects[target] = testObject{data, req.Header.Get("Content-Type")}
	r.writes.Add(1)
	w.Header().Set("Docker-Content-Digest", got)
	w.WriteHeader(http.StatusCreated)
}

func (r *testRegistry) dependenciesExist(raw []byte) bool {
	var m manifest
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	for _, dependency := range m.Manifests {
		if _, ok := r.objects["/manifests/"+dependency.Digest]; !ok {
			return false
		}
	}
	if m.Config != nil {
		if _, ok := r.objects["/blobs/"+m.Config.Digest]; !ok {
			return false
		}
	}
	for _, layer := range m.Layers {
		if _, ok := r.objects["/blobs/"+layer.Digest]; !ok {
			return false
		}
	}
	return true
}
