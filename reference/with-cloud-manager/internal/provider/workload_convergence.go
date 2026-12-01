package provider

type WorkloadConvergence struct {
	Generation         int64 `json:"generation"`
	ObservedGeneration int64 `json:"observed_generation"`
	Desired            *int  `json:"desired_replicas"`
	Pods               *int  `json:"pods"`
	Ready              *int  `json:"ready_pods"`
	Terminating        *int  `json:"terminating_pods"`
}

func (c WorkloadConvergence) Matches(replicas int) bool {
	return replicas >= 0 && replicas <= MaxWorkloadScaleReplicas && c.Generation > 0 && c.ObservedGeneration == c.Generation &&
		c.Desired != nil && *c.Desired == replicas && c.Pods != nil && *c.Pods == replicas &&
		c.Ready != nil && *c.Ready == replicas && c.Terminating != nil && *c.Terminating == 0
}
