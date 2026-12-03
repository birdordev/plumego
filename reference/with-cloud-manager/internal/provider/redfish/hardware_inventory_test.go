package redfish

import (
	"encoding/json"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestSystemHardwareSummary(t *testing.T) {
	for _, tc := range []struct {
		name, body, model, health  string
		wantNil, wantZero, invalid bool
	}{
		{name: "legacy response", body: `{}`, wantNil: true},
		{name: "null optional values", body: `{"Manufacturer":null,"Model":null,"ProcessorSummary":null,"MemorySummary":null,"Status":{"HealthRollup":null}}`, wantNil: true},
		{name: "local health", body: `{"Status":{"Health":"Critical"}}`, health: "critical"},
		{name: "unknown rollup", body: `{"Model":" Rack ","Status":{"HealthRollup":"Other","Health":"OK"}}`, model: "Rack"},
		{name: "reported zero", body: `{"ProcessorSummary":{"Count":0}}`, wantZero: true},
		{name: "invalid summary type", body: `{"MemorySummary":[]}`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var machine system
			if err := json.Unmarshal([]byte(tc.body), &machine); err != nil {
				t.Fatal(err)
			}
			got, err := machine.hardwareSummary()
			if tc.invalid {
				if got != nil || !provider.IsFailure(err, provider.InvalidResponse) {
					t.Fatalf("malformed inventory summary was accepted: %+v %v", got, err)
				}
				return
			}
			if err != nil || (got == nil) != tc.wantNil {
				t.Fatalf("unexpected summary: %+v %v", got, err)
			}
			if got == nil {
				return
			}
			if !got.Valid() || got.Model != tc.model || got.Health != tc.health ||
				(tc.wantZero && (got.ProcessorCount == nil || *got.ProcessorCount != 0)) {
				t.Fatalf("wrong hardware values: %+v", got)
			}
		})
	}
}
