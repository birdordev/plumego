package delivery

import (
	"encoding/json"
	"regexp"
	"strings"
)

const gatewayBodyLimit = 16 << 10
const gatewayBodyPlaceholder = "{http.request.body}"

var gatewayBodyEscaped = regexp.MustCompile(`\\(.)`)

func gatewayBodyMethods(methods []string) bool {
	if len(methods) == 0 || len(methods) > 8 {
		return false
	}
	for _, method := range methods {
		switch method {
		case "POST", "PUT", "PATCH", "DELETE":
		default:
			return false
		}
	}
	return true
}

func validGatewayBodyLiteral(value string) bool {
	return len(value) > 0 && len(value) <= 128 && strings.TrimSpace(value) == value &&
		!strings.ContainsFunc(value, func(r rune) bool { return r < ' ' || r > '~' })
}

// 先完成路由条件匹配并设置读取上限，再检查正文。
// Caddy 不保证同一组匹配器的执行顺序。
func gatewayBodyHandlers(pattern string, response json.RawMessage) []map[string]any {
	return []map[string]any{{"handler": "subroute", "routes": []map[string]any{
		{"match": []map[string]any{{"header": map[string][]string{"Content-Encoding": {}}}},
			"handle": []map[string]any{{"handler": "static_response", "status_code": "415"}}},
		{"handle": []map[string]any{{"handler": "request_body", "max_size": gatewayBodyLimit}}},
		{"match": []map[string]any{{"vars_regexp": map[string]any{gatewayBodyPlaceholder: map[string]string{"pattern": pattern}}}},
			"handle": response},
	}}}
}

func gatewayBodyGuardRespondsOnly(raw json.RawMessage) bool {
	var handlers []struct {
		Routes []struct {
			Match []struct {
				VarsRegexp map[string]struct {
					Pattern string `json:"pattern"`
				} `json:"vars_regexp"`
			} `json:"match"`
			Handle json.RawMessage `json:"handle"`
		} `json:"routes"`
	}
	if json.Unmarshal(raw, &handlers) != nil || len(handlers) != 1 || len(handlers[0].Routes) != 3 {
		return false
	}
	match := handlers[0].Routes[2]
	if len(match.Match) != 1 || !gatewayGuardRespondsOnly(match.Handle) {
		return false
	}
	pattern := match.Match[0].VarsRegexp[gatewayBodyPlaceholder].Pattern
	// 验证待退役的路由时，只接受 QuoteMeta 生成的模式。
	literal := gatewayBodyEscaped.ReplaceAllString(pattern, "$1")
	if !validGatewayBodyLiteral(literal) || regexp.QuoteMeta(literal) != pattern {
		return false
	}
	expected, err := json.Marshal(gatewayBodyHandlers(pattern, match.Handle))
	return err == nil && string(expected) == string(raw)
}
