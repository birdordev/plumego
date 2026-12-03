package provider

import (
	"regexp"
	"strings"
)

const (
	TencentTKE = "tencent-tke"
	AlibabaACK = "alibaba-ack"
	HuaweiCCE  = "huawei-cce"
)

func SupportsWorkloadOperations(name string) bool {
	switch name {
	case TencentCVM, AlibabaECS, HuaweiECS, KubernetesSite:
		return true
	default:
		return false
	}
}

// ClusterDetails holds cluster control-plane metadata. The node count follows the vendor's counting definition.
type ClusterDetails struct {
	Product   string `json:"product"`
	Type      string `json:"cluster_type"`
	Version   string `json:"version,omitempty"`
	NodeCount *int   `json:"node_count,omitempty"`
}

var clusterType = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,79}$`)

// ValidClusterVersion checks a nonempty version reported by a managed Kubernetes provider.
func ValidClusterVersion(version string) bool {
	return engineVersion.MatchString(version)
}

func (o Object) ValidCluster() bool {
	cluster := o.Cluster
	if cluster == nil || !o.validRegionalTopology() || o.Tags != nil || o.Snapshot != nil ||
		o.Bucket != nil || o.Database != nil || o.Cache != nil || o.LoadBalancer != nil {
		return false
	}
	switch cluster.Product {
	case TencentTKE, AlibabaACK, HuaweiCCE, KubernetesSite:
	default:
		return false
	}
	return clusterType.MatchString(cluster.Type) &&
		(cluster.Version == "" || ValidClusterVersion(cluster.Version)) &&
		(cluster.NodeCount == nil || (*cluster.NodeCount >= 0 && *cluster.NodeCount <= 1_000_000))
}

func (o Object) validRegionalTopology() bool {
	if o.Status == "" || strings.ContainsRune(o.Status, 0) || strings.ContainsRune(o.Name, 0) ||
		len(o.PublicAddresses) != 0 || len(o.Links) > 1 {
		return false
	}
	if len(o.Links) == 0 {
		return true
	}
	link := o.Links[0]
	return link.Kind == Network && link.Relation == "in_network" && link.ID != "" && !strings.ContainsRune(link.ID, 0)
}
