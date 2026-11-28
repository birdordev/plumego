package models

import "runtime/debug"

const BuildRevisionHeader = "X-Cloud-Manager-Build-Revision"

func CurrentBuildRevision() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return cleanGitRevision(info.Settings)
}

func cleanGitRevision(settings []debug.BuildSetting) string {
	var vcs, revision, modified string
	for _, setting := range settings {
		switch setting.Key {
		case "vcs":
			vcs = setting.Value
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value
		}
	}
	if vcs == "git" && modified == "false" && ValidBuildRevision(revision) {
		return revision
	}
	return ""
}

func ValidBuildRevision(revision string) bool {
	if len(revision) != 40 && len(revision) != 64 {
		return false
	}
	for _, digit := range revision {
		if (digit < '0' || digit > '9') && (digit < 'a' || digit > 'f') {
			return false
		}
	}
	return true
}
