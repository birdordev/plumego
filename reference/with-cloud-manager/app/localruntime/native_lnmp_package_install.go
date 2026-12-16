package localruntime

import (
	"context"
	"encoding/json"

	"with-cloud-manager/app/delivery"
)

const nativeLNMPPackageKind = "site-native-lnmp-package-install"
const nativeLNMPPackageNotDispatched = "lnmp_package_not_dispatched"

func (p OperationPlan) nativeLNMPPackagePlan() (delivery.NativeLNMPPackagePlan, bool) {
	var summary delivery.NativeLNMPPackagePlan
	if p.Kind != nativeLNMPPackageKind || p.Action != "install" || p.Target != "lnmp" ||
		p.Version != "" || p.Resource != "" || p.Origin != "" || p.Source != "" || p.Size != 0 || p.BaselineSHA256 != "" ||
		len(p.Manifest) > 64<<10 || json.Unmarshal([]byte(p.Manifest), &summary) != nil || !summary.Valid() {
		return summary, false
	}
	target, err := summary.Target()
	canonical, marshalErr := json.Marshal(summary)
	return summary, err == nil && marshalErr == nil && string(canonical) == p.Manifest &&
		p.SHA256 == summary.SHA256 && p.ArtifactSHA256 == target.HostSHA256 && p.Generation == target.Generation
}

func nativeLNMPPackageOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool, error) {
	summary, ok := op.Plan.nativeLNMPPackagePlan()
	if !ok || cfg.NativeLNMPPackageProfile == "" {
		return "", false, operationError("lnmp_package_plan", ErrConflict)
	}
	if !execute {
		if op.WriteAuthorizedAt == nil {
			return nativeLNMPPackageNotDispatched, false, nil
		}
		if err := delivery.ObserveNativeLNMPPackagePlan(ctx, cfg.NativeLNMPPackageProfile, summary); err != nil {
			return "", false, operationError("lnmp_package_observe", err)
		}
		return "installed", false, nil
	}
	dispatched, err := delivery.ExecuteNativeLNMPPackagePlan(ctx, cfg.NativeLNMPPackageProfile, summary, authorize)
	if err != nil {
		return "", dispatched, operationError("lnmp_package_install", err)
	}
	return "installed", dispatched, nil
}
