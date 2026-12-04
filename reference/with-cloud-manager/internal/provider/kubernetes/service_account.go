package kubernetes

import (
	"context"
	"net/http"

	"with-cloud-manager/internal/provider"
)

const selfSubjectReviewPath = "/apis/authentication.k8s.io/v1/selfsubjectreviews"
const selfSubjectReviewVersion = "authentication.k8s.io/v1"

// ServiceAccountBinding 固定 API Server 识别的 ServiceAccount 名称和对象 UID。
type ServiceAccountBinding struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
}

func (b ServiceAccountBinding) valid() bool {
	return provider.ValidWorkloadNamespace(b.Namespace) && provider.ValidWorkloadName(b.Name) && provider.ValidWorkloadUID(b.UID)
}

func (b ServiceAccountBinding) username() string {
	return "system:serviceaccount:" + b.Namespace + ":" + b.Name
}

func (c *Client) checkServiceAccount(ctx context.Context, expected ServiceAccountBinding) error {
	const request = `{"apiVersion":"` + selfSubjectReviewVersion + `","kind":"SelfSubjectReview"}`
	resp, err := c.sendKubernetesJSON(ctx, http.MethodPost, selfSubjectReviewPath, nil, []byte(request), "application/json", http.StatusCreated, http.StatusOK)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	var review struct {
		typeMeta
		Status struct {
			UserInfo struct {
				Username string `json:"username"`
				UID      string `json:"uid"`
			} `json:"userInfo"`
		} `json:"status"`
	}
	if err := decodeKubernetesJSON(resp.Body, 32<<10, &review); err != nil {
		return err
	}
	user := review.Status.UserInfo
	if review.Version != selfSubjectReviewVersion || review.Kind != "SelfSubjectReview" || user.Username != expected.username() || user.UID != expected.UID {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	return nil
}
