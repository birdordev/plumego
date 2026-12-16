package localruntime

import (
	"context"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
)

const nativeLNMPDatabaseKind = "site-native-lnmp-database-init"
const nativeLNMPDatabaseNotDispatched = "lnmp_database_not_dispatched"

func (p OperationPlan) nativeLNMPDatabasePlan() (delivery.NativeLNMPDatabasePlan, bool) {
	var summary delivery.NativeLNMPDatabasePlan
	if p.Kind != nativeLNMPDatabaseKind || p.Action != "initialize" ||
		p.Version != "" || p.Resource != "" || p.Origin != "" || p.Source != "" || p.Size != 0 || p.BaselineSHA256 != "" ||
		len(p.Manifest) > 2048 || json.Unmarshal([]byte(p.Manifest), &summary) != nil || !summary.Valid() {
		return summary, false
	}
	canonical, err := json.Marshal(summary)
	return summary, err == nil && string(canonical) == p.Manifest && p.Target == summary.Site &&
		p.SHA256 == summary.SHA256 && p.ArtifactSHA256 == summary.TargetSHA256 && p.Generation == summary.SHA256
}

func (p OperationPlan) acceptsNativeLNMPDatabaseEvidence(r OperationReceipt) bool {
	proof := r.NativeLNMPDatabase
	if p.Kind != nativeLNMPDatabaseKind || r.Status != operationSucceeded {
		return proof == nil
	}
	return proof != nil && proof.Version == 1 && validLabel.MatchString(proof.Operation) &&
		proof.PlanSHA256 == p.SHA256 && validSHA(proof.DirectorySHA256) && validSHA(proof.MySQLServerSHA256)
}

func nativeLNMPDatabaseOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool,
	authorize operationGate,
) (string, bool, *delivery.NativeLNMPDatabaseEvidence, error) {
	summary, ok := op.Plan.nativeLNMPDatabasePlan()
	if !ok {
		return "", false, nil, operationError("lnmp_database_plan", ErrInvalid)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return nativeLNMPDatabaseNotDispatched, false, nil, nil
	}
	targets, paths, catalogErr := describeNativeLNMPDatabaseCatalog(ctx, cfg)
	path := paths[summary.TargetSHA256]
	// 只读观察由交付层结合本地回执重算原审批摘要，写入必须匹配最新目录。
	if path == "" || (execute && targets[summary.TargetSHA256].NativeLNMPDatabasePlan != summary) {
		return "", false, nil, operationError("lnmp_database_target", errors.Join(ErrConflict, catalogErr))
	}
	if !execute {
		proof, err := delivery.ObserveNativeLNMPDatabase(ctx, path, op.ID, summary.SHA256)
		if err != nil {
			return "", false, nil, operationError("lnmp_database_observe", errors.Join(err, catalogErr))
		}
		return "initialized", false, &proof, catalogErr
	}
	proof, dispatched, err := delivery.ExecuteNativeLNMPDatabase(ctx, path, op.ID, summary, authorize)
	if err != nil {
		return "", dispatched, nil, operationError("lnmp_database_init", errors.Join(err, catalogErr))
	}
	return "initialized", dispatched, &proof, catalogErr
}
