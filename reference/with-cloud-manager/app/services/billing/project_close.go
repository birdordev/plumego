package billingservice

import (
	"context"
	"errors"
	"time"

	"with-cloud-manager/internal/billing"
)

var ErrProjectCloseBusy = errors.New("online billing close capacity is busy")

const ProjectCloseManifestLimit = 1 << 20

type ProjectCloseEvidence struct {
	billing.ProjectCloseReport
	ManifestSHA256 string `json:"manifest_sha256"`
}

type ProjectCloseVerifier struct {
	store billing.Store
	slots chan struct{}
}

func NewProjectCloseVerifier(store billing.Store) ProjectCloseVerifier {
	return ProjectCloseVerifier{store: store, slots: make(chan struct{}, 1)}
}

func (v ProjectCloseVerifier) Verify(ctx context.Context, token string, manifest billing.ProjectCloseManifest) (billing.ProjectCloseReport, error) {
	select {
	case v.slots <- struct{}{}:
		defer func() { <-v.slots }()
	default:
		return billing.ProjectCloseReport{}, ErrProjectCloseBusy
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return v.store.VerifyProjectCloseAsAdmin(ctx, token, manifest)
}
