package provider

import (
	"context"
	"errors"
	"regexp"
)

// ErrPodEvictionNotSent 仅表示首次派发在交给 HTTP 客户端前已经停止。
var ErrPodEvictionNotSent = errors.New("pod eviction blocked before transmission")

var storageFingerprint = regexp.MustCompile(`^[0-9a-f]{64}$`)

func ValidDrainStorageFingerprint(value string) bool {
	return value == "" || storageFingerprint.MatchString(value)
}

type PodEvictionTarget struct {
	Node               NodeDrainTarget `json:"node"`
	Namespace          string          `json:"namespace"`
	Name               string          `json:"name"`
	UID                string          `json:"uid"`
	KubernetesVersion  string          `json:"kubernetes_version,omitempty"`
	StorageFingerprint string          `json:"storage_fingerprint,omitempty"`
}

func (t PodEvictionTarget) Valid() bool {
	return t.Node.Valid() && ValidWorkloadNamespace(t.Namespace) && ValidWorkloadName(t.Name) && ValidWorkloadUID(t.UID) &&
		(t.KubernetesVersion == "" || ValidKubernetesGitVersion(t.KubernetesVersion)) && ValidDrainStorageFingerprint(t.StorageFingerprint)
}

type PodEvictionObservation string

const (
	EvictionPodPresent     PodEvictionObservation = "present"
	EvictionPodTerminating PodEvictionObservation = "terminating"
	EvictionPodAbsent      PodEvictionObservation = "absent"
)

type PodEvictor interface {
	PreviewNodeDrain(ctx context.Context, target NodeDrainTarget) (NodeDrainPreview, error)
	PreparePodEviction(ctx context.Context, target PodEvictionTarget, authorizeWrite func(context.Context) error) (func(context.Context) error, error)
	ObservePodEviction(ctx context.Context, target PodEvictionTarget) (PodEvictionObservation, error)
	CloseIdleConnections()
}
