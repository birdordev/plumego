package provider

import "context"

type LoadBalancerTLSPolicyChange struct {
	ID, ListenerID, Product, CurrentPolicy, Policy string
}

type LoadBalancerTLSPolicyOperator interface {
	PrepareLoadBalancerTLSPolicy(context.Context, Scope, LoadBalancerTLSPolicyChange) (func(context.Context) (string, error), error)
	ObserveLoadBalancerTLSPolicy(context.Context, Scope, LoadBalancerTLSPolicyChange, string) (ActionResult, error)
}

func ValidLoadBalancerPolicyID(id string) bool {
	return id != "" && len(id) <= 128 && loadBalancerCharacters(id, "-_.")
}

func (change LoadBalancerTLSPolicyChange) ValidFor(vendor string) bool {
	return vendor == AlibabaECS && (change.Product == "alibaba-alb" || change.Product == "alibaba-nlb") &&
		validLoadBalancerComponentID(change.ID) && ValidLoadBalancerListenerID(change.ListenerID) &&
		ValidLoadBalancerPolicyID(change.CurrentPolicy) && ValidLoadBalancerPolicyID(change.Policy) && change.CurrentPolicy != change.Policy
}

func (change LoadBalancerTLSPolicyChange) MatchesProtocol(protocol string) bool {
	return (change.Product == "alibaba-alb" && protocol == "HTTPS") || (change.Product == "alibaba-nlb" && protocol == "TCPSSL")
}
