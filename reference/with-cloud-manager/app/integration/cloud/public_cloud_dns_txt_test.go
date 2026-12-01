package cloudtest

import (
	"slices"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestAcceptancePublicCloudDNSTXT(t *testing.T) {
	for _, f := range dnsCreationFixtures() {
		f.txt = true
		t.Run(f.command+"/create", func(t *testing.T) {
			t.Parallel()
			testPublicCloudDNSCreation(t, f)
		})
	}
	for _, scenario := range []struct {
		name string
		run  func(*testing.T, *dnsStatusFixture)
	}{
		{"status", testPublicCloudDNSStatus},
		{"update", func(t *testing.T, f *dnsStatusFixture) {
			testPublicCloudDNSUpdate(t, &dnsUpdateFixture{dnsStatusFixture: f})
		}},
		{"delete", func(t *testing.T, f *dnsStatusFixture) {
			testPublicCloudDNSDeletion(t, &dnsDeletionFixture{dnsStatusFixture: f})
		}},
	} {
		for _, f := range dnsStatusFixtures() {
			f.txt = true
			t.Run(f.command+"/"+scenario.name, func(t *testing.T) {
				t.Parallel()
				scenario.run(t, f)
			})
		}
	}
}

func fixtureHuaweiDNSValues(kind string, values []string) []string {
	if kind != provider.DNSTXTRecordType {
		return values
	}
	quoted := slices.Clone(values)
	for i, value := range values {
		quoted[i] = `"` + value + `"`
	}
	return quoted
}

func (f *dnsFixture) projectedValuesMatch(record provider.DNSRecord, values []string) bool {
	if f.txt {
		return record.TXTManageable && record.TXTProof == "" && record.ValueCount == len(values) && len(record.Values) == 0
	}
	return slices.Equal(record.Values, values)
}
