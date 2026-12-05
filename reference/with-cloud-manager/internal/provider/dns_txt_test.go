package provider

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestDNSTXTUsesExactPrivateEvidence(t *testing.T) {
	zone := DNSZoneRef{ID: "zone", Name: "example.test"}
	record := DNSRecord{ID: "txt-record", Name: "_verification.example.test", Type: DNSTXTRecordType, TTL: 600, Status: "active"}
	values := []string{"Public Proof=AbC.", "proof  with  spaces"}
	if err := record.SetValues(values, nil); err != nil {
		t.Fatal(err)
	}
	if err := NormalizeDNSRecords(zone, []DNSRecord{record}); err != nil {
		t.Fatal(err)
	}
	if record.TXTProof == "" || record.ValueCount != 2 || len(record.Values) != 0 {
		t.Fatal("internal snapshot stored TXT plaintext or missed its evidence")
	}
	observed := record
	if err := observed.SetValues([]string{values[1], values[0]}, nil); err != nil || !record.MatchesData(observed) {
		t.Fatal("equivalent record set with a different order did not match")
	}
	if err := observed.SetValues([]string{strings.ToLower(values[0]), values[1]}, nil); err != nil || record.MatchesData(observed) {
		t.Fatal("case-only drift was accepted")
	}
	public, err := json.Marshal(record.DNSRecordView())
	if err != nil || strings.Contains(string(public), "txt_proof") || strings.Contains(string(public), values[0]) ||
		!strings.Contains(string(public), `"txt_manageable":true`) {
		t.Fatalf("TXT public projection leaked evidence or lost capability: %s %v", public, err)
	}
}

func TestDNSTXTRejectsAmbiguousOrUnsupportedWrites(t *testing.T) {
	for _, value := range []string{"", " surrounded ", "foo\nbar", `"two" "chunks"`, "slash\\", "中文", strings.Repeat("a", 256)} {
		if _, ok := NormalizeDNSTXTValues([]string{value}); ok {
			t.Fatal("unsupported TXT value passed")
		}
	}
	if _, ok := NormalizeDNSTXTValues([]string{"Case", "Case"}); ok {
		t.Fatal("duplicate values passed")
	}
	if values, ok := NormalizeDNSTXTValues([]string{"case", "Case"}); !ok || !slices.Equal(values, []string{"Case", "case"}) {
		t.Fatal("normalization lost case-sensitive values")
	}
	zone := DNSZoneRef{ID: "zone", Name: "example.test"}
	spec := DNSRecordSpec{Name: zone.Name, Type: DNSTXTRecordType, Value: "v=spf1 -all", TTL: 600}
	original := spec.DefaultLineRecord(TencentCVM)
	original.ID, original.Status = "original", "enable"
	change := DNSRecordUpdate{Zone: zone, Record: original, TTL: 600, Values: []string{spec.Value}}
	if change.ValidFor(TencentCVM) {
		t.Fatal("no-op update passed")
	}
	change.Values = []string{"v=spf1 -ALL"}
	if !change.ValidFor(TencentCVM) || !spec.Matches(original) || spec.Matches(change.Target()) {
		t.Fatal("lost exact TXT value comparison")
	}
	if spec.ConflictsWith(zone, TencentCVM, change.Target()) || !spec.ConflictsWith(zone, TencentCVM, original) {
		t.Fatal("same-line TXT duplicate rule failed")
	}
	delegation := DNSRecord{Name: "sub.example.test", Type: "NS"}
	spec.Name = "_verification.sub.example.test"
	if !spec.DefaultLineRecord(TencentCVM).ConflictsWithTopology(zone, TencentCVM, []DNSRecord{delegation}) {
		t.Fatal("TXT write under delegated subdomain was accepted")
	}
	if err := original.SetValues([]string{`"large" "segmented"`}, nil); err != nil || original.TXTProof != "" || original.ValueCount != 1 ||
		(DNSRecordDeletion{Zone: zone, Record: original}).ValidFor(HuaweiECS) {
		t.Fatal("complex TXT record was not preserved as count-only")
	}
}
