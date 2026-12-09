package localruntime

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// Only task PIDs selected by the scoped inspector can reach this script.
const containerdCountersScript = `
host=$(readlink /proc/1/ns/net) || exit 1
for pid do
    case "$pid" in ''|*[!0-9]*) exit 1 ;; esac
    ns=$(readlink "/proc/$pid/ns/net" 2>/dev/null) || continue
    oom=0
    group=$(awk -F: '$1=="0" && $2=="" {print $3; exit}' "/proc/$pid/cgroup" 2>/dev/null)
    case "$group" in
        ''|/|*/../*|*/..|*/./*) ;;
        /*) oom=$(awk '$1=="oom_kill" {print $2; exit}' "/sys/fs/cgroup$group/memory.events" 2>/dev/null) ;;
    esac
    if [ "$ns" = "$host" ]; then ns=-; fi
    printf 's %s %s %s\n' "$pid" "$ns" "${oom:-0}"
    [ "$ns" = "-" ] && continue
    awk -v pid="$pid" '
      /:/ {
        name=$1
        sub(/:$/, "", name)
        if (name!="lo" && NF>=17) print "n",pid,name,$2,$10
      }' "/proc/$pid/net/dev" 2>/dev/null
done
exit 0
`

type containerdCounters struct {
	at         time.Time
	pid        int
	instance   string
	netns      string
	interfaces map[string]dockerNetworkStats
	oom        bool
}

func (c containerdSource) counters(ctx context.Context, ids []string, images map[string]containerdInspection) (map[int]containerdCounters, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	pids := make(map[int]bool, len(ids))
	args := []string{"/usr/bin/sudo", "-n", "/bin/sh", "-s", "--"}
	for _, id := range ids {
		pid := images[id].State.Pid
		if pid < 2 || pids[pid] {
			continue
		}
		pids[pid] = true
		args = append(args, strconv.Itoa(pid))
	}
	raw, err := c.guestCommand(ctx, "ssh", containerdCountersScript, args...)
	if err != nil {
		return nil, err
	}
	return parseContainerdCounters(raw, pids, time.Now().UTC())
}

func parseContainerdCounters(raw []byte, pids map[int]bool, at time.Time) (map[int]containerdCounters, error) {
	result := make(map[int]containerdCounters, len(pids))
	namespaces := map[string]int{}
	for line := range strings.SplitSeq(string(raw), "\n") {
		parts := strings.Fields(line)
		if len(parts) == 0 {
			continue
		}
		if len(parts) < 4 {
			return nil, errObservation
		}
		pid, err := strconv.Atoi(parts[1])
		if err != nil || !pids[pid] {
			return nil, errObservation
		}
		switch parts[0] {
		case "s":
			if len(parts) != 4 || !result[pid].at.IsZero() {
				return nil, errObservation
			}
			ns := parts[2]
			if ns == "-" {
				ns = ""
			} else {
				namespaces[ns]++
			}
			oom, err := strconv.ParseUint(parts[3], 10, 64)
			if err != nil {
				return nil, errObservation
			}
			result[pid] = containerdCounters{at: at, netns: ns, oom: oom > 0, interfaces: map[string]dockerNetworkStats{}}
		case "n":
			last := result[pid]
			if len(parts) != 5 || last.netns == "" || len(last.interfaces) >= 128 || len(parts[2]) > 32 {
				return nil, errObservation
			}
			rx, rxErr := strconv.ParseUint(parts[3], 10, 64)
			tx, txErr := strconv.ParseUint(parts[4], 10, 64)
			_, duplicate := last.interfaces[parts[2]]
			if rxErr != nil || txErr != nil || duplicate {
				return nil, errObservation
			}
			last.interfaces[parts[2]] = dockerNetworkStats{RX: rx, TX: tx}
		default:
			return nil, errObservation
		}
	}
	for pid, entry := range result {
		if namespaces[entry.netns] > 1 {
			entry.netns, entry.interfaces = "", nil
			result[pid] = entry
		}
	}
	return result, nil
}
