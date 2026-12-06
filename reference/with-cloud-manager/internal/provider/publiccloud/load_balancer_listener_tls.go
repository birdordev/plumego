package publiccloud

import (
	"slices"
	"strings"

	"with-cloud-manager/internal/provider"
)

type tencentLBClassicCertificate struct{ SSLMode, CertId, CertCaId string }

type tencentLBCertificate struct {
	tencentLBClassicCertificate
	ExtCertIds []string
}

func (row tencentLBListener) tlsObservation(classic bool) *provider.LoadBalancerListenerTLS {
	switch strings.ToUpper(row.Protocol) {
	case "HTTPS", "TCP_SSL", "QUIC":
	default:
		return nil
	}
	var tls provider.LoadBalancerListenerTLS
	if classic {
		tls.ServerCertificateConfigured = observedCertificate(row.CertId != "")
		tls.ClientCAConfigured = observedCertificate(row.CertCaId != "")
		tls.MutualAuthentication = tencentMutualAuthentication(row.SSLMode)
		return tls.Observation()
	}
	if row.Certificate != nil {
		row.Certificate.observePresence(&tls)
		if row.SniSwitch != nil && *row.SniSwitch == 0 {
			tls.MutualAuthentication = tencentMutualAuthentication(row.Certificate.SSLMode)
		}
	}
	for _, rule := range row.Rules {
		if rule.Certificate != nil {
			rule.Certificate.observePresence(&tls)
		}
	}
	return tls.Observation()
}

func (cert tencentLBCertificate) observePresence(tls *provider.LoadBalancerListenerTLS) {
	if cert.CertId != "" || hasCertificateReference(cert.ExtCertIds) {
		tls.ServerCertificateConfigured = new(true)
	}
	if cert.CertCaId != "" {
		tls.ClientCAConfigured = new(true)
	}
}

func tencentMutualAuthentication(mode string) *bool {
	switch mode {
	case "MUTUAL":
		return new(true)
	case "UNIDIRECTIONAL":
		return new(false)
	default:
		return nil
	}
}

func (row alibabaLBListener) tlsObservation(product alibabaLBProduct) *provider.LoadBalancerListenerTLS {
	protocol := strings.ToUpper(row.ListenerProtocol)
	tls := provider.LoadBalancerListenerTLS{SecurityPolicy: row.SecurityPolicyId}
	switch {
	case product == alibabaALB && protocol == "HTTPS":
	case product == alibabaNLB && protocol == "TCPSSL":
		if row.CertificateIds != nil {
			tls.ServerCertificateConfigured = new(hasCertificateReference(row.CertificateIds))
		}
		if row.CaCertificateIds != nil {
			tls.ClientCAConfigured = new(hasCertificateReference(row.CaCertificateIds))
		}
		tls.MutualAuthentication = row.CaEnabled
	default:
		return nil
	}
	return tls.Observation()
}

func (row huaweiELBListener) tlsObservation() *provider.LoadBalancerListenerTLS {
	switch strings.ToUpper(row.Protocol) {
	case "HTTPS", "TERMINATED_HTTPS", "TLS", "QUIC":
	default:
		return nil
	}
	tls := provider.LoadBalancerListenerTLS{
		SecurityPolicy:              row.effectiveTLSPolicy(),
		ServerCertificateConfigured: observedCertificate(row.ServerCertificate != "" || hasCertificateReference(row.SNICertificates)),
		ClientCAConfigured:          observedCertificate(row.ClientCA != ""),
	}
	return tls.Observation()
}

func (row huaweiELBListener) effectiveTLSPolicy() string {
	if row.CustomPolicy != "" {
		return row.CustomPolicy
	}
	return row.TLSPolicy
}

func observedCertificate(present bool) *bool {
	if present {
		return new(true)
	}
	return nil
}

func hasCertificateReference(refs []string) bool {
	return slices.ContainsFunc(refs, func(ref string) bool { return ref != "" })
}
