package kubernetes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"with-cloud-manager/internal/provider"
)

const maxDrainClaims = 128

type drainPodVolume struct {
	EmptyDir  json.RawMessage      `json:"emptyDir"`
	HostPath  json.RawMessage      `json:"hostPath"`
	CSI       json.RawMessage      `json:"csi"`
	Ephemeral json.RawMessage      `json:"ephemeral"`
	Claim     *drainPodVolumeClaim `json:"persistentVolumeClaim"`
}

type drainPodVolumeClaim struct {
	Name string `json:"claimName"`
}

type drainClaimKey struct {
	namespace string
	name      string
}

type drainVolumeBinding struct {
	ClaimUID      string
	ClaimVersion  string
	VolumeUID     string
	VolumeVersion string
}

type drainClaimCheck struct {
	binding drainVolumeBinding
	reason  string
}

func validDrainCSIDrivers(drivers []string) bool {
	if len(drivers) > 32 {
		return false
	}
	for index, driver := range drivers {
		if !provider.ValidWorkloadName(driver) || slices.Contains(drivers[:index], driver) {
			return false
		}
	}
	return true
}

func (s *Site) checkDrainStorage(ctx context.Context, budget *observationBudget, preview *provider.NodeDrainPreview, pods []drainPod) error {
	byUID := make(map[string]drainPod, len(pods))
	for _, pod := range pods {
		byUID[pod.Metadata.UID] = pod
	}
	checked := make(map[drainClaimKey]drainClaimCheck)
	for index := range preview.Pods {
		pod := &preview.Pods[index]
		if pod.Disposition != provider.DrainEligible {
			continue
		}
		fingerprint, reason, err := s.drainStorageFingerprint(ctx, budget, byUID[pod.UID], checked)
		if err != nil {
			return err
		}
		if reason != "" {
			pod.Disposition, pod.Reason = provider.DrainBlocked, reason
		} else {
			pod.StorageFingerprint = fingerprint
		}
	}
	return nil
}

func (c *PodEvictionClient) checkEvictionStorage(ctx context.Context, pod drainPod, target provider.PodEvictionTarget) error {
	current, reason, err := c.reader.drainStorageFingerprint(ctx, newObservationBudget(), pod, make(map[drainClaimKey]drainClaimCheck))
	if err != nil {
		return err
	}
	if reason != "" || current != target.StorageFingerprint {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}

func (s *Site) drainStorageFingerprint(ctx context.Context, budget *observationBudget, pod drainPod,
	checked map[drainClaimKey]drainClaimCheck,
) (string, string, error) {
	var names []string
	for _, volume := range pod.Spec.Volumes {
		if volume.Claim != nil {
			if !provider.ValidWorkloadName(volume.Claim.Name) {
				return "", "persistent_volume_binding_unverified", nil
			}
			names = append(names, volume.Claim.Name)
		}
	}
	if len(names) == 0 {
		return "", "", nil
	}
	slices.Sort(names)
	names = slices.Compact(names)
	bindings := make([]drainVolumeBinding, 0, len(names))
	for _, name := range names {
		key := drainClaimKey{pod.Metadata.Namespace, name}
		check, seen := checked[key]
		if !seen {
			if len(checked) == maxDrainClaims {
				return "", "", &provider.Failure{Kind: provider.InvalidResponse}
			}
			var err error
			check, err = s.readDrainVolumeBinding(ctx, budget, key)
			if err != nil {
				return "", "", err
			}
			checked[key] = check
		}
		if check.reason != "" {
			return "", check.reason, nil
		}
		bindings = append(bindings, check.binding)
	}
	payload, err := json.Marshal(bindings)
	if err != nil {
		return "", "", err
	}
	digest := sha256.Sum256(append([]byte("cloud-manager-node-drain-storage-v1\x00"+s.identity+"\x00"+pod.Metadata.UID+"\x00"), payload...))
	return hex.EncodeToString(digest[:]), "", nil
}

type drainVolumeMeta struct {
	objectMeta
	DeletionTimestamp string `json:"deletionTimestamp"`
}

type drainClaimDocument struct {
	typeMeta
	Metadata drainVolumeMeta `json:"metadata"`
	Spec     struct {
		VolumeName string `json:"volumeName"`
	} `json:"spec"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

type drainVolumeDocument struct {
	typeMeta
	Metadata drainVolumeMeta `json:"metadata"`
	Spec     struct {
		ClaimRef *struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
			UID       string `json:"uid"`
		} `json:"claimRef"`
		Local    json.RawMessage `json:"local"`
		HostPath json.RawMessage `json:"hostPath"`
		Affinity json.RawMessage `json:"nodeAffinity"`
		NFS      *struct {
			Server string `json:"server"`
			Path   string `json:"path"`
		} `json:"nfs"`
		CSI *struct {
			Driver string `json:"driver"`
			Handle string `json:"volumeHandle"`
		} `json:"csi"`
	} `json:"spec"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

func (s *Site) readDrainVolumeBinding(ctx context.Context, budget *observationBudget, key drainClaimKey) (drainClaimCheck, error) {
	unverified := drainClaimCheck{reason: "persistent_volume_binding_unverified"}
	var claim drainClaimDocument
	path := "/api/v1/namespaces/" + key.namespace + "/persistentvolumeclaims/" + key.name
	if err := s.get(ctx, path, nil, maxPageBytes, budget, &claim); err != nil {
		return drainVolumeReadFailure(err)
	}
	if claim.Version != "v1" || claim.Kind != "PersistentVolumeClaim" || !claim.Metadata.valid(key.namespace, key.name) ||
		claim.Status.Phase != "Bound" || !provider.ValidWorkloadName(claim.Spec.VolumeName) {
		return unverified, nil
	}
	var volume drainVolumeDocument
	if err := s.get(ctx, "/api/v1/persistentvolumes/"+claim.Spec.VolumeName, nil, maxPageBytes, budget, &volume); err != nil {
		return drainVolumeReadFailure(err)
	}
	ref := volume.Spec.ClaimRef
	if volume.Version != "v1" || volume.Kind != "PersistentVolume" || !volume.Metadata.valid("", claim.Spec.VolumeName) ||
		volume.Status.Phase != "Bound" || ref == nil || ref.Namespace != key.namespace || ref.Name != key.name || ref.UID != claim.Metadata.UID {
		return unverified, nil
	}
	if drainVolumeFieldPresent(volume.Spec.Local) || drainVolumeFieldPresent(volume.Spec.HostPath) || drainVolumeFieldPresent(volume.Spec.Affinity) {
		return drainClaimCheck{reason: "persistent_volume_node_bound"}, nil
	}
	portable := volume.Spec.NFS != nil && volume.Spec.NFS.Server != "" && strings.HasPrefix(volume.Spec.NFS.Path, "/")
	if volume.Spec.CSI != nil {
		portable = volume.Spec.NFS == nil && volume.Spec.CSI.Handle != "" && slices.Contains(s.config.DrainPortableCSIDrivers, volume.Spec.CSI.Driver)
	}
	if !portable {
		return drainClaimCheck{reason: "persistent_volume_portability_unverified"}, nil
	}
	return drainClaimCheck{binding: drainVolumeBinding{
		ClaimUID: claim.Metadata.UID, ClaimVersion: claim.Metadata.ResourceVersion,
		VolumeUID: volume.Metadata.UID, VolumeVersion: volume.Metadata.ResourceVersion,
	}}, nil
}

func (m drainVolumeMeta) valid(namespace, name string) bool {
	return m.Namespace == namespace && m.Name == name && m.DeletionTimestamp == "" &&
		provider.ValidWorkloadUID(m.UID) && validResourceVersion(m.ResourceVersion)
}

func drainVolumeFieldPresent(value json.RawMessage) bool {
	return len(value) != 0 && !bytes.Equal(value, []byte("null"))
}

func drainVolumeReadFailure(err error) (drainClaimCheck, error) {
	var failure *provider.Failure
	if errors.As(err, &failure) && (failure.HTTPStatus == http.StatusNotFound || failure.HTTPStatus == http.StatusForbidden ||
		failure.HTTPStatus == http.StatusUnauthorized) {
		return drainClaimCheck{reason: "persistent_volume_binding_unverified"}, nil
	}
	return drainClaimCheck{}, err
}
