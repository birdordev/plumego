package cloudtest

import (
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestAcceptancePublicCloudDNSMX(t *testing.T) {
	for _, f := range dnsCreationFixtures() {
		f.mx = true
		t.Run(f.command+"/create", func(t *testing.T) {
			t.Parallel()
			testPublicCloudDNSCreation(t, f)
		})
	}
	for _, f := range dnsStatusFixtures() {
		f.mx = true
		t.Run(f.command+"/status", func(t *testing.T) {
			t.Parallel()
			testPublicCloudDNSStatus(t, f)
		})
	}
	for _, f := range dnsStatusFixtures() {
		f.mx = true
		t.Run(f.command+"/update", func(t *testing.T) {
			t.Parallel()
			testPublicCloudDNSUpdate(t, &dnsUpdateFixture{dnsStatusFixture: f})
		})
	}
	for _, f := range dnsStatusFixtures() {
		f.mx = true
		t.Run(f.command+"/delete", func(t *testing.T) {
			t.Parallel()
			testPublicCloudDNSDeletion(t, &dnsDeletionFixture{dnsStatusFixture: f})
		})
	}
}

func fixtureDNSValueFields(result map[string]any, typ, value string, vendor string) map[string]any {
	result["Value"] = value
	if typ == "MX" {
		priority, host, _ := strings.Cut(value, " ")
		key := "Priority"
		if vendor == provider.TencentCVM {
			key = "MX"
			host += "."
		}
		result[key], _ = strconv.Atoi(priority)
		result["Value"] = host
	}
	return result
}

func (f *dnsFixture) tencentRecordLine() string {
	if f.mx || f.txt || f.caa {
		return "0"
	}
	return "90=0"
}
