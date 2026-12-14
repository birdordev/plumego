package localruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"with-cloud-manager/internal/provider/redfish"
)

func (s linuxHostSource) terminationProfile(name string) (terminableProcess, bool) {
	for _, profile := range s.TerminableProcesses {
		if profile.Name == name {
			return profile, true
		}
	}
	return terminableProcess{}, false
}

func processBootGeneration() string {
	boot := strings.TrimSpace(string(readHostFile("/proc/sys/kernel/random/boot_id", 64)))
	if !redfish.ValidUUID(boot) {
		return ""
	}
	return digest([]byte("site-process-boot\x00" + boot))
}

func publishProcessTerminationPlans(ctx context.Context, source linuxHostSource, snapshot *HostProcessSnapshot) {
	if len(source.TerminableProcesses) == 0 || snapshot == nil || snapshot.State == "unavailable" {
		return
	}
	generation := processBootGeneration()
	if generation == "" {
		return
	}
	for index, item := range snapshot.Items {
		if ctx.Err() != nil {
			return
		}
		profile, ok := source.terminationProfile(item.Name)
		if !ok || item.PID <= 1 || item.StartTicks <= 0 || item.PID == int64(os.Getpid()) || processExited(item.State) {
			continue
		}
		pid := strconv.FormatInt(item.PID, 10)
		artifact, err := processArtifact(profile, pid)
		if err != nil {
			continue
		}
		handle, err := os.FindProcess(int(item.PID))
		if err != nil {
			continue
		}
		supported := handle.WithHandle(func(uintptr) {})
		released := handle.Release()
		if supported != nil || released != nil {
			continue
		}
		confirmed, err := readProcessIdentity(pid, item.PID)
		if err != nil || confirmed.StartTicks != item.StartTicks || confirmed.Name != item.Name || processExited(confirmed.State) {
			continue
		}
		plan := OperationPlan{Kind: hostProcessKind, Action: "terminate", Target: item.Name, Version: pid,
			Size: item.StartTicks, Generation: generation, ArtifactSHA256: artifact, Resource: "linux-host:" + source.SystemUUID}
		plan.SHA256 = plan.processFingerprint()
		snapshot.Items[index].Termination = &plan
	}
}

func processArtifact(profile terminableProcess, pid string) (string, error) {
	info, err := os.Stat(profile.Executable)
	if err != nil {
		return "", err
	}
	metadata, ok := info.Sys().(*syscall.Stat_t)
	if !ok || metadata.Uid != 0 || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Mode().Perm()&0111 == 0 {
		return "", ErrConflict
	}
	executable, err := os.Stat("/proc/" + pid + "/exe")
	if err != nil || !os.SameFile(executable, info) {
		return "", errors.Join(ErrConflict, err)
	}
	status, err := readProcessFile(pid, "status")
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(status), "\n") {
		uids, found := strings.CutPrefix(line, "Uid:")
		if !found {
			continue
		}
		fields := strings.Fields(uids)
		uid := strconv.FormatUint(uint64(profile.UID), 10)
		if len(fields) != 4 || fields[0] != uid || fields[1] != uid || fields[2] != uid || fields[3] != uid {
			return "", ErrConflict
		}
		return digest(fmt.Appendf(nil, "site-process-artifact\x00%s\x00%s\x00%d\x00%d\x00%d\x00%d\x00%d",
			profile.Name, profile.Executable, profile.UID, metadata.Dev, metadata.Ino, info.Size(), info.ModTime().UnixNano())), nil
	}
	return "", ErrConflict
}

func readProcessIdentity(pid string, numeric int64) (HostProcess, error) {
	body, err := readProcessStat(pid)
	if err != nil {
		return HostProcess{}, err
	}
	line := string(body)
	begin, end := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if begin < 0 || end <= begin {
		return HostProcess{}, errProcSample
	}
	name := line[begin+1 : end]
	value, matched := parseProcessStat(body, numeric, int64(os.Getpagesize()), map[string]struct{}{name: {}})
	if !matched || value.PID == 0 {
		return HostProcess{}, errProcSample
	}
	return value.HostProcess, nil
}

func processEnded(plan OperationPlan) (bool, error) {
	process, err := readProcessIdentity(plan.Version, plan.processPID())
	if errors.Is(err, os.ErrNotExist) {
		// hidepid 可能令仍存活的进程在 procfs 中不可见。
		handle, lookupErr := os.FindProcess(int(plan.processPID()))
		if lookupErr != nil {
			return false, errors.Join(err, lookupErr)
		}
		probeErr := handle.Signal(syscall.Signal(0))
		closeErr := handle.Release()
		if errors.Is(probeErr, os.ErrProcessDone) && closeErr == nil {
			return true, nil
		}
		return false, errors.Join(err, probeErr, closeErr)
	}
	if err != nil {
		return false, err
	}
	return process.StartTicks != plan.Size || processExited(process.State), nil
}

func runHostProcessTermination(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	plan := op.Plan
	if !plan.validHostProcess() || plan.processPID() == int64(os.Getpid()) {
		return "", false, operationError("host_process_identity", ErrConflict)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return processNotSent, false, nil
	}
	card, err := linuxHardwareIdentity()
	if err != nil || plan.Resource != "linux-host:"+card || plan.Generation != processBootGeneration() {
		return "", false, operationError("host_process_identity", errors.Join(ErrConflict, err))
	}
	if !execute {
		ended, err := processEnded(plan)
		if ended {
			return processTerminated, false, nil
		}
		return "", false, operationError("host_process_readback", err)
	}
	if cfg.LinuxHost == nil || cfg.LinuxHost.SystemUUID != card || gate == nil {
		return "", false, operationError("host_process_authorization", ErrConflict)
	}
	profile, allowed := cfg.LinuxHost.terminationProfile(plan.Target)
	if !allowed {
		return "", false, operationError("host_process_authorization", ErrConflict)
	}
	handle, err := os.FindProcess(int(plan.processPID()))
	if err != nil {
		return "", false, operationError("host_process_identity", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_process_handle", handle.Release())) }()
	verify := func() error {
		artifact, err := processArtifact(profile, plan.Version)
		if err != nil || artifact != plan.ArtifactSHA256 {
			return errors.Join(ErrConflict, err)
		}
		actual, err := readProcessIdentity(plan.Version, plan.processPID())
		if err != nil || actual.StartTicks != plan.Size || actual.Name != plan.Target || processExited(actual.State) {
			return errors.Join(ErrConflict, err)
		}
		return ctx.Err()
	}
	var signalErr error
	err = handle.WithHandle(func(uintptr) {
		if signalErr = verify(); signalErr != nil {
			return
		}
		if signalErr = gate(ctx); signalErr != nil {
			return
		}
		if signalErr = verify(); signalErr != nil {
			return
		}
		signalErr = handle.Signal(syscall.SIGTERM)
		sent = signalErr == nil
	})
	if err := errors.Join(err, signalErr); err != nil {
		return "", sent, operationError("host_process_dispatch", err)
	}
	wait, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	ticks := time.NewTicker(100 * time.Millisecond)
	defer ticks.Stop()
	for {
		ended, err := processEnded(plan)
		if ended {
			return processTerminated, sent, nil
		}
		if err != nil {
			return "", sent, operationError("host_process_readback", err)
		}
		select {
		case <-wait.Done():
			return "", sent, operationError("host_process_readback", wait.Err())
		case <-ticks.C:
		}
	}
}
