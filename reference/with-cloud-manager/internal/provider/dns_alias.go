package provider

import (
	"slices"
	"strings"
)

type DNSAliasChange struct {
	RecordID string
	Owner    string
	Line     string
	Target   string
}

func DNSDefaultRecordLine(vendor string) string {
	switch vendor {
	case TencentCVM:
		return "0"
	case AlibabaECS:
		return "default"
	default:
		return ""
	}
}

func (s DNSRecordSpec) AliasChange(vendor, recordID string) DNSAliasChange {
	if s.Type != "CNAME" {
		return DNSAliasChange{}
	}
	return DNSAliasChange{RecordID: recordID, Owner: s.Name, Line: DNSDefaultRecordLine(vendor), Target: s.Value}
}

func (r DNSRecord) AliasChange() DNSAliasChange {
	if r.Type != "CNAME" || len(r.Values) != 1 {
		return DNSAliasChange{}
	}
	return DNSAliasChange{RecordID: r.ID, Owner: r.Name, Line: r.Line, Target: r.Values[0]}
}

func (a DNSAliasChange) TargetsZone(zone DNSZoneRef) bool {
	return zone.Name != "" && a.Target != "" && dnsZoneContains(zone.Name, a.Target)
}

func dnsZoneContains(zoneName, name string) bool {
	return name == zoneName || strings.HasSuffix(name, "."+zoneName)
}

type dnsAliasNode struct {
	lines      map[string][]string
	delegation bool
	dname      bool
}

type dnsAliasGraph struct {
	zone        string
	defaultLine string
	nodes       map[string]*dnsAliasNode
}

func (a DNSAliasChange) HasLoop(zone DNSZoneRef, vendor string, records []DNSRecord) bool {
	if !a.TargetsZone(zone) || !dnsZoneContains(zone.Name, a.Owner) {
		return false
	}
	defaultLine := DNSDefaultRecordLine(vendor)
	graph := dnsAliasGraph{zone: zone.Name, defaultLine: defaultLine, nodes: make(map[string]*dnsAliasNode, len(records)+2)}
	lines := map[string]struct{}{a.Line: {}}
	for _, r := range records {
		if (a.RecordID != "" && r.ID == a.RecordID) || r.Status == "disable" || !dnsZoneContains(zone.Name, r.Name) {
			continue
		}
		if a.Line == defaultLine && r.Type == "CNAME" {
			lines[r.Line] = struct{}{}
		}
		graph.add(r)
	}
	graph.add(DNSRecord{Name: a.Owner, Type: "CNAME", Line: a.Line, Values: []string{a.Target}})
	for line := range lines {
		if !slices.Contains(graph.targets(a.Owner, line), a.Target) {
			continue
		}
		if graph.hasCycle(a.Target, line) {
			return true
		}
	}
	return false
}

func (g *dnsAliasGraph) add(record DNSRecord) {
	node, exists := g.nodes[record.Name]
	if !exists {
		node = &dnsAliasNode{}
		g.nodes[record.Name] = node
		for name := record.Name; name != g.zone; {
			_, name, _ = strings.Cut(name, ".")
			if _, exists := g.nodes[name]; exists {
				break
			}
			g.nodes[name] = &dnsAliasNode{}
		}
	}
	node.delegation = node.delegation || (record.Type == "NS" && record.Name != g.zone)
	node.dname = node.dname || record.Type == "DNAME"
	if node.lines == nil {
		node.lines = make(map[string][]string)
	}
	if record.Type == "CNAME" {
		node.lines[record.Line] = append(node.lines[record.Line], record.Values...)
	} else if _, exists := node.lines[record.Line]; !exists {
		node.lines[record.Line] = nil
	}
}

func (g *dnsAliasGraph) targets(name, line string) []string {
	if !dnsZoneContains(g.zone, name) {
		return nil
	}
	var source *dnsAliasNode
	found := false
	for path := name; ; {
		if node := g.nodes[path]; node != nil {
			if node.delegation || (path != name && node.dname) {
				return nil
			}
			if !found {
				source = node
				if path != name {
					source = g.nodes["*."+path]
				}
				found = true
			}
		}
		if path == g.zone {
			break
		}
		_, path, _ = strings.Cut(path, ".")
	}
	if source == nil {
		return nil
	}
	if targets, exists := source.lines[line]; exists {
		return targets
	}
	return source.lines[g.defaultLine]
}

func (g *dnsAliasGraph) hasCycle(start, line string) bool {
	const (
		visiting = 1
		visited  = 2
	)
	marks := make(map[string]uint8)
	var visit func(string) bool
	visit = func(name string) bool {
		switch marks[name] {
		case visiting:
			return true
		case visited:
			return false
		}
		marks[name] = visiting
		for _, target := range g.targets(name, line) {
			if visit(target) {
				return true
			}
		}
		marks[name] = visited
		return false
	}
	return visit(start)
}
