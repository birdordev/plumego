package provider

import (
	"slices"
	"strings"
)

type TencentCLBTLSSettings struct {
	Protocols string `json:"protocols,omitempty"`
	Ciphers   string `json:"ciphers,omitempty"`
}

func ValidTencentCLBTLSConfigID(id string) bool {
	return strings.HasPrefix(id, "pz-") && len(id) > 3 && len(id) <= 128 && loadBalancerCharacters(id, "-_")
}

// Canonical 校验并规范化受审批的 TLS 指令值。
func (settings TencentCLBTLSSettings) Canonical() (TencentCLBTLSSettings, bool) {
	if len(settings.Protocols) > 128 || len(settings.Ciphers) > 1024 || (settings.Protocols == "" && settings.Ciphers == "") {
		return TencentCLBTLSSettings{}, false
	}
	if settings.Protocols != "" {
		tokens := strings.Fields(settings.Protocols)
		if len(tokens) == 0 || len(tokens) > 4 {
			return TencentCLBTLSSettings{}, false
		}
		slices.Sort(tokens)
		for i, token := range tokens {
			switch token {
			case "TLSv1", "TLSv1.1", "TLSv1.2", "TLSv1.3":
			default:
				return TencentCLBTLSSettings{}, false
			}
			if i > 0 && tokens[i-1] == token {
				return TencentCLBTLSSettings{}, false
			}
		}
		settings.Protocols = strings.Join(tokens, " ")
	}
	if settings.Ciphers != "" {
		for term := range strings.SplitSeq(settings.Ciphers, ":") {
			if term == "" || !loadBalancerCharacters(term, "!+-_") || !strings.ContainsFunc(term, func(r rune) bool {
				return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
			}) {
				return TencentCLBTLSSettings{}, false
			}
		}
	}
	return settings, true
}

// ParseTencentCLBTLS 只接收协议与密码套件声明，禁止模板连带改变其他行为。
func ParseTencentCLBTLS(content string) (TencentCLBTLSSettings, bool) {
	var settings TencentCLBTLSSettings
	if len(content) > 4096 || strings.ContainsFunc(content, func(r rune) bool {
		return r > '~' || (r < ' ' && r != '\t' && r != '\r' && r != '\n')
	}) {
		return settings, false
	}
	content, terminated := strings.CutSuffix(strings.TrimSpace(content), ";")
	if !terminated {
		return settings, false
	}
	for directive := range strings.SplitSeq(content, ";") {
		words := strings.Fields(directive)
		if len(words) < 2 {
			return TencentCLBTLSSettings{}, false
		}
		switch words[0] {
		case "ssl_protocols":
			if settings.Protocols != "" {
				return TencentCLBTLSSettings{}, false
			}
			settings.Protocols = strings.Join(words[1:], " ")
		case "ssl_ciphers":
			if settings.Ciphers != "" || len(words) != 2 {
				return TencentCLBTLSSettings{}, false
			}
			settings.Ciphers = words[1]
		default:
			return TencentCLBTLSSettings{}, false
		}
	}
	return settings.Canonical()
}
