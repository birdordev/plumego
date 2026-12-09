package localruntime

import (
	"encoding/hex"
	"strings"
)

type containerdSource struct {
	Binary      string   `json:"binary"`
	Home        string   `json:"colima_home,omitempty"`
	Name        string   `json:"name"`
	Profile     string   `json:"colima_profile"`
	MachineID   string   `json:"machine_id"`
	Namespace   string   `json:"namespace"`
	Projects    []string `json:"projects,omitempty"`
	Containers  []string `json:"containers,omitempty"`
	MonitorLogs bool     `json:"monitor_logs,omitempty"`
}

func (c containerdSource) valid() bool {
	return cleanAbsolute(c.Binary) && (c.Home == "" || cleanAbsolute(c.Home)) &&
		validLabel.MatchString(c.Name) && validLabel.MatchString(c.Profile) && validLabel.MatchString(c.Namespace) &&
		validContainerdMachineID(c.MachineID) &&
		(len(c.Projects) != 0 || len(c.Containers) != 0) &&
		(len(c.Projects) == 0 || validNames(c.Projects, 16)) &&
		(len(c.Containers) == 0 || validNames(c.Containers, maxMonitoredContainers))
}

func validContainerdMachineID(value string) bool {
	if len(value) != 32 || strings.ToLower(value) != value || value == strings.Repeat("0", 32) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (c containerdSource) identity() string {
	return digest([]byte("containerd\x00" + c.MachineID + "\x00" + c.Namespace))
}
