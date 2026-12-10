package fleet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

type InstallSpec struct {
	Deployment string    `json:"deployment"`
	State      string    `json:"state"`
	ExpiresAt  time.Time `json:"expires_at"`
	Node       Node      `json:"node"`
	OSID       string    `json:"os_id"`
	OSVersion  string    `json:"os_version"`
}

func (c Cloud) InstallSpec(ctx context.Context, plan Plan, node Node, deployment string) (InstallSpec, error) {
	spec := InstallSpec{Deployment: deployment, Node: node, OSID: plan.OSID, OSVersion: plan.OSVersion}
	if node.PXE == nil || !models.ValidRequestSegment(deployment) {
		return spec, errors.New("an approved PXE node and deployment ID are required")
	}
	var current operations.BareMetalDeployment
	target := c.project.JoinPath("bare-metal", "deployments", deployment)
	if err := c.request(ctx, projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}, nil, &current); err != nil {
		return spec, err
	}
	if current.ID != deployment || current.Account != node.Account || current.Site != plan.Site ||
		current.SystemID != node.SystemID || current.ImageSHA256 != node.PXE.ImageSHA256 ||
		current.Installer != node.PXE.Installer || current.StageOperation == "" || current.BootOperation == "" {
		return spec, errors.New("installation deployment does not match the approved target")
	}
	spec.ExpiresAt, spec.State = current.ExpiresAt, current.State
	if current.State != "installed" && (current.State != "pending" || !current.ExpiresAt.After(time.Now())) {
		return spec, errors.New("installation deployment is no longer active")
	}
	return spec, nil
}

type InstallConfirmation struct {
	InstallSpec
	Evidence       json.RawMessage `json:"evidence,omitempty"`
	EvidenceSHA256 string          `json:"evidence_sha256,omitempty"`
}

func (s Station) ConfirmInstallation(ctx context.Context, c Cloud, node Node, deployment, imagePath string) (InstallConfirmation, error) {
	spec, err := c.InstallSpec(ctx, s.Plan, node, deployment)
	answer := InstallConfirmation{InstallSpec: spec}
	if err != nil {
		return answer, err
	}
	if err := verifyMedia(ctx, imagePath, node.PXE.ImageSHA256); err != nil {
		return answer, err
	}
	arch, err := s.CheckHost(ctx, node)
	if err != nil {
		return answer, err
	}
	evidence, err := json.Marshal(struct {
		PlanSHA256   string `json:"plan_sha256"`
		Node         Node   `json:"node"`
		Deployment   string `json:"deployment"`
		Architecture string `json:"architecture"`
	}{s.Plan.digest(), node, deployment, arch})
	if err != nil {
		return answer, err
	}
	answer.Evidence, answer.EvidenceSHA256 = evidence, digest(evidence)
	var recorded operations.BareMetalDeployment
	result := operations.BareMetalDeploymentReceipt{
		SystemID: node.SystemID, ImageSHA256: node.PXE.ImageSHA256, Result: "installed", EvidenceSHA256: answer.EvidenceSHA256,
	}
	err = c.request(ctx, projecthttp.Request{
		Target: c.project.JoinPath("bare-metal", "deployments", deployment, "receipt"), Method: http.MethodPost, Status: http.StatusOK,
	}, result, &recorded)
	if err != nil {
		return answer, err
	}
	if recorded.ID != deployment || recorded.State != "installed" || recorded.EvidenceSHA256 != result.EvidenceSHA256 ||
		recorded.RecordedAt == nil || recorded.SystemID != node.SystemID || recorded.ImageSHA256 != result.ImageSHA256 {
		return answer, errors.New("installation receipt readback mismatch")
	}
	answer.State = recorded.State
	return answer, nil
}

func verifyMedia(ctx context.Context, path, expected string) error {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("installer must reference the approved regular media file")
	}
	image, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = image.Close() }()
	opened, err := image.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return errors.New("installer must reference the approved regular media file")
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, contextInput{ctx, image}); err != nil {
		return err
	}
	if hex.EncodeToString(sum.Sum(nil)) != expected {
		return errors.New("installer media SHA-256 mismatch")
	}
	return nil
}

type contextInput struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextInput) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
