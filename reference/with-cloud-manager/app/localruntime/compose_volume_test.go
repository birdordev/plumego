package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLiveComposeVolumeCleanup(t *testing.T) {
	path := os.Getenv("CMP_TEST_MANAGED_COMPOSE_PROFILE")
	target := os.Getenv("CMP_TEST_MANAGED_COMPOSE_PROJECT")
	if path == "" || target == "" {
		t.Skip("requires an isolated Compose volume fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	preview := func() (OperationPlan, error) {
		var out strings.Builder
		err := RunCompose(ctx, []string{"plan-volume", path, target, "state"}, &out)
		if err != nil {
			return OperationPlan{}, err
		}
		var plan OperationPlan
		if json.Unmarshal([]byte(out.String()), &plan) != nil || !plan.valid() {
			t.Fatalf("invalid volume cleanup plan: %s", out.String())
		}
		return plan, nil
	}
	plan, err := preview()
	if os.Getenv("CMP_TEST_COMPOSE_VOLUME_ATTACHED") == "1" {
		if !errors.Is(err, errComposePlan) {
			t.Fatalf("attached or stopped container still has its volume, plan should be denied: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	raw, err := privateFile(path, 4096)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := decodeComposeProfile(raw, target)
	if err != nil {
		t.Fatal(err)
	}
	cfg := collectorConfig{ComposeProfiles: []string{path}, Docker: &dockerSource{
		Socket: profile.Socket, EngineID: profile.EngineID, Projects: []string{target},
	}}
	op := Operation{OperationInput: OperationInput{ID: "remove-state", Plan: plan}}
	if state, wrote := removeComposeVolumeOperation(ctx, cfg, op, true, func(context.Context) error { return ErrConflict }); state != "" || wrote {
		t.Fatal("withdrawn approval permitted destructive dispatch")
	}
	alreadySafe, err := preview()
	if err != nil || alreadySafe != plan {
		t.Fatal("refused removal changed the volume")
	}
	if state, wrote := removeComposeVolumeOperation(ctx, cfg, op, true, nil); state != "absent" || !wrote {
		t.Fatalf("approved cleanup failed: %q, %t", state, wrote)
	}
	if state, wrote := removeComposeVolumeOperation(ctx, cfg, op, false, nil); state != "absent" || wrote {
		t.Fatalf("volume receipt did not reconcile without another write: %q, %t", state, wrote)
	}
}
