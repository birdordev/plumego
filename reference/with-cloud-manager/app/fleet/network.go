package fleet

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"time"
)

type NetworkPlan struct {
	ManagementCIDR   string   `json:"management_cidr"`
	BMCCIDR          string   `json:"bmc_cidr"`
	PXECIDR          string   `json:"pxe_cidr"`
	ExistingCIDRs    []string `json:"existing_cidrs,omitempty"`
	RegistrationIPv4 []string `json:"registration_ipv4"`
}

type NetworkReport struct {
	Site              string    `json:"site"`
	Resolved          []string  `json:"resolved_registration_ipv4"`
	ControlPlaneRacks []string  `json:"declared_control_plane_racks,omitempty"`
	ObservedAt        time.Time `json:"observed_at"`
}

func ipv4Network(value string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(value)
	if err != nil || !p.Addr().Is4() || p != p.Masked() {
		return netip.Prefix{}, errors.New("expected a canonical IPv4 network prefix")
	}
	return p, nil
}

func (n NetworkPlan) validate(p Plan) error {
	pod, err := ipv4Network(p.PodCIDR)
	if err != nil {
		return err
	}
	service, err := ipv4Network(p.ServiceCIDR)
	if err != nil {
		return err
	}
	ranges := []netip.Prefix{pod, service}
	for _, cidr := range []string{n.ManagementCIDR, n.BMCCIDR, n.PXECIDR} {
		r, err := ipv4Network(cidr)
		if err != nil {
			return err
		}
		for _, prior := range ranges {
			if prior.Overlaps(r) {
				return errors.New("management, BMC, PXE, Pod and Service networks must not overlap")
			}
		}
		ranges = append(ranges, r)
	}
	if len(n.ExistingCIDRs) > 128 || len(n.RegistrationIPv4) < 1 || len(n.RegistrationIPv4) > 8 {
		return errors.New("invalid site network range or registration address count")
	}
	for _, cidr := range n.ExistingCIDRs {
		r, err := ipv4Network(cidr)
		if err != nil {
			return err
		}
		if r.Overlaps(pod) || r.Overlaps(service) {
			return errors.New("a Pod or Service network overlaps a declared site route")
		}
	}
	for _, node := range p.Nodes {
		ip, err := netip.ParseAddr(node.Address)
		if err != nil || !ranges[2].Contains(ip) {
			return errors.New("planned node address is outside the declared management network")
		}
	}
	seen := map[string]bool{}
	for _, value := range n.RegistrationIPv4 {
		ip, err := netip.ParseAddr(value)
		if err != nil || !ip.Is4() || !ranges[2].Contains(ip) || seen[value] {
			return errors.New("duplicate or out-of-network registration address")
		}
		seen[value] = true
	}
	return nil
}

func CheckNetwork(ctx context.Context, p Plan) (NetworkReport, error) {
	report := NetworkReport{Site: p.Site, ObservedAt: time.Now().UTC()}
	if p.Network == nil {
		return report, errors.New("site network plan required")
	}
	if err := p.Network.validate(p); err != nil {
		return report, err
	}
	for _, node := range p.Nodes[:3] {
		if node.Rack != "" && !slices.Contains(report.ControlPlaneRacks, node.Rack) {
			report.ControlPlaneRacks = append(report.ControlPlaneRacks, node.Rack)
		}
	}
	endpoint, err := url.Parse(p.Endpoint)
	if err != nil {
		return report, err
	}
	probe, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	resolved, err := net.DefaultResolver.LookupNetIP(probe, "ip", endpoint.Hostname())
	if err != nil || len(resolved) == 0 || len(resolved) > 8 {
		return report, errors.New("cannot resolve approved fixed registration address")
	}
	for _, address := range resolved {
		value := address.Unmap().String()
		if !slices.Contains(p.Network.RegistrationIPv4, value) {
			return report, errors.New("registration address differs from the approved address set")
		}
		if !slices.Contains(report.Resolved, value) {
			report.Resolved = append(report.Resolved, value)
		}
	}
	slices.Sort(report.Resolved)
	return report, nil
}
