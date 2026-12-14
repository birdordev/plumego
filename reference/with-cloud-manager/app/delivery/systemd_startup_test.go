package delivery

import "testing"

func TestServiceStartupInstallBoundary(t *testing.T) {
	for _, test := range []struct {
		content string
		valid   bool
	}{
		{"[Service]\nType=simple\n[Install]\nWantedBy=multi-user.target\n", true},
		{"[Install]\n# comment\nWantedBy = multi-user.target\n", true},
		{"[Install]\nWantedBy=multi-user.target\nAlso=other.service\n", false},
		{"[Install]\nWantedBy=multi-user.target\nAlias=other.service\n", false},
		{"[Install]\nWantedBy=multi-user.target graphical.target\n", false},
		{"[Install]\nWantedBy=multi-user.target\n[Install]\nWantedBy=multi-user.target\n", false},
		{"[Install]\nWantedBy=multi-user.target \\\ngraphical.target\n", false},
		{"[Service]\nWantedBy=multi-user.target\n", false},
		{".include /run/systemd/other\n[Install]\nWantedBy=multi-user.target\n", false},
	} {
		if got := simpleServiceInstall([]byte(test.content)); got != test.valid {
			t.Errorf("simpleServiceInstall(%q)=%t, want %t", test.content, got, test.valid)
		}
	}
}

func TestObservedStartupPreservesRuntimeGeneration(t *testing.T) {
	s := siteService{boot: "boot"}
	before := unitRuntime{ServiceState: ServiceState{Active: "active", Detail: "running", Startup: "disabled"},
		Invocation: "first", Transition: "1", simpleInstall: true}
	baseline := s.startupRevision(before)
	after := before
	after.Startup = "enabled"
	if got := s.observedStartup(ServiceEnableAtBoot, baseline, after); got != ServiceBootEnabled {
		t.Fatalf("wanted confirmed startup change, got %q", got)
	}
	after.Transition = "2"
	if got := s.observedStartup(ServiceEnableAtBoot, baseline, after); got != "" {
		t.Fatalf("runtime change could not be separated from startup: %q", got)
	}
}
