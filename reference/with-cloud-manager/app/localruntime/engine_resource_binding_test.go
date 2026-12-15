package localruntime

import (
	"errors"
	"strings"
	"testing"
)

func TestAcceptancePodmanRemovalBindingSurvivesMissingResource(t *testing.T) {
	engine := resourceEngine{runtime: "podman", PodmanResourceProfile: PodmanResourceProfile{
		Name: "site", Images: map[string]string{"application": "example.test/site@sha256:" + strings.Repeat("a", 64)},
		Networks: map[string]PodmanNetworkSpec{"private": {Name: "site-net"}}, Volumes: map[string]string{"data": "site-data"},
	}}
	for _, scenario := range []struct{ action, kind, logical string }{
		{"remove-image", "image", "application"},
		{"remove-network", "network", "private"},
		{"remove-volume", "volume", "data"},
	} {
		t.Run(scenario.action, func(t *testing.T) {
			target := engine.target(scenario.kind, scenario.logical)
			approved, err := engine.plan(scenario.action, target, strings.Repeat("b", 64))
			if err != nil || !approved.valid() {
				t.Fatalf("invalid approved plan: %v", err)
			}
			if err := engine.verifyResourceBinding(approved, target); err != nil {
				t.Fatalf("original removal binding rejected during readback: %v", err)
			}
			tampered := approved
			tampered.BaselineSHA256 = strings.Repeat("c", 64)
			if err := engine.verifyResourceBinding(tampered, target); !errors.Is(err, ErrConflict) {
				t.Fatalf("changed baseline accepted: %v", err)
			}
			changed := engine
			changed.EngineID = strings.Repeat("d", 64)
			if err := changed.verifyResourceBinding(approved, target); !errors.Is(err, ErrConflict) {
				t.Fatalf("changed engine binding accepted: %v", err)
			}
		})
	}
}
