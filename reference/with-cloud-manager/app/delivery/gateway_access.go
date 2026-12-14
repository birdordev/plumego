package delivery

import (
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type GatewayAccessPolicy struct {
	AllowCIDRs       []string             `json:"allow_cidrs,omitempty"`
	DenyCIDRs        []string             `json:"deny_cidrs,omitempty"`
	DenyPathPrefixes []string             `json:"deny_path_prefixes,omitempty"`
	DenyRequests     []GatewayRequestRule `json:"deny_requests,omitempty"`
	LogBlocks        bool                 `json:"log_blocks,omitempty"`
}

var gatewayPolicyPath = regexp.MustCompile(`^(/[a-zA-Z0-9_.~-]+)+$`)
var errGatewayAccess = errors.New("invalid gateway access policy")

func (p *GatewayAccessPolicy) validate(tlsIngress bool) error {
	if p == nil {
		return nil
	}
	if len(p.AllowCIDRs) > 16 || len(p.DenyCIDRs) > 16 || len(p.DenyPathPrefixes) > 16 ||
		tlsIngress && len(p.AllowCIDRs)+len(p.DenyCIDRs) != 0 {
		return errGatewayAccess
	}
	for _, ranges := range [][]string{p.AllowCIDRs, p.DenyCIDRs} {
		for _, raw := range ranges {
			prefix, err := netip.ParsePrefix(raw)
			if err != nil || prefix.Addr().Is4In6() || prefix.Masked().String() != raw {
				return errGatewayAccess
			}
		}
	}
	for _, path := range p.DenyPathPrefixes {
		if !validGatewayPolicyPath(path) {
			return errGatewayAccess
		}
	}
	return validateGatewayRequestRules(p.DenyRequests)
}

func gatewayProxyHandler(port int) map[string]any {
	return map[string]any{"handler": "reverse_proxy", "upstreams": []map[string]string{{"dial": "127.0.0.1:" + strconv.Itoa(port)}}}
}

func gatewaySiteHandlers(site gatewaySite, global, local *GatewayAccessPolicy) ([]map[string]any, error) {
	var rules []map[string]any
	for _, scope := range []struct {
		name   string
		policy *GatewayAccessPolicy
	}{{"gateway", global}, {"site", local}} {
		policy := scope.policy
		if policy == nil {
			continue
		}
		if !policy.permitsHealthProbe(site.healthPath()) {
			return nil, errors.New("gateway access policy blocks the site health probe")
		}
		rules = append(rules, policy.blockRoutes(scope.name)...)
	}
	handlers := make([]map[string]any, 0, 2)
	if len(rules) != 0 {
		handlers = append(handlers, map[string]any{"handler": "subroute", "routes": rules})
	}
	return append(handlers, gatewayProxyHandler(site.port())), nil
}

func (p GatewayAccessPolicy) permitsHealthProbe(path string) bool {
	loopback := netip.AddrFrom4([4]byte{127, 0, 0, 1})
	contains := func(ranges []string) bool {
		return slices.ContainsFunc(ranges, func(value string) bool {
			prefix, err := netip.ParsePrefix(value)
			return err == nil && prefix.Contains(loopback)
		})
	}
	if contains(p.DenyCIDRs) || len(p.AllowCIDRs) != 0 && !contains(p.AllowCIDRs) {
		return false
	}
	path = strings.ToLower(path)
	return !slices.ContainsFunc(p.DenyPathPrefixes, func(prefix string) bool { return gatewayPathContains(prefix, path) }) &&
		!slices.ContainsFunc(p.DenyRequests, func(rule GatewayRequestRule) bool {
			return gatewayPathContains(rule.PathPrefix, path) && (len(rule.Methods) == 0 || slices.Contains(rule.Methods, "GET"))
		})
}

const GatewayBlockLogField = "plumego_access_decision"
const GatewayBlockLogValue = "blocked"

const gatewayBlockLogHandler = `{"early":true,"handler":"log_append","key":"` + GatewayBlockLogField + `","value":"` + GatewayBlockLogValue + `"}`
const gatewayBlockedHandler = `{"handler":"static_response","status_code":"403"}`
const gatewayBlockedResponse = `[{"handler":"static_response","status_code":"403"}]`
const gatewayLoggedBlockedResponse = `[` + gatewayBlockLogHandler + `,` + gatewayBlockedHandler + `]`

func (p GatewayAccessPolicy) blockRoute(match map[string]any) map[string]any {
	body := gatewayBlockedResponse
	if p.LogBlocks {
		body = gatewayLoggedBlockedResponse
	}
	return map[string]any{"match": []map[string]any{match}, "handle": json.RawMessage(body)}
}

func (p GatewayAccessPolicy) blockRoutes(scope string) []map[string]any {
	var routes []map[string]any
	ipMatch := func(ranges []string) map[string]any {
		ranges = slices.Clone(ranges)
		slices.Sort(ranges)
		return map[string]any{"remote_ip": map[string][]string{"ranges": slices.Compact(ranges)}}
	}
	if len(p.DenyCIDRs) != 0 {
		routes = append(routes, p.blockRoute(ipMatch(p.DenyCIDRs)))
	}
	if len(p.DenyPathPrefixes) != 0 {
		paths := make([]string, 0, len(p.DenyPathPrefixes)*2)
		for _, prefix := range p.DenyPathPrefixes {
			prefix = strings.ToLower(prefix)
			paths = append(paths, prefix, prefix+"/*")
		}
		slices.Sort(paths)
		routes = append(routes, p.blockRoute(map[string]any{"path": slices.Compact(paths)}))
	}
	if len(p.AllowCIDRs) != 0 {
		routes = append(routes, p.blockRoute(map[string]any{"not": []map[string]any{ipMatch(p.AllowCIDRs)}}))
	}
	for _, rule := range p.DenyRequests {
		routes = append(routes, rule.blockRoute(scope, p.LogBlocks))
	}
	return routes
}

func gatewayGuardHasNoOrigin(handle map[string]any) bool {
	if handle["handler"] != "subroute" || len(handle) != 2 {
		return false
	}
	raw, err := json.Marshal(handle["routes"])
	if err != nil {
		return false
	}
	var routes []struct {
		Match  []map[string]json.RawMessage `json:"match"`
		Handle json.RawMessage              `json:"handle"`
	}
	if decodeSiteJSON(raw, &routes) != nil || len(routes) == 0 || len(routes) > 2*(3+maxGatewayRequestRules) {
		return false
	}
	for _, route := range routes {
		if len(route.Match) != 1 {
			return false
		}
		match := route.Match[0]
		if !gatewayGuardRespondsOnly(route.Handle) {
			var methods []string
			if match["path"] == nil || json.Unmarshal(match["method"], &methods) != nil ||
				!gatewayBodyMethods(methods) || !gatewayBodyGuardRespondsOnly(route.Handle) {
				return false
			}
		}
		if match["path"] != nil {
			delete(match, "path")
			delete(match, "method")
			delete(match, "header")
			delete(match, "query")
			if len(match) == 0 {
				continue
			}
			return false
		}
		if len(match) != 1 || (match["remote_ip"] == nil && match["not"] == nil) {
			return false
		}
	}
	return true
}
