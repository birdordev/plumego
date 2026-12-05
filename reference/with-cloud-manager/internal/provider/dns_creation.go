package provider

import (
	"context"
	"strings"
)

type DNSRecordSpec struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
	TTL   int    `json:"ttl"`
}

func (s DNSRecordSpec) Normalize() (DNSRecordSpec, bool) {
	s.Name = DNSName(s.Name, true)
	s.Type = strings.ToUpper(s.Type)
	if s.Name == "" || s.TTL < 1 || s.TTL > 604800 {
		return DNSRecordSpec{}, false
	}
	switch s.Type {
	case "CNAME":
		s.Value = dnsAliasTarget(s.Value)
		return s, s.Value != "" && s.Value != s.Name
	case "MX":
		s.Value = NormalizeDNSMailExchange(s.Value)
		return s, s.Value != ""
	case DNSCAARecordType:
		s.Value = normalizeDNSCAAValue(s.Value)
		return s, s.Value != ""
	case DNSTXTRecordType:
		return s, validDNSTXTValue(s.Value)
	case "A", "AAAA":
		s.Value = dnsValue(s.Type, s.Value, nil)
		return s, s.Value != ""
	default:
		return DNSRecordSpec{}, false
	}
}

func (s DNSRecordSpec) ValidFor(vendor string) bool {
	switch s.Type {
	case "MX":
		return DNSMailExchangeWritable(vendor, s.Value)
	case DNSCAARecordType:
		return s.Value != "" && normalizeDNSCAAValue(s.Value) == s.Value && s.DefaultLineRecord(vendor).caaValuesWritable(vendor)
	case DNSTXTRecordType:
		return (vendor == TencentCVM || vendor == AlibabaECS || vendor == HuaweiECS) && validDNSTXTValue(s.Value)
	default:
		return true
	}
}

func (s DNSRecordSpec) InZone(zone DNSZoneRef) bool {
	return zone.Valid() && ((s.Name == zone.Name && s.Type != "CNAME") || strings.HasSuffix(s.Name, "."+zone.Name))
}

func (s DNSRecordSpec) ConflictsWith(zone DNSZoneRef, vendor string, record DNSRecord) bool {
	if record.Name == s.Name && record.Type == "MX" && s.Type == "MX" {
		return s.conflictsWithMailExchange(vendor, record)
	}
	if record.Name == s.Name && record.Type == DNSTXTRecordType && s.Type == DNSTXTRecordType {
		return s.DefaultLineRecord(vendor).conflictsWithTXT(vendor, record)
	}
	if record.Name == s.Name && record.Type == DNSCAARecordType && s.Type == DNSCAARecordType {
		return s.DefaultLineRecord(vendor).conflictsWithCAA(vendor, record)
	}
	if record.Name == s.Name && (record.Type == s.Type || record.Type == "CNAME" || s.Type == "CNAME") {
		return true
	}
	return (record.Type == "NS" || record.Type == "DNAME") && record.Name != zone.Name &&
		(s.Name == record.Name || strings.HasSuffix(s.Name, "."+record.Name))
}

func (s DNSRecordSpec) Matches(record DNSRecord) bool {
	if s.Type == DNSTXTRecordType {
		return record.Name == s.Name && record.Type == s.Type && record.TTL == s.TTL &&
			record.ValueCount == 1 && record.TXTProof == dnsTXTProof([]string{s.Value})
	}
	return record.Name == s.Name && record.Type == s.Type && record.TTL == s.TTL &&
		record.ValueCount == 1 && len(record.Values) == 1 && record.Values[0] == s.Value
}

type DNSRecordCreator interface {
	PrepareDNSRecordCreation(context.Context, Scope, DNSZoneRef, DNSRecordSpec, string) (func(context.Context) (LaunchReceipt, error), error)
	ObserveDNSRecordCreation(context.Context, Scope, DNSZoneRef, DNSRecordSpec, string, string) (string, error)
}
