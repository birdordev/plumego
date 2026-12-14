package localruntime

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDockerResourcePlanBindsEngineReferenceAndBaseline(t *testing.T) {
	target := engineResourceTarget{kind: "network", name: "isolated", logical: "private", internal: true}
	plan, err := engineResourcePlan(dockerResourceKind, "docker", strings.Repeat("a", 64), "remove-network", target, strings.Repeat("b", 64))
	if err != nil || !plan.valid() {
		t.Fatalf("expected a valid resource plan: %v", err)
	}
	for _, changed := range []OperationPlan{
		{Kind: plan.Kind, Target: "other", Action: plan.Action, Resource: plan.Resource,
			ArtifactSHA256: plan.ArtifactSHA256, BaselineSHA256: plan.BaselineSHA256, Manifest: plan.Manifest, SHA256: plan.SHA256},
		{Kind: plan.Kind, Target: plan.Target, Action: plan.Action, Resource: plan.Resource,
			ArtifactSHA256: plan.ArtifactSHA256, BaselineSHA256: plan.BaselineSHA256, Manifest: strings.Replace(plan.Manifest, "isolated", "foreign", 1), SHA256: plan.SHA256},
	} {
		if changed.valid() {
			t.Fatalf("accepted a plan with a modified target or manifest: %+v", changed)
		}
	}
}

func TestCanonicalDockerDigestKeepsRegistryScope(t *testing.T) {
	suffix := "@sha256:" + strings.Repeat("a", 64)
	for input, expected := range map[string]string{
		"alpine":                      "docker.io/library/alpine",
		"team/image":                  "docker.io/team/image",
		"index.docker.io/alpine":      "docker.io/library/alpine",
		"registry.example/team/image": "registry.example/team/image",
		"127.0.0.1:5000/team/image":   "127.0.0.1:5000/team/image",
	} {
		if got := canonicalDockerDigest(input + suffix); got != expected+suffix {
			t.Errorf("%s normalized to %s", input, got)
		}
	}
}

func TestDockerResourceImageInspectDistinguishesDigestAndAliases(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	pinned := "docker.io/library/alpine" + digest
	target := engineResourceTarget{kind: "image", name: pinned}
	for _, fixture := range []struct {
		name    string
		tags    []string
		digests []string
		shared  bool
	}{
		{"same digest listed as a tag", []string{pinned}, []string{"alpine" + digest}, false},
		{"another tag", []string{"alpine:latest"}, []string{"alpine" + digest}, true},
		{"another repository digest", nil, []string{"alpine" + digest, "mirror.example/alpine" + digest}, true},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{
				"Id": "sha256:" + strings.Repeat("b", 64), "Size": 64,
				"RepoTags": fixture.tags, "RepoDigests": fixture.digests,
			})
			if err != nil {
				t.Fatal(err)
			}
			engine := resourceEngine{runtime: "docker", client: &http.Client{
				Transport: leaseTestTransport(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
				}),
			}}
			result, err := engine.readResource(t.Context(), target)
			if err != nil || result.attached != fixture.shared {
				t.Fatalf("image classification: %+v, %v", result, err)
			}
		})
	}
}
