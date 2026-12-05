package provider

import (
	"net/mail"
	"net/url"
	"slices"
	"strings"
)

const DNSCAARecordType = "CAA"
const maxCAAPresentationBytes = 272
const maxCAAPropertyBytes = 255
const maxHuaweiCAAValues = 50

// NormalizeDNSCAAValues 规范化可管理的 CAA 值，并拒绝重复项。
func NormalizeDNSCAAValues(raw []string) ([]string, bool) {
	if len(raw) < 1 || len(raw) > maxHuaweiCAAValues {
		return nil, false
	}
	values := make([]string, len(raw))
	for i, input := range raw {
		values[i] = normalizeDNSCAAValue(input)
		if values[i] == "" {
			return nil, false
		}
	}
	slices.Sort(values)
	if len(slices.Compact(values)) != len(raw) {
		return nil, false
	}
	return values, true
}

func normalizeDNSCAAValue(raw string) string {
	if len(raw) > maxCAAPresentationBytes {
		return ""
	}
	for i := range len(raw) {
		if (raw[i] < ' ' && raw[i] != '\t') || raw[i] > '~' || raw[i] == '\\' {
			return ""
		}
	}
	flag, rest, _ := cutCAAField(raw)
	if flag != "0" && flag != "128" {
		return ""
	}
	tag, property, ok := cutCAAField(rest)
	if !ok {
		return ""
	}
	property = strings.TrimSpace(property)
	if strings.HasPrefix(property, `"`) {
		if len(property) < 2 || !strings.HasSuffix(property, `"`) {
			return ""
		}
		property = property[1 : len(property)-1]
	} else if strings.ContainsAny(property, " \t") {
		return ""
	}
	if len(property) > maxCAAPropertyBytes || strings.Contains(property, `"`) {
		return ""
	}
	tag = strings.ToLower(tag)
	switch tag {
	case "issue", "issuewild":
		property = normalizeCAAIssuer(property)
	case "iodef":
		if !validCAAIodef(property) {
			return ""
		}
	default:
		return ""
	}
	if property == "" || len(property) > maxCAAPropertyBytes {
		return ""
	}
	for i := range len(property) {
		if !isCAAPropertyByte(property[i]) {
			return ""
		}
	}
	return flag + " " + tag + ` "` + property + `"`
}

func isCAAPropertyByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') ||
		strings.ContainsRune(" -#*?&_~=:;.@+^/!%", rune(b))
}

func cutCAAField(raw string) (string, string, bool) {
	raw = strings.TrimLeft(raw, " \t")
	if i := strings.IndexAny(raw, " \t"); i >= 0 {
		return raw[:i], raw[i+1:], true
	}
	return raw, "", false
}

func normalizeCAAIssuer(property string) string {
	host, params, _ := strings.Cut(property, ";")
	host, params = strings.TrimSpace(host), strings.TrimSpace(params)
	if host == "" && params == "" {
		return ";"
	}
	issuer := dnsAliasTarget(host)
	if issuer == "" || params == "" {
		return issuer
	}
	seen := make(map[string]struct{})
	var out strings.Builder
	out.WriteString(issuer)
	for param := range strings.SplitSeq(params, ";") {
		name, value, ok := strings.Cut(param, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		key := strings.ToLower(name)
		if !ok || !dnsLabel.MatchString(key) || strings.ContainsRune(name, '_') || strings.ContainsAny(value, " \t") {
			return ""
		}
		if _, duplicate := seen[key]; duplicate {
			return ""
		}
		seen[key] = struct{}{}
		out.WriteString("; ")
		out.WriteString(name)
		out.WriteByte('=')
		out.WriteString(value)
	}
	return out.String()
}

func validCAAIodef(property string) bool {
	if strings.ContainsAny(property, " \t?#") {
		return false
	}
	uri, err := url.Parse(property)
	if err != nil || uri.User != nil {
		return false
	}
	switch uri.Scheme {
	case "mailto":
		address, err := mail.ParseAddress(uri.Opaque)
		return err == nil && address.Address == uri.Opaque
	case "http", "https":
		return uri.Hostname() != ""
	default:
		return false
	}
}

func (r DNSRecord) caaValuesWritable(vendor string) bool {
	switch vendor {
	case TencentCVM, AlibabaECS:
		return r.Line != "" && len(r.Values) == 1
	case HuaweiECS:
		return r.Line == "" && len(r.Values) > 0 && len(r.Values) <= maxHuaweiCAAValues
	default:
		return false
	}
}

func (r DNSRecord) conflictsWithCAA(vendor string, existing DNSRecord) bool {
	if r.Name != existing.Name || (r.ID != "" && existing.ID == r.ID) {
		return false
	}
	if existing.Type == "CNAME" {
		return true
	}
	if existing.Type != DNSCAARecordType || r.Line != existing.Line {
		return false
	}
	if vendor == HuaweiECS || len(existing.Values) == 0 {
		return true
	}
	for _, value := range r.Values {
		if slices.Contains(existing.Values, value) {
			return true
		}
	}
	return false
}
