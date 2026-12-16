package delivery

import "testing"

func TestCachePrimaryMatches(t *testing.T) {
	const redis = "redis_version:7.0.15\r\nredis_mode:standalone\r\nrole:master"
	const legacy = "server_name:valkey\nredis_version:7.2.4\nvalkey_version:7.2.14\nredis_mode:cluster\nrole:master"
	const modern = "valkey_version:8.0.6\nserver_mode:standalone\nrole:master"
	for _, tc := range []struct {
		name, info, engine string
		cluster, want      bool
	}{
		{"redis", redis, "redis", false, true},
		{"legacy cluster", legacy, "valkey", true, true},
		{"modern", modern, "valkey", false, true},
		{"consistent aliases", legacy + "\nserver_mode:cluster", "valkey", true, true},
		{"conflicting aliases", legacy + "\nserver_mode:standalone", "valkey", true, false},
		{"wrong engine", legacy, "redis", true, false},
		{"wrong identity", modern + "\nserver_name:redis", "valkey", false, false},
		{"redis only", redis, "valkey", false, false},
		{"mixed versions", redis + "\nvalkey_version:7.2.14", "redis", false, false},
		{"missing mode", "role:master\nvalkey_version:7.2.14", "valkey", false, false},
		{"missing version", "role:master\nredis_mode:standalone", "valkey", false, false},
		{"wrong topology", legacy, "valkey", false, false},
		{"replica", "role:slave\nserver_mode:standalone\nvalkey_version:8", "valkey", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := cachePrimaryMatches(cacheInfo(tc.info), tc.engine, tc.cluster); got != tc.want {
				t.Fatalf("matched=%v want=%v", got, tc.want)
			}
		})
	}
}
