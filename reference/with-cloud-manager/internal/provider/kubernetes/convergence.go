package kubernetes

import (
	"context"
	"maps"
	"slices"
	"time"

	"with-cloud-manager/internal/provider"
)

type convergenceWorkload struct {
	typeMeta
	Metadata struct {
		objectMeta
		Generation int64 `json:"generation"`
	} `json:"metadata"`
	Spec   scaleSpec `json:"spec"`
	Status struct {
		ObservedGeneration int64 `json:"observedGeneration"`
	} `json:"status"`
}

func (c *Client) ReadWorkloadConvergence(ctx context.Context, target provider.WorkloadScaleTarget) (provider.WorkloadConvergence, error) {
	if !target.Valid() || !slices.Contains(c.config.Namespaces, target.Namespace) {
		return provider.WorkloadConvergence{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := c.checkIdentity(ctx); err != nil {
		return provider.WorkloadConvergence{}, err
	}
	budget := newObservationBudget()
	before, err := c.readConvergenceWorkload(ctx, target, budget)
	if err != nil {
		return provider.WorkloadConvergence{}, err
	}
	sets, err := c.convergenceReplicaSets(ctx, target, budget)
	if err != nil {
		return provider.WorkloadConvergence{}, err
	}
	var pods, ready, terminating int
	err = c.visitConvergenceList(ctx, target.Namespace, "v1", "pods", "PodList", budget, func(obj convergenceItem) error {
		owned, err := obj.belongsTo(target, sets)
		if err != nil || !owned {
			return err
		}
		pods++
		if obj.Metadata.DeletionTimestamp != nil {
			terminating++
		} else if obj.ready() {
			ready++
		}
		return nil
	})
	if err != nil {
		return provider.WorkloadConvergence{}, err
	}
	afterSets, err := c.convergenceReplicaSets(ctx, target, budget)
	if err != nil {
		return provider.WorkloadConvergence{}, err
	}
	after, err := c.readConvergenceWorkload(ctx, target, budget)
	if err != nil {
		return provider.WorkloadConvergence{}, err
	}
	if !maps.Equal(sets, afterSets) || after.Metadata != before.Metadata ||
		*after.Spec.Replicas != *before.Spec.Replicas || after.Status != before.Status {
		return provider.WorkloadConvergence{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	if err := c.checkIdentity(ctx); err != nil {
		return provider.WorkloadConvergence{}, err
	}
	return provider.WorkloadConvergence{Generation: after.Metadata.Generation, ObservedGeneration: after.Status.ObservedGeneration,
		Desired: after.Spec.Replicas, Pods: &pods, Ready: &ready, Terminating: &terminating}, nil
}

func (c *Client) readConvergenceWorkload(ctx context.Context, target provider.WorkloadScaleTarget, budget *observationBudget) (convergenceWorkload, error) {
	var item convergenceWorkload
	for _, source := range workloadCollections {
		if source.kind != target.Kind {
			continue
		}
		path := (workloadSource{namespace: target.Namespace, collection: source}).path() + "/" + target.Name
		if err := c.get(ctx, path, nil, maxPageBytes, budget, &item); err != nil {
			return item, err
		}
		break
	}
	if item.Version != "apps/v1" || item.Kind != target.Kind || item.Metadata.Namespace != target.Namespace ||
		item.Metadata.Name != target.Name || !validResourceVersion(item.Metadata.ResourceVersion) || item.Metadata.Generation < 1 ||
		item.Spec.Replicas == nil || *item.Spec.Replicas < 0 || *item.Spec.Replicas > 1_000_000 ||
		item.Status.ObservedGeneration < 0 || item.Status.ObservedGeneration > item.Metadata.Generation {
		return item, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if item.Metadata.UID != target.UID {
		return item, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return item, nil
}

func (c *Client) convergenceReplicaSets(ctx context.Context, target provider.WorkloadScaleTarget, budget *observationBudget) (map[string]replicaSetOwner, error) {
	if target.Kind != "Deployment" {
		return nil, nil
	}
	sets := make(map[string]replicaSetOwner)
	err := c.visitConvergenceList(ctx, target.Namespace, "apps/v1", "replicasets", "ReplicaSetList", budget, func(obj convergenceItem) error {
		owner, err := obj.controller()
		if err != nil {
			return err
		}
		if owner.UID == target.UID && !owner.matches(target) {
			return &provider.Failure{Kind: provider.PreconditionFailed}
		}
		sets[obj.Metadata.UID] = replicaSetOwner{name: obj.Metadata.Name, owned: owner.matches(target)}
		return nil
	})
	return sets, err
}

type replicaSetOwner struct {
	name  string
	owned bool
}

type convergenceOwner struct {
	typeMeta
	UID        string `json:"uid"`
	Name       string `json:"name"`
	Controller bool   `json:"controller"`
}

func (o convergenceOwner) matches(target provider.WorkloadScaleTarget) bool {
	return o.Version == "apps/v1" && o.Kind == target.Kind && o.UID == target.UID && o.Name == target.Name
}

type convergenceItem struct {
	Metadata struct {
		objectMeta
		DeletionTimestamp *time.Time         `json:"deletionTimestamp"`
		OwnerReferences   []convergenceOwner `json:"ownerReferences"`
	} `json:"metadata"`
	Status struct {
		Phase      string `json:"phase"`
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
	} `json:"status"`
}

func (o convergenceItem) controller() (convergenceOwner, error) {
	var owner convergenceOwner
	for _, ref := range o.Metadata.OwnerReferences {
		if !ref.Controller {
			continue
		}
		if owner.Controller || !provider.ValidWorkloadUID(ref.UID) || !provider.ValidWorkloadName(ref.Name) || ref.Kind == "" || ref.Version == "" {
			return convergenceOwner{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		owner = ref
	}
	return owner, nil
}

func (o convergenceItem) belongsTo(target provider.WorkloadScaleTarget, sets map[string]replicaSetOwner) (bool, error) {
	owner, err := o.controller()
	if err != nil {
		return false, err
	}
	if target.Kind == "StatefulSet" || owner.Kind != "ReplicaSet" {
		if owner.UID == target.UID && !owner.matches(target) {
			return false, &provider.Failure{Kind: provider.PreconditionFailed}
		}
		return owner.matches(target), nil
	}
	set, seen := sets[owner.UID]
	if owner.Version != "apps/v1" || !seen || set.name != owner.Name {
		return false, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return set.owned, nil
}

func (o convergenceItem) ready() bool {
	if o.Status.Phase != "Running" {
		return false
	}
	var ready, found bool
	for _, condition := range o.Status.Conditions {
		if condition.Type == "Ready" {
			if found {
				return false
			}
			ready, found = condition.Status == "True", true
		}
	}
	return ready
}
