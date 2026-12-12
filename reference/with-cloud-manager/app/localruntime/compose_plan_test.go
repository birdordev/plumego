package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestComposePlanBindsResolvedConfig(t *testing.T) {
	t.Parallel()
	const configuration = `{"name":"test","services":{"web":{"environment":{"VALUE":"fixture-secret"}},"db":{}}}`
	profile := ComposeProfile{Project: "test", EngineID: "engine-a"}
	for _, action := range []string{"start", "stop", "rollback"} {
		t.Run(action, func(t *testing.T) {
			var calls []string
			check := func(context.Context) error {
				calls = append(calls, "engine")
				return nil
			}
			run := func(_ context.Context, args ...string) ([]byte, error) {
				calls = append(calls, strings.Join(args, " "))
				return []byte(configuration), nil
			}
			plan, err := planCompose(t.Context(), profile, action, check, run)
			if err != nil || !slices.Equal(plan.Services, []string{"db", "web"}) ||
				plan.ConfigSHA256 != digest([]byte(configuration)) || plan.PlanSHA256 == "" {
				t.Fatalf("invalid plan: %+v, %v", plan, err)
			}
			dryRun := "--dry-run stop --timeout 25"
			switch action {
			case "start":
				dryRun = "--dry-run up --detach --no-build --pull never --no-recreate"
			case "rollback":
				dryRun = "--dry-run up --detach --no-build --pull never --force-recreate"
			}
			if !slices.Equal(calls, []string{"engine", "config --format json", dryRun, "engine", "config --format json"}) {
				t.Fatalf("unexpected commands: %v", calls)
			}
			body, err := json.Marshal(plan)
			if err != nil || strings.Contains(string(body), "fixture-secret") || strings.Contains(string(body), profile.EngineID) {
				t.Fatal("plan exposes local configuration")
			}
		})
	}
}

func TestComposePlanRejectsDrift(t *testing.T) {
	t.Parallel()
	profile := ComposeProfile{Project: "test", EngineID: "engine-a"}
	for _, name := range []string{"initial_engine", "final_engine", "config", "dry_run", "project"} {
		t.Run(name, func(t *testing.T) {
			var checks, reads int
			check := func(context.Context) error {
				checks++
				if (name == "initial_engine" && checks == 1) || (name == "final_engine" && checks == 2) {
					return errComposePlan
				}
				return nil
			}
			run := func(_ context.Context, args ...string) ([]byte, error) {
				if args[0] == "--dry-run" {
					if name == "dry_run" {
						return nil, errComposePlan
					}
					return nil, nil
				}
				reads++
				switch {
				case name == "config" && reads == 2:
					return []byte(`{"name":"test","services":{"new":{}}}`), nil
				case name == "project":
					return []byte(`{"name":"foreign","services":{"web":{}}}`), nil
				default:
					return []byte(`{"name":"test","services":{"web":{}}}`), nil
				}
			}
			plan, err := planCompose(t.Context(), profile, "start", check, run)
			if !errors.Is(err, errComposePlan) || plan.PlanSHA256 != "" {
				t.Fatalf("invalid plan accepted: %+v, %v", plan, err)
			}
			if name == "initial_engine" && reads != 0 {
				t.Fatal("configuration was read with incorrect engine identity")
			}
		})
	}
}
