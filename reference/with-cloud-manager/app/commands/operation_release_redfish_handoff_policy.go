package commands

import (
	"errors"
	"fmt"
	"slices"
)

type releaseRedfishHandoffPolicy struct {
	Name                string `json:"name"`
	DeploymentCase      string `json:"deployment_case"`
	ShutdownCase        string `json:"shutdown_case"`
	ReclaimID           string `json:"reclaim_id"`
	ReclaimPolicySHA256 string `json:"reclaim_policy_sha256"`
	TargetProject       string `json:"target_project"`
}

func validReleaseRedfishHandoffs(policy operationReleasePolicy) bool {
	if len(policy.RedfishHandoffs) == 0 {
		return true
	}
	if len(policy.RedfishHandoffs) > len(policy.Cases)/3 {
		return false
	}
	byName := make(map[string]operationReleaseCase, len(policy.Cases))
	for _, c := range policy.Cases {
		byName[c.Name] = c
	}
	names, reclaims, usedCases := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, plan := range policy.RedfishHandoffs {
		deploy, shutdown := byName[plan.DeploymentCase], byName[plan.ShutdownCase]
		if !releaseIdentifier(plan.Name) || names[plan.Name] || !releaseIdentifier(plan.ReclaimID) ||
			reclaims[plan.ReclaimID] || !validReleaseHex(plan.ReclaimPolicySHA256, 32) ||
			!releaseIdentifier(plan.TargetProject) || plan.TargetProject == policy.Project ||
			!sameRedfishHandoffScope(deploy, shutdown) {
			return false
		}
		for _, name := range [...]string{deploy.RedfishDeployment.StageCase, plan.DeploymentCase, plan.ShutdownCase} {
			if usedCases[name] {
				return false
			}
			usedCases[name] = true
		}
		names[plan.Name], reclaims[plan.ReclaimID] = true, true
	}
	return true
}

func sameRedfishHandoffScope(deploy, shutdown operationReleaseCase) bool {
	a, b := deploy.RedfishDeployment, shutdown.RedfishPower
	return a != nil && b != nil && shutdown.Action == "shutdown-bare-metal" &&
		deploy.ExpectedStatus == "succeeded" && shutdown.ExpectedStatus == "succeeded" &&
		deploy.Target != nil && shutdown.Target != nil && *deploy.Target == *shutdown.Target &&
		deploy.Provider == shutdown.Provider && deploy.Account == shutdown.Account && deploy.Region == shutdown.Region &&
		deploy.ProviderAPIVersion == shutdown.ProviderAPIVersion && a.ServiceUUID == b.ServiceUUID &&
		a.BIOSVersion == b.BIOSVersion && slices.Equal(a.BMCFirmware, b.BMCFirmware)
}

func approvedRedfishHandoffReclaim(policy operationReleasePolicy, caseName string) string {
	for _, plan := range policy.RedfishHandoffs {
		if plan.DeploymentCase == caseName || plan.ShutdownCase == caseName {
			return plan.ReclaimID
		}
		for _, c := range policy.Cases {
			if c.Name == plan.DeploymentCase && c.RedfishDeployment != nil && c.RedfishDeployment.StageCase == caseName {
				return plan.ReclaimID
			}
		}
	}
	return ""
}

type releaseRedfishHandoffArchive struct {
	Name      string          `json:"name"`
	Policy    releaseArtifact `json:"policy"`
	Evidence  releaseArtifact `json:"evidence"`
	Signature releaseArtifact `json:"signature"`
}

func redfishHandoffArchiveNamesMatch(plans []releaseRedfishHandoffPolicy, files []releaseRedfishHandoffArchive) bool {
	if len(plans) != len(files) {
		return false
	}
	seen := make(map[string]bool, len(plans))
	for _, plan := range plans {
		seen[plan.Name] = true
	}
	for _, file := range files {
		if !seen[file.Name] {
			return false
		}
		delete(seen, file.Name)
	}
	return true
}

func validRedfishHandoffArchives(policy operationReleasePolicy, bundle signedOperationEvidence) bool {
	if len(bundle.RedfishHandoffs) == 0 {
		return true
	}
	approved := make(map[string]string, len(policy.RedfishHandoffs))
	for _, plan := range policy.RedfishHandoffs {
		approved[plan.Name] = plan.ReclaimPolicySHA256
	}
	var refs releaseProofRefs
	for _, file := range bundle.RedfishHandoffs {
		if file.Policy.SHA256 != approved[file.Name] || !refs.add(file.Policy) || !refs.add(file.Evidence) || !refs.add(file.Signature) {
			return false
		}
	}
	for i := range bundle.Cases {
		for _, a := range releaseCaseArtifacts(&bundle.Cases[i]) {
			if refs.paths[a.ref.Path] || refs.digests[a.ref.SHA256] {
				return false
			}
		}
	}
	return true
}

func prepareRedfishHandoffArchives(archive releaseArchive, draft []releaseRedfishHandoffArchive) error {
	for i := range draft {
		file := &draft[i]
		for _, ref := range [...]*releaseArtifact{&file.Policy, &file.Evidence, &file.Signature} {
			if !validReleaseArtifactPath(ref.Path) {
				return fmt.Errorf("redfish handoff archive %q has an invalid file reference", file.Name)
			}
			digest := archive.digest(ref.Path)
			if digest == "" || (ref.SHA256 != "" && ref.SHA256 != digest) {
				return errors.New("redfish handoff archive does not match its file references")
			}
			ref.SHA256 = digest
		}
	}
	return nil
}
