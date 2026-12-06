package provider

import (
	"context"
	"regexp"
)

type LoadBalancerTLSPolicyChange struct {
	ID, ListenerID, Product, CurrentPolicy, Policy string
	TencentTLS                                     TencentCLBTLSSettings
}

type LoadBalancerTLSPolicyOperator interface {
	PrepareLoadBalancerTLSPolicy(context.Context, Scope, LoadBalancerTLSPolicyChange) (func(context.Context) (string, error), error)
	ObserveLoadBalancerTLSPolicy(context.Context, Scope, LoadBalancerTLSPolicyChange, string) (ActionResult, error)
}

func (change LoadBalancerTLSPolicyChange) APIVersion() string {
	switch change.Product {
	case "tencent-clb":
		return "2018-03-17"
	case "alibaba-alb":
		return "2020-06-16"
	case "alibaba-nlb":
		return "2022-04-30"
	case "huawei-elb":
		return "v3"
	default:
		return ""
	}
}

func ValidLoadBalancerPolicyID(id string) bool {
	return id != "" && len(id) <= 128 && loadBalancerCharacters(id, "-_.")
}

func (change LoadBalancerTLSPolicyChange) ValidFor(vendor string) bool {
	if vendor == TencentCVM {
		settings, ok := change.TencentTLS.Canonical()
		return change.Product == "tencent-clb" && validLoadBalancerComponentID(change.ID) && change.ListenerID == "" && ok && settings == change.TencentTLS &&
			((change.CurrentPolicy == "" && ValidTencentCLBTLSConfigID(change.Policy)) ||
				(change.Policy == "" && ValidTencentCLBTLSConfigID(change.CurrentPolicy)))
	}
	if !validLoadBalancerComponentID(change.ID) || !ValidLoadBalancerListenerID(change.ListenerID) ||
		!ValidLoadBalancerPolicyID(change.CurrentPolicy) || !ValidLoadBalancerPolicyID(change.Policy) || change.CurrentPolicy == change.Policy ||
		change.TencentTLS != (TencentCLBTLSSettings{}) {
		return false
	}
	switch vendor {
	case AlibabaECS:
		return change.Product == "alibaba-alb" || change.Product == "alibaba-nlb"
	case HuaweiECS:
		return change.Product == "huawei-elb" && huaweiLoadBalancerPolicyUUID.MatchString(change.ID) &&
			huaweiLoadBalancerPolicyUUID.MatchString(change.ListenerID) && (HuaweiBuiltinLoadBalancerPolicy(change.Policy) || huaweiLoadBalancerPolicyUUID.MatchString(change.Policy))
	default:
		return false
	}
}

func (change LoadBalancerTLSPolicyChange) MatchesProtocol(protocol string) bool {
	return ((change.Product == "alibaba-alb" || change.Product == "huawei-elb" || change.Product == "tencent-clb") && protocol == "HTTPS") ||
		(change.Product == "alibaba-nlb" && protocol == "TCPSSL")
}

var huaweiLoadBalancerPolicyUUID = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)

func HuaweiBuiltinLoadBalancerPolicy(id string) bool {
	switch id {
	case "tls-1-0-inherit", "tls-1-0", "tls-1-1", "tls-1-2", "tls-1-2-strict", "tls-1-2-fs",
		"tls-1-0-with-1-3", "tls-1-2-fs-with-1-3", "hybrid-policy-1-0", "tls-1-2-strict-no-cbc":
		return true
	default:
		return false
	}
}
