package localruntime

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
)

const nativeLNMPProvisionKind = "site-native-lnmp-provision"
const nativeLNMPProvisionNotDispatched = "lnmp_provision_not_dispatched"

func (p OperationPlan) nativeLNMPProvisionPending(state string) bool {
	return p.Kind == nativeLNMPProvisionKind && (state == "lnmp_provision_packages" || state == "lnmp_provision_database" ||
		state == "lnmp_provision_bundle" || state == "lnmp_provision_release")
}

func (p OperationPlan) nativeLNMPProvisionPlan() (delivery.NativeLNMPProvisionPlan, bool) {
	var summary delivery.NativeLNMPProvisionPlan
	if p.Kind != nativeLNMPProvisionKind || p.Action != "provision" ||
		p.Resource != "" || p.Origin != "" || p.Source != "" || p.Size != 0 || p.BaselineSHA256 != "" ||
		len(p.Manifest) > 64<<10 || json.Unmarshal([]byte(p.Manifest), &summary) != nil || !summary.Valid() {
		return summary, false
	}
	target, err := summary.Target()
	if err != nil {
		return summary, false
	}
	canonical, err := json.Marshal(summary)
	return summary, err == nil && string(canonical) == p.Manifest && p.Target == summary.Site && p.Version == summary.Version &&
		p.SHA256 == summary.SHA256 && p.ArtifactSHA256 == target.Identity && p.Generation == target.Generation
}

func nativeLNMPProvisionOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool,
	authorize operationGate,
) (string, bool, *delivery.NativeLNMPProvisionEvidence, error) {
	summary, valid := op.Plan.nativeLNMPProvisionPlan()
	if !valid {
		return "", false, nil, operationError("lnmp_provision_plan", ErrInvalid)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return nativeLNMPProvisionNotDispatched, false, nil, nil
	}
	targets, paths, catalogErr := describeNativeLNMPProvisionCatalog(ctx, cfg)
	path := paths[op.Plan.ArtifactSHA256]
	if path == "" || targets[op.Plan.ArtifactSHA256].Generation != op.Plan.Generation {
		return "", false, nil, operationError("lnmp_provision_target", errors.Join(ErrConflict, catalogErr))
	}
	var result delivery.NativeLNMPProvisionResult
	var dispatched bool
	var err error
	if execute {
		result, err = delivery.ExecuteNativeLNMPProvision(ctx, path, op.ID, summary, func(ctx context.Context) error {
			if err := authorize(ctx); err != nil {
				return err
			}
			dispatched = true
			return nil
		})
	} else {
		result, err = delivery.ObserveNativeLNMPProvision(ctx, path, op.ID, summary)
	}
	if result.Phase != "active" || result.Database == nil || result.Release == nil {
		state := "lnmp_provision_" + result.Phase
		return state, dispatched, nil, operationError(state, errors.Join(ErrConflict, err, catalogErr))
	}
	proof := delivery.NativeLNMPProvisionEvidence{Database: *result.Database, Release: *result.Release}
	if !summary.AcceptsEvidence(op.ID, proof) {
		return "", dispatched, nil, operationError("lnmp_provision_evidence", errors.Join(ErrConflict, err, catalogErr))
	}
	return "active", dispatched, &proof, errors.Join(err, catalogErr)
}
