package fleet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

type InstallSpec struct {
	Deployment     string    `json:"deployment"`
	State          string    `json:"state"`
	ExpiresAt      time.Time `json:"expires_at"`
	Node           Node      `json:"node"`
	OSID           string    `json:"os_id"`
	OSVersion      string    `json:"os_version"`
	StageOperation string    `json:"stage_operation,omitempty"`
	BootOperation  string    `json:"boot_operation,omitempty"`
}

func (c Cloud) InstallSpec(ctx context.Context, plan Plan, node Node, deployment string) (InstallSpec, error) {
	spec, _, err := c.loadInstallSpec(ctx, plan, node, deployment)
	return spec, err
}

func (c Cloud) loadInstallSpec(ctx context.Context, plan Plan, node Node, deployment string) (InstallSpec, operations.BareMetalDeployment, error) {
	spec := InstallSpec{Deployment: deployment, Node: node, OSID: plan.OSID, OSVersion: plan.OSVersion}
	var current operations.BareMetalDeployment
	if c.project == nil || node.PXE == nil || !models.ValidRequestSegment(deployment) {
		return spec, current, errors.New("a project, approved PXE node and deployment ID are required")
	}
	target := c.project.JoinPath("bare-metal", "deployments", deployment)
	if err := c.request(ctx, projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}, nil, &current); err != nil {
		return spec, current, err
	}
	if !matchesInstallationTarget(plan, spec, current) {
		return spec, current, errors.New("installation deployment does not match the approved target")
	}
	spec.ExpiresAt, spec.State = current.ExpiresAt, current.State
	spec.StageOperation, spec.BootOperation = current.StageOperation, current.BootOperation
	if current.State != "installed" && (current.State != "pending" || !current.ExpiresAt.After(time.Now())) {
		return spec, current, errors.New("installation deployment is no longer active")
	}
	return spec, current, nil
}

func matchesInstallationTarget(plan Plan, expected InstallSpec, actual operations.BareMetalDeployment) bool {
	n := expected.Node
	return n.PXE != nil && actual.ID == expected.Deployment && actual.Account == n.Account && actual.Site == plan.Site &&
		actual.SystemID == n.SystemID && actual.ImageSHA256 == n.PXE.ImageSHA256 && actual.Installer == n.PXE.Installer &&
		models.ValidRequestSegment(actual.StageOperation) && models.ValidRequestSegment(actual.BootOperation) &&
		actual.StageOperation != actual.BootOperation && !actual.CreatedAt.IsZero() && actual.ExpiresAt.After(actual.CreatedAt)
}

type InstallConfirmation struct {
	InstallSpec
	Evidence       json.RawMessage `json:"evidence,omitempty"`
	EvidenceSHA256 string          `json:"evidence_sha256,omitempty"`
	RecordedAt     *time.Time      `json:"recorded_at,omitempty"`
	ReceiptSource  string          `json:"receipt_source,omitempty"`
}

type installationEvidence struct {
	PlanSHA256   string `json:"plan_sha256"`
	Node         Node   `json:"node"`
	Deployment   string `json:"deployment"`
	Architecture string `json:"architecture"`
}

func (s Station) ConfirmInstallation(ctx context.Context, c Cloud, node Node, deployment, imagePath string) (InstallConfirmation, error) {
	return s.confirmInstallation(ctx, c, node, deployment, imagePath, "")
}

func (s Station) ConfirmInstallationWithRecord(ctx context.Context, c Cloud, node Node, deployment, imagePath, attemptPath string) (InstallConfirmation, error) {
	if attemptPath == "" {
		return InstallConfirmation{}, errors.New("installation attempt record path is required")
	}
	return s.confirmInstallation(ctx, c, node, deployment, imagePath, attemptPath)
}

func (s Station) confirmInstallation(ctx context.Context, c Cloud, node Node, deployment, imagePath, attemptPath string) (InstallConfirmation, error) {
	spec, current, err := c.loadInstallSpec(ctx, s.Plan, node, deployment)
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
	evidence, err := json.Marshal(installationEvidence{s.Plan.digest(), node, deployment, arch})
	if err != nil {
		return answer, err
	}
	answer.Evidence, answer.EvidenceSHA256 = evidence, digest(evidence)
	if attemptPath != "" {
		if err := saveInstallationAttempt(attemptPath, answer); err != nil {
			return answer, fmt.Errorf("record installation attempt before submission: %w", err)
		}
	}
	if current.State == "installed" {
		return confirmRecordedInstallation(s.Plan, answer, current, "readback")
	}
	var recorded operations.BareMetalDeployment
	result := operations.BareMetalDeploymentReceipt{
		SystemID: node.SystemID, ImageSHA256: node.PXE.ImageSHA256, Result: "installed", EvidenceSHA256: answer.EvidenceSHA256,
	}
	err = c.request(ctx, projecthttp.Request{
		Target: c.project.JoinPath("bare-metal", "deployments", deployment, "receipt"), Method: http.MethodPost, Status: http.StatusOK,
	}, result, &recorded)
	if err == nil {
		return confirmRecordedInstallation(s.Plan, answer, recorded, "submission")
	}
	submissionErr := fmt.Errorf("submit installation receipt: %w", err)
	var rejected *projecthttp.StatusError
	if ctx.Err() != nil || (errors.As(err, &rejected) && rejected.Status < http.StatusInternalServerError &&
		rejected.Status != http.StatusRequestTimeout) {
		return answer, submissionErr
	}
	reconciled, err := c.readbackInstallation(ctx, s.Plan, answer)
	if err != nil {
		return reconciled, errors.Join(submissionErr, fmt.Errorf("read back installation receipt: %w", err))
	}
	return reconciled, nil
}

func confirmRecordedInstallation(plan Plan, answer InstallConfirmation, recorded operations.BareMetalDeployment, source string) (InstallConfirmation, error) {
	if !matchesInstallationTarget(plan, answer.InstallSpec, recorded) ||
		!recorded.ExpiresAt.Equal(answer.ExpiresAt) ||
		(answer.StageOperation != "" && recorded.StageOperation != answer.StageOperation) ||
		(answer.BootOperation != "" && recorded.BootOperation != answer.BootOperation) ||
		recorded.State != "installed" || recorded.EvidenceSHA256 != answer.EvidenceSHA256 ||
		recorded.RecordedAt == nil || recorded.RecordedAt.Before(recorded.CreatedAt) || !recorded.RecordedAt.Before(recorded.ExpiresAt) {
		return answer, errors.New("installation receipt readback mismatch")
	}
	answer.State, answer.RecordedAt, answer.ReceiptSource = recorded.State, recorded.RecordedAt, source
	answer.StageOperation, answer.BootOperation = recorded.StageOperation, recorded.BootOperation
	return answer, nil
}

func verifyMedia(ctx context.Context, path, expected string) (retErr error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("installer must reference the approved regular media file")
	}
	image, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, image.Close()) }()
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
