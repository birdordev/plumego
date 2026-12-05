package provider

import (
	"context"
	"slices"
)

type DNSRecordStatusChange struct {
	Zone    DNSZoneRef
	Record  DNSRecord
	Enabled bool
}

type DNSRecordStatusOperator interface {
	PrepareDNSRecordStatus(context.Context, Scope, DNSRecordStatusChange) (func(context.Context) (string, error), error)
	ObserveDNSRecordStatus(context.Context, Scope, DNSRecordStatusChange) (ActionResult, error)
}

func ValidDNSRecordID(id string) bool { return dnsID.MatchString(id) }

func DNSRecordEnabled(vendor, status string) (bool, bool) {
	switch vendor {
	case TencentCVM, AlibabaECS:
		return status == "enable", status == "enable" || status == "disable"
	case HuaweiECS:
		return status == "active", status == "active" || status == "disable"
	default:
		return false, false
	}
}

func (c DNSRecordStatusChange) ValidFor(vendor string) bool {
	enabled, stable := DNSRecordEnabled(vendor, c.Record.Status)
	return stable && enabled != c.Enabled && validDNSManagedRecord(c.Zone, c.Record) &&
		(c.Record.Type != DNSTXTRecordType || c.Record.dnsTXTValuesWritable(vendor)) &&
		(c.Record.Type != DNSCAARecordType || c.Record.caaValuesWritable(vendor)) &&
		(!c.Enabled || c.Record.Type != "MX" || validDNSMailExchanges(vendor, c.Record.Values))
}

func validDNSManagedRecord(zone DNSZoneRef, record DNSRecord) bool {
	switch record.Type {
	case DNSTXTRecordType:
		return validDNSTXTProof(record.TXTProof) && NormalizeDNSRecords(zone, []DNSRecord{record}) == nil
	case "A", "AAAA", "MX", DNSCAARecordType:
	case "CNAME":
		if len(record.Values) != 1 || record.Name == zone.Name || record.Values[0] == record.Name ||
			dnsAliasTarget(record.Values[0]) != record.Values[0] {
			return false
		}
	default:
		return false
	}
	return len(record.Values) > 0 && record.ValueCount == len(record.Values) && NormalizeDNSRecords(zone, []DNSRecord{record}) == nil
}

// MatchesData compares record data independently of its lifecycle status.
func (r DNSRecord) MatchesData(record DNSRecord) bool {
	return record.ID == r.ID && record.Name == r.Name && record.Type == r.Type &&
		record.Line == r.Line && record.TTL == r.TTL && record.ValueCount == r.ValueCount && record.TXTProof == r.TXTProof &&
		slices.Equal(record.Values, r.Values)
}

func (c DNSRecordStatusChange) DesiredStatus(vendor string) string {
	switch {
	case !c.Enabled:
		return "disable"
	case vendor == HuaweiECS:
		return "active"
	default:
		return "enable"
	}
}
