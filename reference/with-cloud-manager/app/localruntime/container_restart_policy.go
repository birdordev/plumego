package localruntime

// ContainerRestartPolicy 保存站点登记并经审批的引擎重启策略。
type ContainerRestartPolicy struct {
	Name       string `json:"name"`
	MaxRetries int    `json:"max_retries,omitempty"`
}

func (p ContainerRestartPolicy) valid() bool {
	switch p.Name {
	case "", "no", "always", "unless-stopped":
		return p.MaxRetries == 0
	case "on-failure":
		return p.MaxRetries >= 0 && p.MaxRetries <= 100
	default:
		return false
	}
}

type engineRestartPolicy struct {
	Name              string
	MaximumRetryCount int
}

func (p ContainerRestartPolicy) enginePolicy() *engineRestartPolicy {
	if p.Name == "" {
		return nil
	}
	return &engineRestartPolicy{Name: p.Name, MaximumRetryCount: p.MaxRetries}
}

func (p ContainerRestartPolicy) matchesEngine(observed engineRestartPolicy) bool {
	if p.Name == "" {
		return true
	}
	if observed.Name == "" {
		observed.Name = "no"
	}
	return observed == *p.enginePolicy()
}
