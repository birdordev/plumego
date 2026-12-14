package localruntime

import (
	"strconv"
	"strings"

	"with-cloud-manager/internal/provider/redfish"
)

const (
	hostProcessKind   = "site-process"
	processTerminated = "process_terminated"
	processNotSent    = "process_not_dispatched"
)

type terminableProcess struct {
	Name       string `json:"name"`
	Executable string `json:"executable"`
	UID        uint32 `json:"uid"`
}

func (s linuxHostSource) validTerminations() bool {
	seen := make(map[string]struct{}, len(s.TerminableProcesses))
	for _, profile := range s.TerminableProcesses {
		_, duplicate := seen[profile.Name]
		if duplicate || !profile.valid() {
			return false
		}
		enabled := false
		for _, name := range s.Processes {
			enabled = enabled || name == profile.Name
		}
		if !enabled {
			return false
		}
		seen[profile.Name] = struct{}{}
	}
	return len(seen) <= maxHostTargets
}

func (p terminableProcess) valid() bool {
	return hostProcessName.MatchString(p.Name) && p.UID > 0 && p.UID < 1<<32-1 &&
		len(p.Executable) <= 1024 && cleanAbsolute(p.Executable)
}

func (p OperationPlan) processPID() int64 {
	pid, err := strconv.ParseInt(p.Version, 10, 32)
	if err != nil || pid <= 1 || strconv.FormatInt(pid, 10) != p.Version {
		return 0
	}
	return pid
}

func (p OperationPlan) processFingerprint() string {
	return digest([]byte(strings.Join([]string{hostProcessKind, p.Resource, p.Action, p.Target, p.Version,
		strconv.FormatInt(p.Size, 10), p.Generation, p.ArtifactSHA256}, "\x00")))
}

func (p OperationPlan) validHostProcess() bool {
	uuid, found := strings.CutPrefix(p.Resource, "linux-host:")
	return p.Action == "terminate" && found && redfish.ValidUUID(uuid) && uuid == strings.ToLower(uuid) &&
		hostProcessName.MatchString(p.Target) && p.processPID() > 1 && p.Size > 0 && hostValues(p.Size) &&
		validSHA(p.ArtifactSHA256) && validSHA(p.Generation) && p.SHA256 == p.processFingerprint() &&
		p.Manifest == "" && p.Origin == "" && p.Source == "" && p.BaselineSHA256 == ""
}

func (h HostProcess) matchesTermination() bool {
	p := h.Termination
	return p == nil || p.Kind == hostProcessKind && p.validHostProcess() &&
		p.Target == h.Name && p.processPID() == h.PID && p.Size == h.StartTicks && !processExited(h.State)
}

func processExited(state string) bool { return state == "Z" || state == "X" || state == "x" }
