package localruntime

func projectDocker(cfg dockerSource, containers []dockerContainer, networks, volumes []dockerObject) ([]Resource, error) {
	engine := Resource{ID: "docker-engine:" + cfg.Name, Kind: "docker-engine", Name: cfg.Name, State: "running", Runtime: "docker"}
	if cfg.ColimaProfile != "" {
		engine.Parent = "colima-profile:" + cfg.ColimaProfile
	}
	items := []Resource{engine}
	projects := make(map[string]Resource)
	services := make(map[string]Resource)
	serviceStates := make(map[string]string)
	projectStates := make(map[string]string)
	project := func(name string) Resource {
		result, exists := projects[name]
		if !exists {
			result = Resource{ID: "compose-project:" + cfg.Name + ":" + name, Parent: engine.ID,
				Kind: "compose-project", Name: name, State: "unknown"}
			projects[name] = result
		}
		return result
	}
	for _, container := range containers {
		name := container.Labels[projectLabel]
		if !hasName(cfg.Projects, name) {
			continue
		}
		serviceName := container.Labels[serviceLabel]
		if !validLabel.MatchString(serviceName) || len(container.ID) != 64 || !validLabel.MatchString(container.ID) {
			return nil, errObservation
		}
		parent := project(name)
		serviceID := "compose-service:" + cfg.Name + ":" + name + ":" + serviceName
		services[serviceID] = Resource{ID: serviceID, Parent: parent.ID, Kind: "compose-service", Name: serviceName}
		state := runtimeState(container.State)
		serviceStates[serviceID] = mergeState(serviceStates[serviceID], state)
		projectStates[name] = mergeState(projectStates[name], state)
		items = append(items, Resource{ID: "container:" + cfg.Name + ":" + container.ID, Parent: serviceID,
			Kind: "container", Name: container.ID[:12], State: state})
	}
	for _, group := range []struct {
		kind, label string
		objects     []dockerObject
	}{{"network", networkLabel, networks}, {"volume", volumeLabel, volumes}} {
		for _, item := range group.objects {
			name := item.Labels[projectLabel]
			if !hasName(cfg.Projects, name) {
				continue
			}
			label := item.Labels[group.label]
			if !validLabel.MatchString(label) || !validLabel.MatchString(item.Name) {
				return nil, errObservation
			}
			items = append(items, Resource{ID: group.kind + ":" + cfg.Name + ":" + item.Name, Parent: project(name).ID,
				Kind: group.kind, Name: label, State: "unknown"})
		}
	}
	for name, resource := range projects {
		if state := projectStates[name]; state != "" {
			resource.State = state
		}
		items = append(items, resource)
	}
	for id, resource := range services {
		resource.State = serviceStates[id]
		items = append(items, resource)
	}
	return items, nil
}

func mergeState(previous, current string) string {
	if previous == "" || previous == current {
		return current
	}
	return "degraded"
}
