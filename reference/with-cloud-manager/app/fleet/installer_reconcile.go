package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
)

func (c Cloud) ReconcileInstallation(ctx context.Context, plan Plan, node Node, deployment string, input io.Reader) (InstallConfirmation, error) {
	var attempt InstallConfirmation
	raw, err := projecthttp.ReadInput(input, 32<<10)
	if err != nil {
		return attempt, err
	}
	if !models.DecodeUniqueJSONObject(raw, &attempt, true) {
		return InstallConfirmation{}, errors.New("invalid installation confirmation JSON")
	}
	approved, err := plan.Select([]string{node.Name}, 1)
	if err != nil || !sameInstallationNode(approved[0], node) || !models.ValidRequestSegment(deployment) ||
		attempt.Deployment != deployment || !sameInstallationNode(attempt.Node, node) ||
		attempt.OSID != plan.OSID || attempt.OSVersion != plan.OSVersion || attempt.ExpiresAt.IsZero() ||
		(attempt.State != "pending" && attempt.State != "installed") ||
		(attempt.StageOperation == "") != (attempt.BootOperation == "") {
		return InstallConfirmation{}, errors.New("installation confirmation does not match the approved target")
	}
	var proof installationEvidence
	if !models.DecodeUniqueJSONObject(attempt.Evidence, &proof, true) ||
		proof.PlanSHA256 != plan.digest() || proof.Deployment != deployment || !sameInstallationNode(proof.Node, node) ||
		(proof.Architecture != "aarch64" && proof.Architecture != "x86_64") {
		return InstallConfirmation{}, errors.New("installation evidence does not match the approved plan")
	}
	canonical, err := json.Marshal(proof)
	if err != nil {
		return InstallConfirmation{}, err
	}
	if digest(canonical) != attempt.EvidenceSHA256 {
		return InstallConfirmation{}, errors.New("installation evidence SHA-256 mismatch")
	}
	attempt.Evidence = canonical
	attempt.RecordedAt, attempt.ReceiptSource = nil, ""
	return c.readbackInstallation(ctx, plan, attempt)
}

func (c Cloud) readbackInstallation(ctx context.Context, plan Plan, answer InstallConfirmation) (InstallConfirmation, error) {
	spec, actual, err := c.loadInstallSpec(ctx, plan, answer.Node, answer.Deployment)
	if err != nil {
		return answer, err
	}
	if spec.State == "pending" {
		return answer, errors.New("installation receipt has not been recorded")
	}
	return confirmRecordedInstallation(plan, answer, actual, "readback")
}

func sameInstallationNode(a, b Node) bool {
	if a.PXE == nil || b.PXE == nil || *a.PXE != *b.PXE {
		return false
	}
	a.PXE, b.PXE = nil, nil
	return a == b
}

func saveInstallationAttempt(path string, answer InstallConfirmation) (retErr error) {
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(file).Encode(answer); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	return parent.Sync()
}
