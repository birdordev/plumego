package localruntime

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestComposeCatalogVolumeDependenciesBindEngineCreationTime(t *testing.T) {
	for _, runtime := range []string{"docker", "podman"} {
		t.Run(runtime, func(t *testing.T) {
			name := "site_state"
			path := "/volumes/" + name
			if runtime == "podman" {
				path = "/v4.0.0/libpod" + path + "/json"
			}
			creation := "2026-12-15T00:00:00.001Z"
			client := &http.Client{Transport: leaseTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Path != path {
					return nil, errors.New("unexpected engine request: " + req.URL.Path)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(volumeFixtureJSON(creation)))}, nil
			})}
			volumes := map[string]composeCatalogVolume{"state": {Name: name, External: true}}
			before, err := readComposeCatalogDependencies(t.Context(), client, runtime, "rollback", "site", nil, volumes)
			if err != nil {
				t.Fatal(err)
			}
			var observed volumeObservation
			if err := json.Unmarshal([]byte(volumeFixtureJSON(creation)), &observed); err != nil {
				t.Fatal(err)
			}
			legacyPayload, err := json.Marshal(observed)
			if err != nil {
				t.Fatal(err)
			}
			if runtime == "docker" && before.fingerprint(nil) != digest([]byte("volume\x00state\x00"+digest(legacyPayload))) {
				t.Fatal("previously issued Docker plans no longer match the same volume")
			}
			creation = "2026-12-15T00:00:00.002Z"
			after, err := readComposeCatalogDependencies(t.Context(), client, runtime, "rollback", "site", nil, volumes)
			if err != nil {
				t.Fatal(err)
			}
			if after.same(before) || after.fingerprint(nil) == before.fingerprint(nil) {
				t.Fatal("a same-second replacement did not invalidate the dependency baseline")
			}
		})
	}
}
