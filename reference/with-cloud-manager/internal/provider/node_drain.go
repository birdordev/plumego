package provider

type NodeDrainTarget struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
}

func (n NodeDrainTarget) Valid() bool {
	return ValidWorkloadUID(n.UID) && ValidWorkloadName(n.Name)
}

type NodeDrainPod struct {
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	UID         string `json:"uid"`
	Disposition string `json:"disposition"`
	Reason      string `json:"reason,omitempty"`
}

const (
	DrainEligible = "eligible"
	DrainBlocked  = "blocked"
	DrainSkipped  = "skipped"
)

type NodeDrainPreview struct {
	Node                NodeDrainTarget `json:"node"`
	Cordoned            bool            `json:"cordoned"`
	Pods                []NodeDrainPod  `json:"pods"`
	OutsideScope        int             `json:"outside_scope"`
	OutsideScopeSkipped int             `json:"outside_scope_skipped"`
	Fingerprint         string          `json:"fingerprint"`
}
