package provider

import (
	"strconv"
	"strings"
)

// NormalizeDNSMailExchange 将普通 MX 写入值规范化为优先级和邮件服务器域名。
func NormalizeDNSMailExchange(value string) string {
	value = dnsValue("MX", value, nil)
	_, host, _ := strings.Cut(value, " ")
	if dnsAliasTarget(host) == "" {
		return ""
	}
	return value
}

func DNSMailExchangeWritable(vendor, value string) bool {
	if value == "" || NormalizeDNSMailExchange(value) != value {
		return false
	}
	priority, _, _ := strings.Cut(value, " ")
	rank, err := strconv.Atoi(priority)
	if err != nil {
		return false
	}
	if vendor == AlibabaECS {
		return rank >= 1 && rank <= 50
	}
	return vendor == TencentCVM || vendor == HuaweiECS
}

func validDNSMailExchanges(vendor string, values []string) bool {
	if vendor == HuaweiECS && len(values) > 50 || vendor != HuaweiECS && len(values) != 1 {
		return false
	}
	for _, value := range values {
		if !DNSMailExchangeWritable(vendor, value) {
			return false
		}
	}
	return true
}

func (s DNSRecordSpec) conflictsWithMailExchange(vendor string, record DNSRecord) bool {
	if vendor == HuaweiECS || len(record.Values) != 1 || record.Values[0] == "0 ." {
		return true
	}
	_, existing, _ := strings.Cut(record.Values[0], " ")
	_, proposed, _ := strings.Cut(s.Value, " ")
	return record.Line == DNSDefaultRecordLine(vendor) && existing == proposed
}
