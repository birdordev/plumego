package provider

type NodeDrainTarget struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
}

func (n NodeDrainTarget) Valid() bool {
	return ValidWorkloadUID(n.UID) && ValidWorkloadName(n.Name)
}

type NodeDrainPod struct {
	Namespace          string `json:"namespace"`
	Name               string `json:"name"`
	UID                string `json:"uid"`
	Disposition        string `json:"disposition"`
	Reason             string `json:"reason,omitempty"`
	StorageFingerprint string `json:"storage_fingerprint,omitempty"`
}

const (
	DrainEligible = "eligible"
	DrainBlocked  = "blocked"
	DrainSkipped  = "skipped"
)

type NodeDrainPreview struct {
	Node                   NodeDrainTarget `json:"node"`
	Cordoned               bool            `json:"cordoned"`
	Pods                   []NodeDrainPod  `json:"pods"`
	OutsideScope           int             `json:"outside_scope"`
	OutsideScopeSkipped    int             `json:"outside_scope_skipped"`
	Fingerprint            string          `json:"fingerprint"`
	AfterCordonFingerprint string          `json:"after_cordon_fingerprint,omitempty"`
}

type NodeDrainObservation struct {
	Node                NodeDrainTarget `json:"node"`
	Cordoned            bool            `json:"cordoned"`
	ApprovedPodsPresent int             `json:"approved_pods_present"`
	RemainingPods       int             `json:"remaining_pods"`
	SkippedPods         int             `json:"skipped_pods"`
}

func (o NodeDrainObservation) Matches(target NodeDrainTarget) bool {
	return target.Valid() && o.Node == target && o.Cordoned && o.ApprovedPodsPresent == 0 &&
		o.RemainingPods == 0 && o.SkippedPods >= 0
}
