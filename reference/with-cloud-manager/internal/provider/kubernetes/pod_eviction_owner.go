package kubernetes

import (
	"context"

	"with-cloud-manager/internal/provider"
)

func (c *PodEvictionClient) checkPodOwner(ctx context.Context, namespace string, owner drainOwnerReference) error {
	var prefix, resource string
	switch owner.APIVersion + "/" + owner.Kind {
	case "v1/ReplicationController":
		prefix, resource = "/api/v1", "replicationcontrollers"
	case "apps/v1/ReplicaSet":
		prefix, resource = "/apis/apps/v1", "replicasets"
	case "apps/v1/StatefulSet":
		prefix, resource = "/apis/apps/v1", "statefulsets"
	case "batch/v1/Job":
		prefix, resource = "/apis/batch/v1", "jobs"
	default:
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	var object struct {
		typeMeta
		Metadata struct {
			objectMeta
			DeletionTimestamp string `json:"deletionTimestamp"`
		} `json:"metadata"`
	}
	path := prefix + "/namespaces/" + namespace + "/" + resource + "/" + owner.Name
	if err := c.reader.get(ctx, path, nil, maxPageBytes, nil, &object); err != nil {
		if provider.IsFailure(err, provider.Absent) {
			return &provider.Failure{Kind: provider.PreconditionFailed}
		}
		return err
	}
	if object.Kind != owner.Kind || object.Version != owner.APIVersion ||
		object.Metadata.Namespace != namespace || object.Metadata.Name != owner.Name || object.Metadata.UID != owner.UID ||
		object.Metadata.DeletionTimestamp != "" {
		return &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return nil
}
