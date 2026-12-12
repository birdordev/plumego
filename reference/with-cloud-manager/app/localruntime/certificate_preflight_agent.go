package localruntime

import (
	"context"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

func (a agent) pollCertificatePreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describeCertificateTargets(ctx, a.config.CertificateBindings)
	return pollConnectorPreflight(a, ctx, token, "certificate", targets, catalogErr,
		func(ctx context.Context, work certificatePreflightInput) (*OperationPlan, error) {
			ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
			defer cancel()
			return prepareCertificatePreflight(ctx, work, paths[work.Profile])
		})
}

func describeCertificateTargets(ctx context.Context, profiles []string) (certificateTargets, map[string]string, error) {
	return describeCertificateProfiles(ctx, profiles, delivery.DescribeGatewayCertificateTarget)
}

func describeCertificateProfiles[T certificateCatalogTarget](ctx context.Context, profiles []string, describe func(string) (T, error)) (map[string]T, map[string]string, error) {
	targets := make(map[string]T)
	paths := make(map[string]string)
	var catalogErr error
	for _, path := range profiles {
		if err := ctx.Err(); err != nil {
			return map[string]T{}, nil, errors.Join(catalogErr, err)
		}
		target, err := describe(path)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		key := target.ConsoleKey()
		if _, duplicate := paths[key]; duplicate {
			return map[string]T{}, nil, errors.Join(catalogErr, ErrConflict)
		}
		targets[key], paths[key] = target, path
	}
	if !validCertificateTargets(targets) {
		return map[string]T{}, nil, errors.Join(catalogErr, ErrInvalid)
	}
	return targets, paths, catalogErr
}

func prepareCertificatePreflight(ctx context.Context, work certificatePreflightInput, path string) (*OperationPlan, error) {
	if path == "" {
		return nil, ErrMissing
	}
	intent, err := delivery.PlanGatewayCertificatePreflight(ctx, path, work.Generation)
	if err != nil {
		return nil, err
	}
	plan, err := siteCertificateBindingPlan(intent)
	if err != nil {
		return nil, err
	}
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}
