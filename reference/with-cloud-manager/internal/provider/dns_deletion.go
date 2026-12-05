package provider

import "context"

// DNSRecordDeletion binds a deletion to the observed disabled record.
type DNSRecordDeletion struct {
	Zone   DNSZoneRef
	Record DNSRecord
}

func (d DNSRecordDeletion) ValidFor(vendor string) bool {
	return d.Record.Status == "disable" && validDNSManagedRecord(d.Zone, d.Record) &&
		(d.Record.Type != DNSCAARecordType || d.Record.caaValuesWritable(vendor))
}

type DNSRecordDeleter interface {
	PrepareDNSRecordDeletion(context.Context, Scope, DNSRecordDeletion) (func(context.Context) (string, error), error)
	ObserveDNSRecordDeletion(context.Context, Scope, DNSRecordDeletion) (ActionResult, error)
}
