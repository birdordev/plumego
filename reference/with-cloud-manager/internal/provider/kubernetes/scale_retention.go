package kubernetes

import (
	"context"
	"strings"

	"with-cloud-manager/internal/provider"
)

type statefulSetRetention struct {
	typeMeta
	Metadata objectMeta `json:"metadata"`
	Spec     *struct {
		Retention *struct {
			WhenScaled string `json:"whenScaled"`
		} `json:"persistentVolumeClaimRetentionPolicy"`
	} `json:"spec"`
}

func (c *Client) checkStatefulSetVolumeRetention(ctx context.Context, scalePath string, scale objectMeta) error {
	var workload statefulSetRetention
	if err := c.get(ctx, strings.TrimSuffix(scalePath, "/scale"), nil, maxPageBytes, nil, &workload); err != nil {
		return err
	}
	if workload.Version != "apps/v1" || workload.Kind != "StatefulSet" || workload.Spec == nil ||
		workload.Metadata.Name != scale.Name || workload.Metadata.Namespace != scale.Namespace {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	if workload.Metadata.UID != scale.UID || workload.Metadata.ResourceVersion != scale.ResourceVersion {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if policy := workload.Spec.Retention; policy != nil && policy.WhenScaled != "" && policy.WhenScaled != "Retain" {
		return &provider.Failure{Kind: provider.WorkloadScaleVolumeRetentionUnsafe}
	}
	return nil
}
