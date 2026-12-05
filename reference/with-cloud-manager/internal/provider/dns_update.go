package provider

import (
	"context"
	"net/netip"
	"slices"
)

type DNSRecordUpdate struct {
	Zone   DNSZoneRef
	Record DNSRecord
	Values []string
	TTL    int
}

type DNSRecordUpdater interface {
	PrepareDNSRecordUpdate(context.Context, Scope, DNSRecordUpdate) (func(context.Context) (string, error), error)
	ObserveDNSRecordUpdate(context.Context, Scope, DNSRecordUpdate) (ActionResult, error)
}

func NormalizeDNSUpdateValues(raw []string) ([]string, bool) {
	if len(raw) == 0 || len(raw) > 128 {
		return nil, false
	}
	values := make([]string, len(raw))
	for i, input := range raw {
		if mx := NormalizeDNSMailExchange(input); mx != "" {
			values[i] = mx
			continue
		}
		value, err := netip.ParseAddr(input)
		if err != nil && len(raw) == 1 {
			alias := dnsAliasTarget(input)
			if alias != "" {
				return []string{alias}, true
			}
		}
		if err != nil || value.Zone() != "" {
			return nil, false
		}
		values[i] = value.String()
	}
	slices.Sort(values)
	values = slices.Compact(values)
	return values, len(values) == len(raw)
}

func (c DNSRecordUpdate) ValidFor(vendor string) bool {
	enabled, _ := DNSRecordEnabled(vendor, c.Record.Status)
	if !enabled || !validDNSManagedRecord(c.Zone, c.Record) || c.TTL < 1 || c.TTL > 604800 {
		return false
	}
	if c.Record.Type == DNSTXTRecordType {
		values, ok := NormalizeDNSTXTValues(c.Values)
		if !ok || !slices.Equal(values, c.Values) || !c.Record.dnsTXTValuesWritable(vendor) {
			return false
		}
		target := c.Target()
		return target.dnsTXTValuesWritable(vendor) && validDNSManagedRecord(c.Zone, target) && !c.Record.MatchesData(target)
	}
	switch vendor {
	case TencentCVM, AlibabaECS:
		if len(c.Record.Values) != 1 || len(c.Values) != 1 || c.Record.Line == "" {
			return false
		}
	case HuaweiECS:
		if c.Record.Line != "" {
			return false
		}
	}
	target := c.Target()
	if c.Record.Type == DNSCAARecordType {
		return c.Record.caaValuesWritable(vendor) && target.caaValuesWritable(vendor) &&
			validDNSManagedRecord(c.Zone, target) && !c.Record.MatchesData(target)
	}
	values, ok := NormalizeDNSUpdateValues(c.Values)
	return ok && slices.Equal(values, c.Values) && validDNSManagedRecord(c.Zone, target) && !c.Record.MatchesData(target) &&
		(c.Record.Type != "MX" || validDNSMailExchanges(vendor, c.Values))
}

func (c DNSRecordUpdate) Target() DNSRecord {
	target := c.Record
	target.Values = c.Values
	target.ValueCount = len(c.Values)
	if target.Type == DNSTXTRecordType {
		target.Values = nil
		target.TXTProof = dnsTXTProof(c.Values)
	}
	target.TTL = c.TTL
	return target
}
