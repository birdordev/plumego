package redfish

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const fixtureEventIdentity = "redfish:6dfa9bd0-98bf-49a1-ad93-a98567937e16:test-site"

func TestRedfishEventDelivery(t *testing.T) {
	const system = `"OriginOfCondition":{"@odata.id":"/redfish/v1/Systems/1"}`
	const chassis = `"OriginOfCondition":{"@odata.id":"/redfish/v1/Chassis/1/Sensors/Fan"}`
	const context = `"Context":"` + fixtureEventIdentity + `"`
	const fallback = chassis + `,"MessageId":"Base.1.10.ResourceChanged","MessageArgs":["Fan"],`
	for _, tc := range []struct {
		name, body               string
		ids, duplicates, ignored int
		want                     error
	}{
		{name: "individual contexts", body: `{"@odata.type":"#Event.v1_11_0.Event","Events":[{` + context + `,"EventId":"1",` + system + `}]}`, ids: 1},
		{name: "legacy context and repeated member", body: `{` + context + `,"Events":[{"EventId":"1",` + system + `},{"EventId":"1",` + system + `},{}]}`, ids: 1, duplicates: 1, ignored: 1},
		{name: "unrelated manager event", body: `{` + context + `,"Events":[{"OriginOfCondition":{"@odata.id":"/redfish/v1/Managers/1"}}]}`, ignored: 1},
		{name: "fallback stable across timestamps", body: `{` + context + `,"Events":[{` + fallback + `"EventTimestamp":"2025-06-01T01:00:00+01:00"},{` + fallback + `"EventTimestamp":"2025-06-01T00:00:00Z"}]}`, ids: 1, duplicates: 1},
		{name: "missing context", body: `{"Events":[{"EventId":"1",` + system + `}]}`, want: ErrForeignEventDelivery},
		{name: "conflicting context", body: `{` + context + `,"Events":[{"Context":"other-site","EventId":"1",` + system + `}]}`, want: ErrForeignEventDelivery},
		{name: "wrong schema", body: `{"@odata.type":"#MetricReport.v1_0_0.MetricReport",` + context + `,"Events":[{}]}`, want: ErrInvalidEventDelivery},
		{name: "external origin", body: `{` + context + `,"Events":[{"OriginOfCondition":{"@odata.id":"https://outside.test/redfish/v1/Systems/1"}}]}`, want: ErrInvalidEventDelivery},
		{name: "fragment origin", body: `{` + context + `,"Events":[{"OriginOfCondition":{"@odata.id":"/redfish/v1/Systems/1#"}}]}`, want: ErrInvalidEventDelivery},
		{name: "missing stable identifier", body: `{` + context + `,"Events":[{` + system + `}]}`, want: ErrInvalidEventDelivery},
		{name: "empty delivery", body: `{` + context + `,"Events":[]}`, want: ErrInvalidEventDelivery},
		{name: "null record", body: `{` + context + `,"Events":[null]}`, want: ErrInvalidEventDelivery},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var delivery EventDelivery
			if err := json.Unmarshal([]byte(tc.body), &delivery); err != nil {
				t.Fatal(err)
			}
			got, err := delivery.InventoryEvents(fixtureEventIdentity)
			if !errors.Is(err, tc.want) {
				t.Fatalf("incorrect delivery result: %+v, got %v want %v", got, err, tc.want)
			}
			if tc.want != nil {
				if len(got.IDs) != 0 {
					t.Fatal("invalid delivery produced event IDs")
				}
				return
			}
			if got.Site != "test-site" || len(got.IDs) != tc.ids || got.Duplicates != tc.duplicates || got.Ignored != tc.ignored {
				t.Fatalf("unexpected event aggregation: %+v", got)
			}
			for _, id := range got.IDs {
				if !strings.HasPrefix(id, InventoryEventIDPrefix) || len(id) != len(InventoryEventIDPrefix)+64 {
					t.Fatalf("unexpected event key: %q", id)
				}
			}
		})
	}
}
