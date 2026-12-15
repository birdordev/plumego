package kubernetes

import (
	"context"
	"slices"

	"with-cloud-manager/internal/provider"
)

type FilesystemClaimMount struct {
	Namespace string
	Claim     string
	ClaimUID  string
	Pod       string
	PodUID    string
	Container string
	Path      string
	ReadOnly  bool
}

// VerifyFilesystemClaimMount checks the bound claim and its mount in the running transfer pod.
func (c *Client) VerifyFilesystemClaimMount(ctx context.Context, target FilesystemClaimMount) error {
	failed := &provider.Failure{Kind: provider.PreconditionFailed}
	if !slices.Contains(c.config.Namespaces, target.Namespace) || !provider.ValidWorkloadName(target.Claim) ||
		!provider.ValidWorkloadName(target.Pod) || !provider.ValidWorkloadUID(target.PodUID) ||
		!provider.ValidWorkloadUID(target.ClaimUID) || !provider.ValidWorkloadName(target.Container) || target.Path == "" {
		return failed
	}
	if err := c.checkIdentity(ctx); err != nil {
		return err
	}
	base := "/api/v1/namespaces/" + target.Namespace
	var claim struct {
		typeMeta
		Metadata struct {
			objectMeta
			DeletionTimestamp string `json:"deletionTimestamp"`
		} `json:"metadata"`
		Spec struct {
			Mode   string `json:"volumeMode"`
			Volume string `json:"volumeName"`
		} `json:"spec"`
		Status struct {
			Phase string `json:"phase"`
		} `json:"status"`
	}
	if err := c.get(ctx, base+"/persistentvolumeclaims/"+target.Claim, nil, maxPageBytes, nil, &claim); err != nil {
		return err
	}
	if claim.Version != "v1" || claim.Kind != "PersistentVolumeClaim" || claim.Metadata.UID != target.ClaimUID ||
		claim.Metadata.Name != target.Claim || claim.Metadata.Namespace != target.Namespace || claim.Metadata.DeletionTimestamp != "" || claim.Status.Phase != "Bound" ||
		(claim.Spec.Mode != "" && claim.Spec.Mode != "Filesystem") || !provider.ValidWorkloadName(claim.Spec.Volume) {
		return failed
	}
	return c.verifyFilesystemPod(ctx, base, target)
}

func (c *Client) verifyFilesystemPod(ctx context.Context, base string, target FilesystemClaimMount) error {
	var pod struct {
		typeMeta
		Metadata struct {
			objectMeta
			DeletionTimestamp string `json:"deletionTimestamp"`
		} `json:"metadata"`
		Status struct {
			Phase string `json:"phase"`
		} `json:"status"`
		Spec struct {
			Containers []struct {
				Name   string `json:"name"`
				Mounts []struct {
					Name        string `json:"name"`
					Path        string `json:"mountPath"`
					SubPath     string `json:"subPath"`
					SubPathExpr string `json:"subPathExpr"`
					ReadOnly    bool   `json:"readOnly"`
				} `json:"volumeMounts"`
			} `json:"containers"`
			Volumes []struct {
				Name  string `json:"name"`
				Claim *struct {
					Name     string `json:"claimName"`
					ReadOnly bool   `json:"readOnly"`
				} `json:"persistentVolumeClaim"`
			} `json:"volumes"`
		} `json:"spec"`
	}
	if err := c.get(ctx, base+"/pods/"+target.Pod, nil, maxPageBytes, nil, &pod); err != nil {
		return err
	}
	if pod.Version == "v1" && pod.Kind == "Pod" && pod.Metadata.UID == target.PodUID &&
		pod.Metadata.Name == target.Pod && pod.Metadata.Namespace == target.Namespace &&
		pod.Metadata.DeletionTimestamp == "" && pod.Status.Phase == "Running" {
		for _, container := range pod.Spec.Containers {
			if container.Name != target.Container {
				continue
			}
			for _, mount := range container.Mounts {
				if mount.Path != target.Path || mount.SubPath != "" || mount.SubPathExpr != "" {
					continue
				}
				for _, volume := range pod.Spec.Volumes {
					if volume.Name == mount.Name && volume.Claim != nil && volume.Claim.Name == target.Claim &&
						(mount.ReadOnly || volume.Claim.ReadOnly) == target.ReadOnly {
						return nil
					}
				}
			}
		}
	}
	return &provider.Failure{Kind: provider.PreconditionFailed}
}
