package delivery

import (
	"bytes"
	"encoding/json"
	"strings"
)

func (p GatewayProfile) validLifecycle() bool {
	if p.Retirement != nil && (p.Lifecycle != "retire" || !p.Retirement.valid()) {
		return false
	}
	switch p.Lifecycle {
	case "", "adopt":
		return len(p.RetireDomains) == 0 && (p.Lifecycle == "" || len(p.Sites) > 0)
	case "retire":
		if len(p.RetireDomains) == 0 || len(p.RetireDomains) > 24 {
			return false
		}
		seen := make(map[string]bool, len(p.RetireDomains))
		for _, domain := range p.RetireDomains {
			if !validDomain(domain) || seen[domain] {
				return false
			}
			seen[domain] = true
		}
		return true
	default:
		return false
	}
}

func (g *Gateway) allowsLifecycle(current []byte) bool {
	if g.profile.Lifecycle == "" {
		return true
	}
	var before, after []gatewayRoute
	if json.Unmarshal(current, &before) != nil || json.Unmarshal(g.routes, &after) != nil {
		return false
	}
	wanted := make(map[string]gatewayRoute, len(after))
	for _, route := range after {
		host := route.host()
		if host == "" {
			return false
		}
		wanted[host] = route
	}
	retire := make(map[string]bool, len(g.profile.RetireDomains))
	for _, host := range g.profile.RetireDomains {
		retire[host] = true
	}
	adopted := false
	for _, route := range before {
		host := route.host()
		if host == "" {
			return false
		}
		if retire[host] {
			if _, kept := wanted[host]; kept {
				return false
			}
			if g.profile.Retirement != nil && !g.retirementRouteMatches(route) {
				return false
			}
			delete(retire, host)
			continue
		}
		expected, exists := wanted[host]
		if !exists {
			return false
		}
		if g.profile.Lifecycle == "adopt" && !strings.HasPrefix(route.ID, g.routePrefix()) {
			adopted = true
			route.ID = expected.ID
		}
		beforeJSON, beforeErr := json.Marshal(route)
		afterJSON, afterErr := json.Marshal(expected)
		if beforeErr != nil || afterErr != nil || !bytes.Equal(beforeJSON, afterJSON) {
			return false
		}
		delete(wanted, host)
	}
	return len(wanted) == 0 && len(retire) == 0 && (g.profile.Lifecycle != "adopt" || adopted)
}

func (r gatewayRoute) host() string {
	if len(r.Match) != 1 || len(r.Match[0]) != 1 || len(r.Match[0]["host"]) != 1 {
		return ""
	}
	return r.Match[0]["host"][0]
}
