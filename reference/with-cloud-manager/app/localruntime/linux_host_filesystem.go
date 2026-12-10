package localruntime

import (
	"context"
	"strings"
)

func mountIdentities(body []byte, targets []linuxMount) map[string]string {
	result := make(map[string]string, len(targets))
	paths := make(map[string]struct{}, len(targets))
	for _, mount := range targets {
		paths[mount.Path] = struct{}{}
	}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for line := range strings.SplitSeq(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 7 {
			continue
		}
		path := unescape.Replace(fields[4])
		if _, ok := paths[path]; !ok {
			continue
		}
		if _, exists := result[path]; exists {
			// 同一路径有叠加挂载时，无法仅从路径判断采样对应的挂载。
			result[path] = ""
			continue
		}
		result[path] = fields[0]
	}
	return result
}

func readHostFilesystems(ctx context.Context, targets []linuxMount) map[string]*HostFilesystem {
	result := make(map[string]*HostFilesystem, len(targets))
	if len(targets) == 0 {
		return result
	}
	const mountinfo = "/proc/self/mountinfo"
	before := mountIdentities(readHostFile(mountinfo, 512<<10), targets)
	for _, mount := range targets {
		result[mount.Name] = nil
		if ctx.Err() == nil && before[mount.Path] != "" {
			result[mount.Name] = hostFilesystemProbe(mount.Path)
		}
	}
	after := mountIdentities(readHostFile(mountinfo, 512<<10), targets)
	for _, mount := range targets {
		if before[mount.Path] != after[mount.Path] {
			result[mount.Name] = nil
		}
	}
	return result
}
