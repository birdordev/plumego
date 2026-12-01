package provider

import (
	"slices"
	"strings"
)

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

func dnsZoneContains(zoneName, name string) bool {
	return name == zoneName || strings.HasSuffix(name, "."+zoneName)
}

type dnsAliasLine struct {
	targets []string
	mx, ns  bool
}

type dnsAliasNode struct {
	lines      map[string]dnsAliasLine
	delegation bool
	dname      bool
}

type dnsAliasGraph struct {
	zone        string
	defaultLine string
	nodes       map[string]*dnsAliasNode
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
		node.lines = make(map[string]dnsAliasLine)
	}
	line := node.lines[record.Line]
	switch record.Type {
	case "CNAME":
		line.targets = append(line.targets, record.Values...)
	case "MX":
		line.mx = true
	case "NS":
		line.ns = true
	}
	node.lines[record.Line] = line
}

// source 查找地址查询实际使用的节点，并标识本区 DNAME 产生的重定向。
func (g *dnsAliasGraph) source(name string, allowDelegationOwner bool) (*dnsAliasNode, bool) {
	if !dnsZoneContains(g.zone, name) {
		return nil, false
	}
	var source *dnsAliasNode
	found := false
	for path := name; ; {
		if node := g.nodes[path]; node != nil {
			if node.delegation && (path != name || !allowDelegationOwner) {
				return nil, false
			}
			if node.dname && path != name {
				return nil, true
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
	return source, false
}

func (g *dnsAliasGraph) selectAliasLine(node *dnsAliasNode, line string) string {
	if _, exists := node.lines[line]; exists {
		return line
	}
	return g.defaultLine
}

func (g *dnsAliasGraph) targets(name, line string) []string {
	node, _ := g.source(name, false)
	if node == nil {
		return nil
	}
	return node.lines[g.selectAliasLine(node, line)].targets
}

func (g *dnsAliasGraph) createsCycle(proposed DNSRecord, views map[string]struct{}) bool {
	target := proposed.Values[0]
	if !dnsZoneContains(g.zone, target) {
		return false
	}
	for line := range views {
		if slices.Contains(g.targets(proposed.Name, line), target) && g.hasCycle(target, line) {
			return true
		}
	}
	return false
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
