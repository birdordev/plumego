package kubernetes

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"

	"with-cloud-manager/internal/provider"
)

var releaseImage = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*@sha256:[0-9a-f]{64}$`)

func ValidReleaseImage(value string) bool {
	return len(value) <= 512 && releaseImage.MatchString(value)
}

const releaseOperationAnnotation = "cloud-manager.plumego.io/release-operation"

type DeploymentTarget struct {
	Namespace string
	Name      string
	Container string
}

func (target DeploymentTarget) Valid() bool {
	return provider.ValidWorkloadNamespace(target.Namespace) &&
		provider.ValidWorkloadName(target.Name) && provider.ValidWorkloadNamespace(target.Container)
}

func (target DeploymentTarget) path() string {
	return workloadObjectPath(provider.WorkloadScaleTarget{Namespace: target.Namespace, Name: target.Name, Kind: "Deployment"})
}

type DeploymentReleaseState struct {
	UID       string
	Image     string
	Operation string
	Ready     bool
}

type releaseDeployment struct {
	workloadObject
	Metadata struct {
		objectMeta
		DeletionTimestamp *string `json:"deletionTimestamp"`
	} `json:"metadata"`
	Spec struct {
		Template struct {
			Metadata struct {
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
			Spec struct {
				Containers []struct {
					Name  string `json:"name"`
					Image string `json:"image"`
				} `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
}

func (c *Client) ReadDeploymentRelease(ctx context.Context, target DeploymentTarget) (DeploymentReleaseState, error) {
	deployment, index, err := c.releaseDeployment(ctx, target)
	if err != nil {
		return DeploymentReleaseState{}, err
	}
	return DeploymentReleaseState{
		UID: deployment.Metadata.UID, Image: deployment.Spec.Template.Spec.Containers[index].Image,
		Operation: deployment.Spec.Template.Metadata.Annotations[releaseOperationAnnotation],
		Ready:     deployment.deploymentRolloutState() == provider.WorkloadRolloutComplete,
	}, nil
}

func (c *Client) releaseDeployment(ctx context.Context, target DeploymentTarget) (releaseDeployment, int, error) {
	var deployment releaseDeployment
	if !target.Valid() || !slices.Contains(c.config.Namespaces, target.Namespace) {
		return deployment, 0, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := c.checkIdentity(ctx); err != nil {
		return deployment, 0, err
	}
	var raw json.RawMessage
	if err := c.get(ctx, target.path(), nil, maxPageBytes, nil, &raw); err != nil {
		return deployment, 0, err
	}
	if json.Unmarshal(raw, &deployment) != nil || json.Unmarshal(raw, &deployment.workloadObject) != nil ||
		deployment.Version != "apps/v1" || deployment.Kind != "Deployment" ||
		deployment.Metadata.Namespace != target.Namespace || deployment.Metadata.Name != target.Name ||
		!provider.ValidWorkloadUID(deployment.Metadata.UID) || !validResourceVersion(deployment.Metadata.ResourceVersion) ||
		deployment.Metadata.DeletionTimestamp != nil ||
		deployment.workloadObject.Spec.Paused || deployment.workloadObject.Spec.Replicas == nil ||
		*deployment.workloadObject.Spec.Replicas <= 0 {
		return deployment, 0, &provider.Failure{Kind: provider.InvalidResponse}
	}
	containers := deployment.Spec.Template.Spec.Containers
	index := -1
	for i, container := range containers {
		if container.Name != target.Container {
			continue
		}
		if index != -1 || container.Image == "" || len(container.Image) > 512 {
			return deployment, 0, &provider.Failure{Kind: provider.InvalidResponse}
		}
		index = i
	}
	if index == -1 {
		return deployment, 0, &provider.Failure{Kind: provider.Absent}
	}
	if err := c.checkIdentity(ctx); err != nil {
		return deployment, 0, err
	}
	return deployment, index, nil
}

type releasePatch struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value"`
}

func (c *Client) PrepareDeploymentRelease(ctx context.Context, target DeploymentTarget, uid, previousImage, image, operation string) (func(context.Context) error, error) {
	deployment, index, err := c.releaseDeployment(ctx, target)
	if err != nil {
		return nil, err
	}
	if deployment.Metadata.UID != uid || deployment.Spec.Template.Spec.Containers[index].Image != previousImage ||
		!provider.ValidWorkloadUID(operation) || !ValidReleaseImage(image) {
		return nil, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	container := "/spec/template/spec/containers/" + strconv.Itoa(index)
	annotations := releasePatch{"add", "/spec/template/metadata/annotations/cloud-manager.plumego.io~1release-operation", operation}
	if deployment.Spec.Template.Metadata.Annotations == nil {
		annotations = releasePatch{"add", "/spec/template/metadata/annotations", map[string]string{releaseOperationAnnotation: operation}}
	}
	patch, err := json.Marshal([]releasePatch{
		{"test", "/metadata/uid", uid},
		{"test", "/metadata/resourceVersion", deployment.Metadata.ResourceVersion},
		{"test", container + "/name", target.Container},
		{"test", container + "/image", previousImage},
		{"replace", container + "/image", image},
		annotations,
	})
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) error {
		if err := c.checkIdentity(ctx); err != nil {
			return err
		}
		response, err := c.sendKubernetesJSON(ctx, http.MethodPatch, target.path(), nil, patch, "application/json-patch+json", http.StatusOK)
		if err != nil {
			return err
		}
		defer func() { _ = response.Body.Close() }()
		return nil
	}, nil
}
