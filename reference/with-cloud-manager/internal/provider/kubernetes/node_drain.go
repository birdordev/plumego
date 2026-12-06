package kubernetes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"with-cloud-manager/internal/provider"
)

const maxDrainPods = 512

type drainOwnerReference struct {
	UID        string `json:"uid"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	APIVersion string `json:"apiVersion"`
	Controller bool   `json:"controller"`
}

type drainPod struct {
	typeMeta
	Metadata struct {
		objectMeta
		DeletionTimestamp string            `json:"deletionTimestamp"`
		Labels            map[string]string `json:"labels"`
		Annotations       struct {
			Mirror string `json:"kubernetes.io/config.mirror"`
		} `json:"annotations"`
		OwnerReferences []drainOwnerReference `json:"ownerReferences"`
	} `json:"metadata"`
	Spec struct {
		NodeName string           `json:"nodeName"`
		Volumes  []drainPodVolume `json:"volumes"`
	} `json:"spec"`
	Status struct {
		Phase      string `json:"phase"`
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
	} `json:"status"`
}

func (s *Site) PreviewNodeDrain(ctx context.Context, target provider.NodeDrainTarget) (provider.NodeDrainPreview, error) {
	if !target.Valid() {
		return provider.NodeDrainPreview{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	budget := newObservationBudget()
	if err := s.checkIdentity(ctx); err != nil {
		return provider.NodeDrainPreview{}, err
	}
	start, err := s.readDrainNode(ctx, budget, target)
	if err != nil {
		return provider.NodeDrainPreview{}, err
	}
	pods, err := s.readDrainPods(ctx, budget, target)
	if err != nil {
		return provider.NodeDrainPreview{}, err
	}
	preview, err := buildDrainPreview(target, start.Unschedulable, pods, s.config.Namespaces)
	if err != nil {
		return provider.NodeDrainPreview{}, err
	}
	if err := s.checkDrainStorage(ctx, budget, &preview, pods); err != nil {
		return provider.NodeDrainPreview{}, err
	}
	if err := s.applyDrainBudgets(ctx, budget, &preview, pods); err != nil {
		return provider.NodeDrainPreview{}, err
	}
	end, err := s.readDrainNode(ctx, budget, target)
	if err != nil {
		return provider.NodeDrainPreview{}, err
	}
	if start.Unschedulable != end.Unschedulable {
		return provider.NodeDrainPreview{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return provider.NodeDrainPreview{}, err
	}
	if err := bindDrainPreview(s.identity, &preview); err != nil {
		return provider.NodeDrainPreview{}, err
	}
	return preview, nil
}

func bindDrainPreview(identity string, preview *provider.NodeDrainPreview) error {
	current, err := drainPreviewFingerprint(identity, *preview)
	if err != nil {
		return err
	}
	preview.Fingerprint, preview.AfterCordonFingerprint = current, ""
	if !preview.Cordoned {
		cordoned := *preview
		cordoned.Cordoned = true
		preview.AfterCordonFingerprint, err = drainPreviewFingerprint(identity, cordoned)
	}
	return err
}

func drainPreviewFingerprint(identity string, preview provider.NodeDrainPreview) (string, error) {
	// 保留 v1 指纹输入，排除报告里的派生值。
	preview.Fingerprint, preview.AfterCordonFingerprint = "", ""
	payload, err := json.Marshal(preview)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(append([]byte("cloud-manager-node-drain-v1\x00"+identity+"\x00"), payload...))
	return hex.EncodeToString(digest[:]), nil
}

func (s *Site) readDrainPods(ctx context.Context, budget *observationBudget, target provider.NodeDrainTarget) ([]drainPod, error) {
	return readSiteCollection[drainPod](ctx, s.Client, budget, "/api/v1/pods", "v1", "PodList",
		url.Values{"fieldSelector": {"spec.nodeName=" + target.Name}}, maxDrainPods)
}

func (s *Site) readDrainNode(ctx context.Context, budget *observationBudget, target provider.NodeDrainTarget) (provider.ClusterNode, error) {
	change := provider.NodeSchedulingChange{UID: target.UID, Name: target.Name}
	var node nodeObject
	if err := s.get(ctx, nodeObjectPath(change), nil, maxPageBytes, budget, &node); err != nil {
		return provider.ClusterNode{}, err
	}
	return validateMaintenanceNode(node, change)
}

func buildDrainPreview(target provider.NodeDrainTarget, cordoned bool, pods []drainPod, namespaces []string) (provider.NodeDrainPreview, error) {
	preview := provider.NodeDrainPreview{Node: target, Cordoned: cordoned, Pods: make([]provider.NodeDrainPod, 0, len(pods))}
	byUID := make(map[string]struct{}, len(pods))
	byName := make(map[[2]string]struct{}, len(pods))
	for _, pod := range pods {
		meta := pod.Metadata
		key := [2]string{meta.Namespace, meta.Name}
		_, uidDuplicate := byUID[meta.UID]
		_, nameDuplicate := byName[key]
		if pod.Spec.NodeName != target.Name || (pod.Kind != "" && pod.Kind != "Pod") || (pod.Version != "" && pod.Version != "v1") ||
			!provider.ValidWorkloadUID(meta.UID) || !provider.ValidWorkloadNamespace(meta.Namespace) || !provider.ValidWorkloadName(meta.Name) ||
			uidDuplicate || nameDuplicate {
			return provider.NodeDrainPreview{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		byUID[meta.UID] = struct{}{}
		byName[key] = struct{}{}
		state, reason := drainPodDisposition(pod, target)
		if !slices.Contains(namespaces, meta.Namespace) {
			if state == provider.DrainSkipped {
				preview.OutsideScopeSkipped++
			} else {
				preview.OutsideScope++
			}
			continue
		}
		preview.Pods = append(preview.Pods, provider.NodeDrainPod{Namespace: meta.Namespace, Name: meta.Name, UID: meta.UID,
			Disposition: state, Reason: reason})
	}
	slices.SortFunc(preview.Pods, func(a, b provider.NodeDrainPod) int {
		if result := strings.Compare(a.Namespace, b.Namespace); result != 0 {
			return result
		}
		return strings.Compare(a.Name, b.Name)
	})
	return preview, nil
}

func drainPodDisposition(pod drainPod, target provider.NodeDrainTarget) (string, string) {
	if pod.Metadata.Annotations.Mirror != "" {
		if len(pod.Metadata.OwnerReferences) == 1 {
			owner := pod.Metadata.OwnerReferences[0]
			if owner.Controller && owner.APIVersion == "v1" && owner.Kind == "Node" && owner.UID == target.UID && owner.Name == target.Name {
				return provider.DrainSkipped, "mirror_pod"
			}
		}
		return provider.DrainBlocked, "unverified_mirror_pod"
	}
	owner, found := controllingDrainOwner(pod)
	if !found {
		return provider.DrainBlocked, "unverified_controller"
	}
	controller := owner.APIVersion + "/" + owner.Kind
	if controller == "apps/v1/DaemonSet" {
		return provider.DrainSkipped, "daemon_set"
	}
	if pod.Metadata.DeletionTimestamp != "" {
		return provider.DrainBlocked, "pod_terminating"
	}
	switch controller {
	case "v1/ReplicationController", "apps/v1/ReplicaSet", "apps/v1/StatefulSet", "batch/v1/Job":
	default:
		return provider.DrainBlocked, "unverified_controller"
	}
	for _, volume := range pod.Spec.Volumes {
		if len(volume.EmptyDir) != 0 || len(volume.HostPath) != 0 || len(volume.CSI) != 0 || len(volume.Ephemeral) != 0 {
			return provider.DrainBlocked, "local_pod_data"
		}
	}
	return provider.DrainEligible, ""
}

func controllingDrainOwner(pod drainPod) (drainOwnerReference, bool) {
	var controller drainOwnerReference
	for _, owner := range pod.Metadata.OwnerReferences {
		if !owner.Controller {
			continue
		}
		if controller.UID != "" || !provider.ValidWorkloadUID(owner.UID) || !provider.ValidWorkloadName(owner.Name) {
			return drainOwnerReference{}, false
		}
		controller = owner
	}
	return controller, controller.UID != ""
}
