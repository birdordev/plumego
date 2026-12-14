package delivery

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

const maxGatewayRequestRules = 8
const GatewayBlockRuleField = "plumego_access_rule"

type GatewayRequestRule struct {
	ID           string            `json:"id"`
	PathPrefix   string            `json:"path_prefix"`
	Methods      []string          `json:"methods,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	Query        map[string]string `json:"query,omitempty"`
	BodyContains string            `json:"body_contains,omitempty"`
}

var gatewayHTTPMethod = regexp.MustCompile(`^[A-Z][A-Z0-9-]{0,15}$`)
var gatewayHeaderName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,47}$`)
var gatewayQueryName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._~-]{0,47}$`)

func validGatewayPolicyPath(path string) bool {
	if len(path) > 128 || !gatewayPolicyPath.MatchString(path) {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func gatewayPathContains(prefix, path string) bool {
	prefix, path = strings.ToLower(prefix), strings.ToLower(path)
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func validateGatewayRequestRules(rules []GatewayRequestRule) error {
	if len(rules) > maxGatewayRequestRules {
		return errGatewayAccess
	}
	ids := make(map[string]bool, len(rules))
	for _, rule := range rules {
		if !rule.valid() || ids[rule.ID] {
			return errGatewayAccess
		}
		ids[rule.ID] = true
	}
	return nil
}

func (r GatewayRequestRule) valid() bool {
	if !namePattern.MatchString(r.ID) || !validGatewayPolicyPath(r.PathPrefix) ||
		len(r.Methods) > 8 || len(r.Headers) > 4 || len(r.Query) > 4 {
		return false
	}
	if r.BodyContains != "" && (!validGatewayBodyLiteral(r.BodyContains) || !gatewayBodyMethods(r.Methods)) {
		return false
	}
	for _, method := range r.Methods {
		if !gatewayHTTPMethod.MatchString(method) {
			return false
		}
	}
	headers := make(map[string]bool, len(r.Headers))
	for name, value := range r.Headers {
		key := http.CanonicalHeaderKey(name)
		if !gatewayHeaderName.MatchString(name) || !validGatewayHeaderPredicate(key) ||
			!validGatewayLiteral(value) || headers[key] {
			return false
		}
		headers[key] = true
	}
	for name, value := range r.Query {
		if !gatewayQueryName.MatchString(name) || !validGatewayQueryPredicate(name) || !validGatewayLiteral(value) {
			return false
		}
	}
	return true
}

func validGatewayHeaderPredicate(name string) bool {
	switch name {
	case "Authorization", "Proxy-Authorization", "Cookie", "Set-Cookie", "Host",
		"Forwarded", "X-Real-Ip", "X-Api-Key", "X-Auth-Token", "X-Access-Token", "X-Csrf-Token":
		return false
	default:
		return !strings.HasPrefix(name, "X-Forwarded-")
	}
}

func validGatewayQueryPredicate(name string) bool {
	normalize := strings.NewReplacer("-", "", "_", "", ".", "", "~", "")
	switch normalize.Replace(strings.ToLower(name)) {
	case "token", "accesstoken", "refreshtoken", "idtoken", "apikey", "secret", "password", "signature", "session", "sessionid", "credential", "code":
		return false
	default:
		return true
	}
}

func validGatewayLiteral(value string) bool {
	return len(value) > 0 && len(value) <= 128 && strings.TrimSpace(value) == value &&
		!strings.ContainsAny(value, "*{}") && !strings.ContainsFunc(value, func(r rune) bool { return r < ' ' || r > '~' })
}

func (r GatewayRequestRule) blockRoute(scope string, logBlocks bool) map[string]any {
	prefix := strings.ToLower(r.PathPrefix)
	match := map[string]any{"path": []string{prefix, prefix + "/*"}}
	if len(r.Methods) != 0 {
		methods := slices.Clone(r.Methods)
		slices.Sort(methods)
		match["method"] = slices.Compact(methods)
	}
	if len(r.Headers) != 0 {
		headers := make(map[string][]string, len(r.Headers))
		for key, value := range r.Headers {
			headers[http.CanonicalHeaderKey(key)] = []string{value}
		}
		match["header"] = headers
	}
	if len(r.Query) != 0 {
		query := make(map[string][]string, len(r.Query))
		for key, value := range r.Query {
			query[key] = []string{value}
		}
		match["query"] = query
	}
	response := gatewayBlockedResponse
	if logBlocks {
		response = namedGatewayBlockedResponse(scope + "/" + r.ID)
	}
	route := map[string]any{"match": []map[string]any{match}, "handle": json.RawMessage(response)}
	if r.BodyContains != "" {
		route["handle"] = gatewayBodyHandlers(regexp.QuoteMeta(r.BodyContains), json.RawMessage(response))
	}
	return route
}

func namedGatewayBlockedResponse(rule string) string {
	return `[` + gatewayBlockLogHandler + `,{"early":true,"handler":"log_append","key":"` + GatewayBlockRuleField +
		`","value":"` + rule + `"},` + gatewayBlockedHandler + `]`
}

func gatewayGuardRespondsOnly(raw json.RawMessage) bool {
	if string(raw) == gatewayBlockedResponse || string(raw) == gatewayLoggedBlockedResponse {
		return true
	}
	var handlers []json.RawMessage
	if json.Unmarshal(raw, &handlers) != nil || len(handlers) != 3 {
		return false
	}
	var label struct {
		Value string `json:"value"`
	}
	if json.Unmarshal(handlers[1], &label) != nil {
		return false
	}
	scope, id, found := strings.Cut(label.Value, "/")
	return found && (scope == "gateway" || scope == "site") && namePattern.MatchString(id) &&
		string(raw) == namedGatewayBlockedResponse(label.Value)
}
