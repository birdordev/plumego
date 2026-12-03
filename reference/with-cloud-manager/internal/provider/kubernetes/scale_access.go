package kubernetes

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"with-cloud-manager/internal/provider"
)

const scaleAccessReviewVersion = "authorization.k8s.io/v1"
const scaleAccessReviewKind = "SelfSubjectAccessReview"
const scaleAccessReviewPath = "/apis/" + scaleAccessReviewVersion + "/selfsubjectaccessreviews"

type scaleAccessAttributes struct {
	Namespace   string `json:"namespace"`
	Group       string `json:"group"`
	Version     string `json:"version"`
	Resource    string `json:"resource"`
	Subresource string `json:"subresource"`
	Name        string `json:"name"`
	Verb        string `json:"verb"`
}

type scaleAccessReview struct {
	typeMeta
	Spec struct {
		Attributes scaleAccessAttributes `json:"resourceAttributes"`
	} `json:"spec"`
	Status *struct {
		Allowed         *bool  `json:"allowed"`
		Denied          bool   `json:"denied"`
		EvaluationError string `json:"evaluationError"`
	} `json:"status,omitempty"`
}

// CheckWorkloadScaleAccess 核对现有状态和精确的更新权限，保持副本数。
func (c *ScaleClient) CheckWorkloadScaleAccess(ctx context.Context, change provider.WorkloadScaleChange, expectedGitVersion string) (check, gitVersion string, err error) {
	if _, _, err := c.checkManualScale(ctx, change); err != nil {
		return "live_target", "", err
	}
	if expectedGitVersion != "" {
		if _, err := c.reader.matchWorkloadGitVersion(ctx, expectedGitVersion); err != nil {
			return "cluster_version", "", err
		}
	}
	for _, source := range workloadCollections {
		if source.kind == change.Kind {
			group, version, _ := strings.Cut(source.version, "/")
			err := c.writer.checkScaleUpdate(ctx, scaleAccessAttributes{
				Namespace: change.Namespace, Group: group, Version: version, Resource: source.resource,
				Subresource: "scale", Name: change.Name, Verb: "update",
			})
			if err != nil || expectedGitVersion == "" {
				return "update_authorization", "", err
			}
			if err := c.reader.checkIdentity(ctx); err != nil {
				return "cluster_version", "", err
			}
			gitVersion, err := c.reader.matchWorkloadGitVersion(ctx, expectedGitVersion)
			if err != nil {
				return "cluster_version", "", err
			}
			return "update_authorization", gitVersion, nil
		}
	}
	return "live_target", "", &provider.Failure{Kind: provider.Unsupported}
}

func (c *Client) checkScaleUpdate(ctx context.Context, attributes scaleAccessAttributes) error {
	request := scaleAccessReview{typeMeta: typeMeta{Version: scaleAccessReviewVersion, Kind: scaleAccessReviewKind}}
	request.Spec.Attributes = attributes
	body, err := json.Marshal(request)
	if err != nil {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	resp, err := c.sendJSONExpect(ctx, http.MethodPost, scaleAccessReviewPath, nil, body, http.StatusCreated)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	var result scaleAccessReview
	if err := decodeKubernetesJSON(resp.Body, 64<<10, &result); err != nil {
		return err
	}
	if result.typeMeta != request.typeMeta || result.Spec != request.Spec || result.Status == nil || result.Status.Allowed == nil ||
		result.Status.EvaluationError != "" || (*result.Status.Allowed && result.Status.Denied) {
		return &provider.Failure{Kind: provider.InvalidResponse}
	}
	if !*result.Status.Allowed {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	return nil
}
