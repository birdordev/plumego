package provider

import "strings"

func (s DNSRecordSpec) DefaultLineRecord(vendor string) DNSRecord {
	record := DNSRecord{Name: s.Name, Type: s.Type, TTL: s.TTL, Line: DNSDefaultRecordLine(vendor), ValueCount: 1}
	if s.Type == DNSTXTRecordType {
		record.TXTProof = dnsTXTProof([]string{s.Value})
	} else {
		record.Values = []string{s.Value}
	}
	return record
}

// NeedsTopologyCheck 标识需要同区快照才能验证的在用记录变更。
func (r DNSRecord) NeedsTopologyCheck(zone DNSZoneRef) bool {
	if zone.Name == "" || !dnsZoneContains(zone.Name, r.Name) {
		return false
	}
	switch r.Type {
	case DNSTXTRecordType:
		return r.TXTProof != ""
	case DNSCAARecordType:
		return len(r.Values) > 0
	case "CNAME":
		return len(r.Values) == 1 && r.Values[0] != ""
	case "MX":
		for _, value := range r.Values {
			_, host, _ := strings.Cut(value, " ")
			if dnsZoneContains(zone.Name, host) {
				return true
			}
		}
	}
	return false
}

// ConflictsWithTopology 将候选视为在用记录，检查同区冲突和别名依赖。
func (r DNSRecord) ConflictsWithTopology(zone DNSZoneRef, vendor string, records []DNSRecord) bool {
	if !r.NeedsTopologyCheck(zone) {
		return false
	}
	if r.Type == DNSTXTRecordType || r.Type == DNSCAARecordType {
		for _, observed := range records {
			if (r.Type == DNSTXTRecordType && r.conflictsWithTXT(vendor, observed)) ||
				(r.Type == DNSCAARecordType && r.conflictsWithCAA(vendor, observed)) ||
				((observed.Type == "NS" || observed.Type == "DNAME") && observed.Name != zone.Name &&
					dnsZoneContains(observed.Name, r.Name)) {
				return true
			}
		}
		return false
	}
	defaultLine := DNSDefaultRecordLine(vendor)
	graph := dnsAliasGraph{zone: zone.Name, defaultLine: defaultLine, nodes: make(map[string]*dnsAliasNode, len(records)+2)}
	views := map[string]struct{}{r.Line: {}}
	for _, observed := range records {
		if !graph.includes(observed, r.ID) {
			continue
		}
		if r.Type == "CNAME" && observed.Type == DNSCAARecordType && observed.Name == r.Name {
			return true
		}
		graph.add(observed)
		if r.Type == "CNAME" && r.Line == defaultLine && observed.Type == "CNAME" {
			views[observed.Line] = struct{}{}
		}
	}
	graph.add(r)
	if r.Type == "MX" {
		return graph.mailTargetsAlias(r)
	}
	return graph.createsCycle(r, views) || graph.aliasIsExchangeOrNameserver(r, records)
}

func (g *dnsAliasGraph) includes(record DNSRecord, replacedID string) bool {
	return record.Status != "disable" && (replacedID == "" || record.ID != replacedID) && dnsZoneContains(g.zone, record.Name)
}

func (g *dnsAliasGraph) mailTargetsAlias(record DNSRecord) bool {
	owner, _ := g.source(record.Name, false)
	if owner == nil {
		return false
	}
	for _, value := range record.Values {
		_, host, _ := strings.Cut(value, " ")
		alias, redirected := g.source(host, false)
		if redirected {
			return true
		}
		if alias == nil {
			continue
		}
		if len(alias.lines[g.selectAliasLine(alias, record.Line)].targets) != 0 {
			return true
		}
		if record.Line == g.defaultLine {
			for view, line := range alias.lines {
				if len(line.targets) != 0 && !owner.lines[view].mx {
					return true
				}
			}
		}
	}
	return false
}

func (g *dnsAliasGraph) aliasIsExchangeOrNameserver(proposed DNSRecord, records []DNSRecord) bool {
	alias := g.nodes[proposed.Name]
	for _, record := range records {
		if (record.Type != "MX" && record.Type != "NS") || !g.includes(record, proposed.ID) {
			continue
		}
		owner, _ := g.source(record.Name, record.Type == "NS")
		if owner == nil {
			continue
		}
		view := record.Line
		if view == g.defaultLine {
			specific := owner.lines[proposed.Line]
			if proposed.Line != g.defaultLine && ((record.Type == "MX" && specific.mx) || (record.Type == "NS" && specific.ns)) {
				continue
			}
			view = proposed.Line
		}
		if g.selectAliasLine(alias, view) != proposed.Line {
			continue
		}
		for _, value := range record.Values {
			host := value
			if record.Type == "MX" {
				_, host, _ = strings.Cut(value, " ")
			}
			if source, _ := g.source(host, false); source == alias {
				return true
			}
		}
	}
	return false
}
