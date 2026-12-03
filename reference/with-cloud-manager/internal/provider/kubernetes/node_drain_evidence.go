package kubernetes

import (
	"context"
	"slices"

	"with-cloud-manager/internal/provider"
)

func (s *Site) ReadNodeDrainEvidence(ctx context.Context, target provider.NodeDrainTarget, approved []provider.PodEvictionTarget) (provider.NodeDrainObservation, string, error) {
	if !target.Valid() || len(approved) == 0 || len(approved) > maxDrainPods {
		return provider.NodeDrainObservation{}, "", &provider.Failure{Kind: provider.PreconditionFailed}
	}
	uids := make(map[string]struct{}, len(approved))
	for _, pod := range approved {
		_, duplicate := uids[pod.UID]
		if duplicate || !pod.Valid() || pod.Node != target || !slices.Contains(s.config.Namespaces, pod.Namespace) {
			return provider.NodeDrainObservation{}, "", &provider.Failure{Kind: provider.Unauthorized}
		}
		uids[pod.UID] = struct{}{}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return provider.NodeDrainObservation{}, "", err
	}
	version, err := s.readGitVersion(ctx)
	if err != nil {
		return provider.NodeDrainObservation{}, "", err
	}
	budget := newObservationBudget()
	start, err := s.readDrainNode(ctx, budget, target)
	if err != nil {
		return provider.NodeDrainObservation{}, "", err
	}
	pods, err := s.readDrainPods(ctx, budget, target)
	if err != nil {
		return provider.NodeDrainObservation{}, "", err
	}
	preview, err := buildDrainPreview(target, start.Unschedulable, pods, s.config.Namespaces)
	if err != nil {
		return provider.NodeDrainObservation{}, "", err
	}
	observed := provider.NodeDrainObservation{Node: target, Cordoned: preview.Cordoned,
		RemainingPods: preview.OutsideScope, SkippedPods: preview.OutsideScopeSkipped}
	for _, pod := range preview.Pods {
		if pod.Disposition == provider.DrainSkipped {
			observed.SkippedPods++
		} else {
			observed.RemainingPods++
		}
	}
	for _, pod := range pods {
		if _, found := uids[pod.Metadata.UID]; found {
			observed.ApprovedPodsPresent++
		}
	}
	end, err := s.readDrainNode(ctx, budget, target)
	if err != nil {
		return provider.NodeDrainObservation{}, "", err
	}
	confirmedVersion, err := s.readGitVersion(ctx)
	if err != nil {
		return provider.NodeDrainObservation{}, "", err
	}
	if start.Unschedulable != end.Unschedulable || confirmedVersion != version {
		return provider.NodeDrainObservation{}, "", &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return provider.NodeDrainObservation{}, "", err
	}
	return observed, version, nil
}
