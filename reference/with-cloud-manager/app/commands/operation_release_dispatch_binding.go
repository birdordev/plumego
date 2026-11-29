package commands

import "with-cloud-manager/internal/inventory"

type releaseDispatchScopeBinding struct {
	ExpectedFingerprint string `json:"expected_fingerprint"`
	ObservedFingerprint string `json:"observed_fingerprint,omitempty"`
	UnverifiedClaims    int    `json:"unverified_claims"`
	ConflictingScopes   int    `json:"conflicting_scopes"`
	Verified            bool   `json:"verified"`
}

type dispatchObservedBinding struct {
	binding  inventory.FreshnessScopeBinding
	conflict bool
}

type dispatchBindingObservations struct {
	byScope    map[inventory.FreshnessScopeKey]dispatchObservedBinding
	unverified map[string]int
}

func (o dispatchBindingObservations) record(scope inventory.FreshnessScopeKey, claim dispatchClaim) bool {
	if claim.CredentialRevision == 0 || claim.ScheduleActivatedAt.IsZero() {
		o.unverified[scope.Provider]++
		return false
	}
	binding := inventory.FreshnessScopeBinding{FreshnessScopeKey: scope, ScheduleID: claim.ScheduleID,
		CredentialRevision: claim.CredentialRevision, ActivatedAt: claim.ScheduleActivatedAt}
	if previous, ok := o.byScope[scope]; ok {
		previous.conflict = previous.conflict || previous.binding != binding
		o.byScope[scope] = previous
	} else {
		o.byScope[scope] = dispatchObservedBinding{binding: binding}
	}
	return true
}

func (o dispatchBindingObservations) verify(scopes []inventory.FreshnessScopeKey, provider, expected string) *releaseDispatchScopeBinding {
	result := &releaseDispatchScopeBinding{ExpectedFingerprint: expected, UnverifiedClaims: o.unverified[provider]}
	var bindings []inventory.FreshnessScopeBinding
	var missing bool
	for _, scope := range scopes {
		if scope.Provider != provider {
			continue
		}
		observation, ok := o.byScope[scope]
		missing = missing || !ok
		if observation.conflict {
			result.ConflictingScopes++
		}
		bindings = append(bindings, observation.binding)
	}
	if missing || result.ConflictingScopes > 0 || !inventory.ValidFreshnessScopeBindingFingerprint(expected) {
		return result
	}
	fingerprint, err := inventory.FreshnessScopeBindingFingerprint(bindings)
	if err == nil {
		result.ObservedFingerprint = fingerprint
		result.Verified = fingerprint == expected && result.UnverifiedClaims == 0
	}
	return result
}
