package provider

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxLoadBalancerComponents = 1000

const (
	LoadBalancerDefaultGroup          = "default"
	LoadBalancerPrimarySecondaryGroup = "primary-secondary"
	LoadBalancerVirtualGroup          = "virtual"
	LoadBalancerDirectGroup           = "direct"
)

// LoadBalancerConfiguration contains only components associated with the requested instance.
type LoadBalancerConfiguration struct {
	Listeners          []LoadBalancerListener       `json:"listeners"`
	TargetGroups       []LoadBalancerTargetGroup    `json:"target_groups"`
	Backends           *LoadBalancerBackendSnapshot `json:"backends,omitempty"`
	TencentTLSConfigID *string                      `json:"tencent_tls_config_id,omitempty"`
}

type LoadBalancerListener struct {
	ID             string                   `json:"id"`
	Name           string                   `json:"name,omitempty"`
	Protocol       string                   `json:"protocol"`
	Port           int                      `json:"port"`
	EndPort        int                      `json:"end_port,omitempty"`
	TargetGroupIDs []string                 `json:"target_group_ids,omitempty"`
	TLS            *LoadBalancerListenerTLS `json:"tls,omitempty"`
}

// LoadBalancerListenerTLS 只保存厂商报告的配置，空字段表示未观测到该项。
type LoadBalancerListenerTLS struct {
	SecurityPolicy              string `json:"security_policy,omitempty"`
	SecurityPolicyEditable      bool   `json:"security_policy_editable,omitempty"`
	ServerCertificateConfigured *bool  `json:"server_certificate_configured,omitempty"`
	ClientCAConfigured          *bool  `json:"client_ca_configured,omitempty"`
	MutualAuthentication        *bool  `json:"mutual_authentication,omitempty"`
}

// Observation 区分没有观测到 TLS 配置和显式返回的布尔值。
func (tls LoadBalancerListenerTLS) Observation() *LoadBalancerListenerTLS {
	if tls == (LoadBalancerListenerTLS{}) {
		return nil
	}
	return &tls
}

type LoadBalancerTargetGroup struct {
	AllPorts  bool   `json:"-"`
	Exclusive bool   `json:"exclusive,omitempty"`
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Protocol  string `json:"protocol,omitempty"`
	Algorithm string `json:"algorithm,omitempty"`
}

type LoadBalancerConfigurationReader interface {
	ReadLoadBalancerConfiguration(ctx context.Context, scope Scope, request LoadBalancerConfigurationRequest) (LoadBalancerConfiguration, error)
}

type LoadBalancerConfigurationRequest struct {
	ID              string
	IncludeBackends bool
	BackendSecret   []byte `json:"-"`
}

func (cfg *LoadBalancerConfiguration) Normalize() error {
	if id := cfg.TencentTLSConfigID; id != nil && *id != "" && !ValidTencentCLBTLSConfigID(*id) {
		return &Failure{Kind: InvalidResponse}
	}
	if cfg.Listeners == nil {
		cfg.Listeners = []LoadBalancerListener{}
	}
	if cfg.TargetGroups == nil {
		cfg.TargetGroups = []LoadBalancerTargetGroup{}
	}
	if len(cfg.Listeners)+len(cfg.TargetGroups) > MaxLoadBalancerComponents {
		return &Failure{Kind: InvalidResponse}
	}
	groups := make(map[string]string, len(cfg.TargetGroups))
	for i := range cfg.TargetGroups {
		group := &cfg.TargetGroups[i]
		group.Protocol = strings.ToUpper(group.Protocol)
		group.Algorithm = strings.ToUpper(group.Algorithm)
		if _, duplicate := groups[group.ID]; duplicate || !validLoadBalancerComponentID(group.ID) ||
			!validLoadBalancerComponentText(group.Name, 1024) ||
			!validLoadBalancerComponentToken(group.Protocol) || !validLoadBalancerComponentToken(group.Algorithm) || (group.Kind != "" && group.Exclusive) {
			return &Failure{Kind: InvalidResponse}
		}
		switch group.Kind {
		case "", LoadBalancerDefaultGroup, LoadBalancerPrimarySecondaryGroup, LoadBalancerVirtualGroup, LoadBalancerDirectGroup:
		default:
			return &Failure{Kind: InvalidResponse}
		}
		groups[group.ID] = group.Kind
	}
	listeners := make(map[string]struct{}, len(cfg.Listeners))
	linkCount := 0
	for i := range cfg.Listeners {
		listener := &cfg.Listeners[i]
		listener.Protocol = strings.ToUpper(listener.Protocol)
		linkCount += len(listener.TargetGroupIDs)
		if _, duplicate := listeners[listener.ID]; duplicate || !ValidLoadBalancerListenerID(listener.ID) ||
			!validLoadBalancerComponentText(listener.Name, 1024) ||
			listener.Protocol == "" || !validLoadBalancerComponentToken(listener.Protocol) ||
			listener.Port < 1 || listener.Port > 65535 ||
			(listener.EndPort != 0 && (listener.EndPort < listener.Port || listener.EndPort > 65535)) ||
			linkCount > 8*MaxLoadBalancerComponents {
			return &Failure{Kind: InvalidResponse}
		}
		if tls := listener.TLS; tls != nil {
			if !validLoadBalancerTLSPolicy(listener.Protocol, tls.SecurityPolicy) || (tls.SecurityPolicyEditable && tls.SecurityPolicy == "") {
				return &Failure{Kind: InvalidResponse}
			}
			if *tls == (LoadBalancerListenerTLS{}) {
				listener.TLS = nil
			}
		}
		listeners[listener.ID] = struct{}{}
		slices.Sort(listener.TargetGroupIDs)
		listener.TargetGroupIDs = slices.Compact(listener.TargetGroupIDs)
		for _, id := range listener.TargetGroupIDs {
			if _, exists := groups[id]; !exists {
				return &Failure{Kind: InvalidResponse}
			}
		}
	}
	slices.SortFunc(cfg.Listeners, func(a, b LoadBalancerListener) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(cfg.TargetGroups, func(a, b LoadBalancerTargetGroup) int { return strings.Compare(a.ID, b.ID) })
	if cfg.Backends != nil {
		return cfg.Backends.normalize(cfg.Listeners, groups)
	}
	return nil
}

func validLoadBalancerTLSPolicy(protocol, policy string) bool {
	switch protocol {
	case "HTTPS", "TERMINATED_HTTPS", "TLS", "TCP_SSL", "TCPSSL", "QUIC":
		return len(policy) <= 128 && loadBalancerCharacters(policy, "-_.")
	default:
		return false
	}
}

func ValidLoadBalancerListenerID(id string) bool {
	base, port, hasPort := strings.Cut(id, "@")
	if !hasPort {
		return validLoadBalancerComponentID(base)
	}
	number, err := strconv.ParseUint(port, 10, 16)
	return len(id) <= MaxObjectIDSize && strings.HasPrefix(base, "lsn-") && len(base) > 4 &&
		validLoadBalancerComponentID(base) && err == nil && strconv.FormatUint(number, 10) == port
}

// AlibabaClassicListenerAddress 从盘点标识中提取同一传统 CLB 下的协议和前端端口。
func AlibabaClassicListenerAddress(parent, id string) (string, int, bool) {
	if !strings.HasPrefix(parent, "lb-") || len(parent) == len("lb-") || len(parent) > 128 ||
		!loadBalancerCharacters(parent, "-_") || !ValidLoadBalancerListenerID(id) {
		return "", 0, false
	}
	suffix, matched := strings.CutPrefix(id, parent+".")
	protocol, port, hasPort := strings.Cut(suffix, ".")
	if !matched || !hasPort {
		return "", 0, false
	}
	switch protocol {
	case "tcp", "udp", "http", "https":
	default:
		return "", 0, false
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 || strconv.FormatUint(number, 10) != port {
		return "", 0, false
	}
	return strings.ToUpper(protocol), int(number), true
}

func ValidLoadBalancerTargetGroupID(id string) bool {
	return validLoadBalancerComponentID(id)
}

func validLoadBalancerComponentID(value string) bool {
	return value != "" && len(value) <= MaxObjectIDSize && loadBalancerCharacters(value, "-_.")
}

func validLoadBalancerComponentToken(value string) bool {
	return len(value) <= 48 && loadBalancerCharacters(value, "-_/")
}

func validLoadBalancerComponentText(value string, length int) bool {
	return len(value) <= length && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

func loadBalancerCharacters(value, punctuation string) bool {
	return !strings.ContainsFunc(value, func(r rune) bool {
		return (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') && !strings.ContainsRune(punctuation, r)
	})
}
