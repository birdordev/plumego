package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

const DNSTXTRecordType = "TXT"
const maxDNSTXTValueBytes = 255
const maxHuaweiDNSTXTValues = 50

func validDNSTXTValue(value string) bool {
	if len(value) == 0 || len(value) > maxDNSTXTValueBytes || strings.TrimSpace(value) != value {
		return false
	}
	for i := range len(value) {
		b := value[i]
		if b < ' ' || b > '~' || b == '"' || b == '\\' {
			return false
		}
	}
	return true
}

func NormalizeDNSTXTValues(raw []string) ([]string, bool) {
	if len(raw) == 0 || len(raw) > maxHuaweiDNSTXTValues {
		return nil, false
	}
	values := slices.Clone(raw)
	for _, value := range values {
		if !validDNSTXTValue(value) {
			return nil, false
		}
	}
	slices.Sort(values)
	if len(slices.Compact(values)) != len(raw) {
		return nil, false
	}
	return values, true
}

func (r DNSRecord) dnsTXTValuesWritable(vendor string) bool {
	if !validDNSTXTProof(r.TXTProof) || r.ValueCount < 1 {
		return false
	}
	switch vendor {
	case TencentCVM, AlibabaECS:
		return r.Line != "" && r.ValueCount == 1
	case HuaweiECS:
		return r.Line == "" && r.ValueCount <= maxHuaweiDNSTXTValues
	}
	return false
}

func (r DNSRecord) conflictsWithTXT(vendor string, existing DNSRecord) bool {
	if r.Name != existing.Name || (r.ID != "" && existing.ID == r.ID) {
		return false
	}
	if existing.Type == "CNAME" {
		return true
	}
	if existing.Type != DNSTXTRecordType || r.Line != existing.Line {
		return false
	}
	return vendor == HuaweiECS || existing.TXTProof == "" || r.TXTProof == existing.TXTProof
}

func dnsTXTProof(values []string) string {
	sum := sha256.Sum256([]byte("plumego-dns-txt/v1\x00" + strings.Join(values, "\x00")))
	return hex.EncodeToString(sum[:])
}

func validDNSTXTProof(proof string) bool {
	if len(proof) != 2*sha256.Size {
		return false
	}
	for _, b := range proof {
		if (b < '0' || b > '9') && (b < 'a' || b > 'f') {
			return false
		}
	}
	return true
}

// DNSRecordView 公开可管理性和条数，防止 TXT 值及内部证据通过 API 返回。
func (r DNSRecord) DNSRecordView() DNSRecord {
	if r.Type == DNSTXTRecordType {
		r.TXTManageable = validDNSTXTProof(r.TXTProof)
		r.Values = nil
	}
	r.TXTProof = ""
	return r
}
