package operations

import (
	"crypto/subtle"
	"slices"

	"with-cloud-manager/internal/provider"
)

func matchesPreparedDNSWrite(intent, current work) bool {
	switch intent.Action {
	case createDNSRecord:
		return intent.dnsCreation == current.dnsCreation
	case updateDNSRecord:
		a, b := intent.dnsUpdate, current.dnsUpdate
		return a.Zone == b.Zone && a.TTL == b.TTL && sameDNSRecord(a.Record, b.Record) && slices.Equal(a.Values, b.Values)
	case deleteDNSRecord:
		a, b := intent.dnsDeletion, current.dnsDeletion
		return a.Zone == b.Zone && sameDNSRecord(a.Record, b.Record)
	case setDNSRecordStatus:
		a, b := intent.dnsStatus, current.dnsStatus
		return a.Zone == b.Zone && a.Enabled == b.Enabled && sameDNSRecord(a.Record, b.Record)
	default:
		return false
	}
}

func sameDNSRecord(a, b provider.DNSRecord) bool {
	return a.Status == b.Status && a.TXTManageable == b.TXTManageable && a.MatchesData(b)
}

func matchesPreparedLoadBalancerWrite(intent, current work) bool {
	switch intent.Action {
	case setLoadBalancerTLSPolicy:
		return intent.tlsPolicy == current.tlsPolicy
	case attachLoadBalancerBackend:
		a, b := intent.backendAttach, current.backendAttach
		return intent.backendAttachBinding == current.backendAttachBinding &&
			a.ParentID == b.ParentID && a.Product == b.Product && a.GroupID == b.GroupID &&
			a.InstanceID == b.InstanceID && a.Port == b.Port && subtle.ConstantTimeCompare(a.Secret, b.Secret) == 1
	case detachLoadBalancerBackend:
		return intent.backendDetachBinding == current.backendDetachBinding &&
			sameLoadBalancerBackend(intent.backendDetach, current.backendDetach)
	case setLoadBalancerBackendWeight:
		a, b := intent.backendWeight, current.backendWeight
		return a.Current == b.Current && a.Desired == b.Desired &&
			sameLoadBalancerBackend(a.LoadBalancerBackendTarget, b.LoadBalancerBackendTarget)
	default:
		return isLoadBalancerRename(intent.Action) && intent.rename == current.rename
	}
}

func sameLoadBalancerBackend(a, b provider.LoadBalancerBackendTarget) bool {
	return a.ParentID == b.ParentID && a.Product == b.Product && a.GroupID == b.GroupID &&
		a.MemberKey == b.MemberKey && subtle.ConstantTimeCompare(a.Secret, b.Secret) == 1
}
