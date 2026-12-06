package kubernetes

import (
	"context"

	"with-cloud-manager/internal/provider"
)

type siteIngressClassDocument struct {
	typeMeta
	Metadata struct {
		objectMeta
		Annotations struct {
			Default string `json:"ingressclass.kubernetes.io/is-default-class"`
		} `json:"annotations"`
	} `json:"metadata"`
	Spec struct {
		Controller string `json:"controller"`
		Parameters *struct {
			Scope     *string `json:"scope"`
			Namespace *string `json:"namespace"`
		} `json:"parameters"`
	} `json:"spec"`
}

func (s *Site) observeIngressClasses(ctx context.Context, budget *observationBudget, items []provider.ClusterIngress) error {
	classes := make(map[string]*provider.IngressClassObservation)
	for index := range items {
		item := &items[index]
		if item.ClassName == "" {
			continue
		}
		observation, found := classes[item.ClassName]
		if !found {
			var err error
			observation, err = s.readIngressClass(ctx, budget, item.ClassName)
			if err != nil {
				return err
			}
			classes[item.ClassName] = observation
		}
		item.ClassObservation = observation
	}
	return nil
}

func (s *Site) readIngressClass(ctx context.Context, budget *observationBudget, name string) (*provider.IngressClassObservation, error) {
	if !provider.ValidWorkloadName(name) {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	var document siteIngressClassDocument
	err := s.get(ctx, "/apis/"+ingressAPIVersion+"/ingressclasses/"+name, nil, 64<<10, budget, &document)
	if provider.IsFailure(err, provider.Absent) {
		return &provider.IngressClassObservation{State: provider.IngressClassMissing}, nil
	}
	if err != nil {
		return nil, err
	}
	meta := document.Metadata
	if document.Kind != "IngressClass" || document.Version != ingressAPIVersion || meta.Name != name ||
		meta.Namespace != "" || !validResourceVersion(meta.ResourceVersion) {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	observation := &provider.IngressClassObservation{State: provider.IngressClassResolved, UID: meta.UID,
		Controller: document.Spec.Controller, Default: new(meta.Annotations.Default == "true")}
	if parameters := document.Spec.Parameters; parameters != nil {
		observation.ParametersScope = "Cluster"
		if parameters.Scope != nil {
			observation.ParametersScope = *parameters.Scope
		}
		switch observation.ParametersScope {
		case "Cluster":
			if parameters.Namespace != nil {
				return nil, &provider.Failure{Kind: provider.InvalidResponse}
			}
		case "Namespace":
			if parameters.Namespace == nil || !provider.ValidWorkloadNamespace(*parameters.Namespace) {
				return nil, &provider.Failure{Kind: provider.InvalidResponse}
			}
		default:
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
	}
	if !observation.Valid() {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return observation, nil
}
