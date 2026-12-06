package provider

const MaxBareMetalNetworkInterfaces = 256

type BareMetalNetwork struct {
	InterfaceCount  int     `json:"interface_count"`
	LinkUp          int     `json:"link_up"`
	LinkDown        int     `json:"link_down"`
	NoLink          int     `json:"no_link"`
	Disabled        int     `json:"disabled"`
	Unknown         int     `json:"unknown"`
	LinkUpSpeedMbps *uint64 `json:"link_up_speed_mbps,omitempty,string"`
}

// Valid 校验接口分组和已上报的链路速率。
func (n BareMetalNetwork) Valid() bool {
	if n.InterfaceCount < 0 || n.InterfaceCount > MaxBareMetalNetworkInterfaces {
		return false
	}
	total := 0
	for _, count := range [...]int{n.LinkUp, n.LinkDown, n.NoLink, n.Disabled, n.Unknown} {
		if count < 0 || count > n.InterfaceCount {
			return false
		}
		total += count
	}
	if total != n.InterfaceCount {
		return false
	}
	if n.LinkUp == 0 {
		return n.LinkUpSpeedMbps != nil && *n.LinkUpSpeedMbps == 0
	}
	return n.LinkUpSpeedMbps == nil || *n.LinkUpSpeedMbps >= uint64(n.LinkUp)
}
