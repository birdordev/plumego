package provider

import "context"

type PodEvictionTarget struct {
	Node      NodeDrainTarget `json:"node"`
	Namespace string          `json:"namespace"`
	Name      string          `json:"name"`
	UID       string          `json:"uid"`
}

func (t PodEvictionTarget) Valid() bool {
	return t.Node.Valid() && ValidWorkloadNamespace(t.Namespace) && ValidWorkloadName(t.Name) && ValidWorkloadUID(t.UID)
}

type PodEvictionObservation string

const (
	EvictionPodPresent     PodEvictionObservation = "present"
	EvictionPodTerminating PodEvictionObservation = "terminating"
	EvictionPodAbsent      PodEvictionObservation = "absent"
)

type PodEvictor interface {
	PreviewNodeDrain(ctx context.Context, target NodeDrainTarget) (NodeDrainPreview, error)
	PreparePodEviction(ctx context.Context, target PodEvictionTarget) (func(context.Context) error, error)
	ObservePodEviction(ctx context.Context, target PodEvictionTarget) (PodEvictionObservation, error)
	CloseIdleConnections()
}
