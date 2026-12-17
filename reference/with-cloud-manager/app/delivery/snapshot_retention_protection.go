package delivery

import (
	"cmp"
	"errors"
	"slices"
)

var errLocalProtectionUnverified = errors.New("local snapshot retention blocked: verify unresolved_protected in the preview")

func sortedProtectionPins(pins []SnapshotRetentionPin) []SnapshotRetentionPin {
	slices.SortFunc(pins, func(a, b SnapshotRetentionPin) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.ManifestSHA256, b.ManifestSHA256))
	})
	return slices.Compact(pins)
}

// 同名但摘要不同的要求不能相互覆盖，也不能把冲突的制品计入保留份数。
type retentionPins struct {
	byID         map[string]string
	protectedIDs map[string]bool
	digests      map[string]bool
}

func newRetentionPins(groups ...[]SnapshotRetentionPin) retentionPins {
	pins := retentionPins{byID: make(map[string]string), protectedIDs: make(map[string]bool), digests: make(map[string]bool)}
	for _, group := range groups {
		for _, pin := range group {
			digest := pin.ManifestSHA256
			if previous, ok := pins.byID[pin.ID]; ok && previous != digest {
				digest = ""
			}
			pins.byID[pin.ID] = digest
			pins.protectedIDs[pin.ID] = true
			pins.digests[pin.ManifestSHA256] = true
		}
	}
	return pins
}

func (p retentionPins) matches(id, digest string) bool {
	expected, pinned := p.byID[id]
	return !pinned || expected != "" && expected == digest
}

func (p retentionPins) protectsRetired(entry SnapshotRetentionEntry) bool {
	return p.protectedIDs[entry.ID] || p.digests[entry.ManifestSHA256]
}

func (p *SnapshotRetentionPlan) checkProtection() {
	required := slices.Clone(p.RecoveryProtected)
	if p.Policy.RequireVerifiedProtection {
		required = append(required, p.Policy.Protected...)
	}
	if len(required) == 0 {
		return
	}
	verified := make(map[string]string, len(p.Protected))
	for _, entry := range p.Protected {
		verified[entry.ID] = entry.ManifestSHA256
	}
	for _, pin := range sortedProtectionPins(required) {
		if verified[pin.ID] != pin.ManifestSHA256 {
			p.UnresolvedProtected = append(p.UnresolvedProtected, pin)
		}
	}
}
