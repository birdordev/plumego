package delivery

// Valkey 7.2 沿用 redis_mode。模式字段只描述拓扑，不能代替引擎身份。
func cachePrimaryMatches(fields map[string]string, engine string, cluster bool) bool {
	if fields["role"] != "master" {
		return false
	}
	if name, ok := fields["server_name"]; ok && name != engine {
		return false
	}
	expected := "standalone"
	if cluster {
		expected = "cluster"
	}
	legacy, hasLegacy := fields["redis_mode"]
	current, hasCurrent := fields["server_mode"]
	if hasLegacy && legacy != expected || hasCurrent && current != expected {
		return false
	}
	switch engine {
	case "redis":
		return fields["redis_version"] != "" && fields["valkey_version"] == "" && hasLegacy
	case "valkey":
		return fields["valkey_version"] != "" && (hasCurrent || hasLegacy)
	default:
		return false
	}
}
