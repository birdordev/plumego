package localruntime

type podmanComposeSource struct {
	Socket   string   `json:"socket"`
	EngineID string   `json:"engine_id"`
	Projects []string `json:"projects"`
}

func (cfg collectorConfig) validPodmanCompose() bool {
	if len(cfg.PodmanCompose) > 8 {
		return false
	}
	sockets, engines := map[string]bool{}, map[string]bool{}
	if cfg.Docker != nil {
		sockets[cfg.Docker.Socket] = true
		engines[cfg.Docker.EngineID] = true
	}
	for _, source := range cfg.PodmanCompose {
		if !cleanAbsolute(source.Socket) || !validSHA(source.EngineID) || !validNames(source.Projects, 50) ||
			sockets[source.Socket] || engines[source.EngineID] {
			return false
		}
		sockets[source.Socket], engines[source.EngineID] = true, true
	}
	return true
}

func (cfg collectorConfig) allowsCompose(profile ComposeProfile, plan OperationPlan) bool {
	if profile.Runtime != "podman" {
		return cfg.Docker != nil && profile.Socket == cfg.Docker.Socket && profile.EngineID == cfg.Docker.EngineID &&
			hasName(cfg.Docker.Projects, plan.Target)
	}
	for _, permitted := range cfg.PodmanCompose {
		if (plan.Kind == "compose" || plan.Kind == composeVolumeKind) &&
			permitted.Socket == profile.Socket && permitted.EngineID == profile.EngineID &&
			hasName(permitted.Projects, plan.Target) {
			return true
		}
	}
	return false
}
