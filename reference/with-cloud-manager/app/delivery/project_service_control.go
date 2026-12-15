package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

var errProjectControl = errors.New("cannot verify the approved native project service action")

// ProjectServiceAction 标识可对已部署原生项目执行的控制动作。
func ProjectServiceAction(action string) bool {
	return serviceRuntimeAction(action) || ServiceStartupAction(action)
}

// ProjectServiceEligible 校验当前状态是否允许发起该动作。
func ProjectServiceEligible(action, active, startup string) bool {
	if ServiceStartupAction(action) {
		return (active == "active" || active == "inactive" || active == "failed") && ServiceStartupAllowed(action, startup)
	}
	return action == "start" && (active == "inactive" || active == "failed") ||
		(action == "stop" || action == "restart") && active == "active"
}

type projectControlState struct {
	unitRuntime
	transition uint64
}

type projectControlWitness struct {
	Fingerprint string `json:"fingerprint"`
	Revision    string `json:"revision"`
	Result      string `json:"result"`
}

func projectControlCandidate(ctx context.Context, profile, action string) (nativeRelease, error) {
	if action == "stop" || action == ServiceDisableAtBoot {
		return inspectProjectCandidate(profile)
	}
	return loadProjectRelease(ctx, profile)
}

func (n nativeRelease) controlState(ctx context.Context) (projectControlState, error) {
	state, err := n.service(n.unit.SHA256).state(ctx)
	if err != nil {
		return projectControlState{}, err
	}
	stamp, err := strconv.ParseUint(state.Transition, 10, 64)
	if err != nil {
		return projectControlState{}, errors.Join(errProjectControl, err)
	}
	return projectControlState{unitRuntime: state, transition: stamp}, nil
}

func (n nativeRelease) controlRevision(action string, state projectControlState) string {
	if ServiceStartupAction(action) {
		return n.service(n.unit.SHA256).startupRevision(state.unitRuntime)
	}
	return sum([]byte(strings.Join([]string{n.boot, state.Active, state.Detail, state.Invocation,
		strconv.FormatUint(state.transition, 10)}, "\x00")))
}

func (n nativeRelease) controlIntent(action string, state projectControlState) ProjectReleaseIntent {
	baseline := n.controlRevision(action, state)
	return ProjectReleaseIntent{Name: n.Name, Version: n.Version, Action: action, ArtifactSHA256: n.artifact, BaselineSHA256: baseline,
		SHA256: sum([]byte(strings.Join([]string{"plumego-project-control-v1", n.artifact, action, baseline}, "\x00")))}
}

func (state projectControlState) eligible(action string) bool {
	if ServiceStartupAction(action) && !state.simpleInstall {
		return false
	}
	return ProjectServiceEligible(action, state.Active, state.Startup)
}

// PreviewProjectControl 从已安装单元生成只读预检。
func PreviewProjectControl(ctx context.Context, profile, action string) (ProjectReleasePreview, error) {
	if !ProjectServiceAction(action) {
		return ProjectReleasePreview{}, errProjectControl
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	n, err := projectControlCandidate(ctx, profile, action)
	if err != nil {
		return ProjectReleasePreview{}, err
	}
	if err := n.checkInstalledControlUnit(); err != nil {
		return ProjectReleasePreview{}, err
	}
	state, err := n.controlState(ctx)
	if err != nil {
		return ProjectReleasePreview{}, err
	}
	if !state.eligible(action) {
		return ProjectReleasePreview{}, ErrProjectReleaseIneligible
	}
	preview := ProjectReleasePreview{Intent: n.controlIntent(action, state), Candidate: n.descriptor(),
		PreviousState: state.Active, PreviousFragment: n.unit.SHA256}
	if ServiceStartupAction(action) {
		preview.PreviousStartup = state.Startup
	}
	return preview, nil
}

func (n nativeRelease) checkInstalledControlUnit() (retErr error) {
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, units.Close()) }()
	current, err := readProjectUnit(units, n.unit.Name)
	if errors.Is(err, os.ErrNotExist) || err == nil && string(current) != n.unit.Unit {
		return ErrProjectReleaseIneligible
	}
	return err
}

// ExecuteProjectControl 仅执行与现场基线一致的已批准动作。回执恢复只核对已落盘的证据。
func ExecuteProjectControl(ctx context.Context, profile, id string, approved ProjectReleaseIntent, execute bool,
	authorize func(context.Context) error,
) (_ string, _ bool, retErr error) {
	if !identifier(id) || !ProjectServiceAction(approved.Action) {
		return "", false, restorePhase("plan", errProjectControl)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var n nativeRelease
	var err error
	if execute {
		n, err = projectControlCandidate(ctx, profile, approved.Action)
	} else {
		n, err = inspectProjectCandidate(profile)
	}
	if err != nil || n.artifact != approved.ArtifactSHA256 || n.Name != approved.Name || n.Version != approved.Version {
		return "", false, restorePhase("profile", errors.Join(errProjectControl, err))
	}
	journal, lock, err := lockDeliveryDirectory(ctx, n.Journal, errProjectControl)
	if err != nil {
		return "", false, restorePhase("journal", err)
	}
	defer func() {
		retErr = errors.Join(retErr, restorePhase("journal_close", errors.Join(lock.Close(), journal.Close())))
	}()
	if retired, err := ProjectRetired(n.Name); retired || err != nil {
		return "", false, restorePhase("baseline", errors.Join(ErrProjectReleaseIneligible, err))
	}
	key := id + ".control.json"
	current, err := readSiteDestination(journal, key)
	if err == nil {
		result, err := n.observeControl(ctx, journal, key, current, approved)
		return result, false, restorePhase("readback", err)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", false, restorePhase("journal", err)
	}
	if !execute {
		return "", false, nil
	}
	state, err := n.controlState(ctx)
	if err != nil || !state.eligible(approved.Action) || n.controlIntent(approved.Action, state) != approved {
		return "", false, restorePhase("baseline", errors.Join(errProjectControl, err))
	}
	if authorize == nil {
		return "", false, restorePhase("authorization", errProjectControl)
	}
	if err := authorize(ctx); err != nil {
		return "", false, restorePhase("authorization", err)
	}
	confirmed, err := n.controlState(ctx)
	if err != nil || confirmed != state {
		return "", false, restorePhase("baseline", errors.Join(errProjectControl, err))
	}
	if err := publishSiteContent(journal, key, []byte(approved.SHA256)); err != nil {
		return "", false, restorePhase("journal", err)
	}
	service := n.service(n.unit.SHA256)
	command := service.command(ctx, "--job-mode=fail", approved.Action, "--", n.unit.Name)
	if ServiceStartupAction(approved.Action) {
		command = service.startupCommand(ctx, approved.Action)
	}
	if err := command.Run(); err != nil {
		return "", true, restorePhase("service_action", err)
	}
	receipt, err := n.witnessControl(ctx, approved, state)
	if err != nil {
		if ServiceStartupAction(approved.Action) {
			return "", true, restorePhase("startup_readback", err)
		}
		return "", true, restorePhase("readiness", err)
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return "", true, restorePhase("receipt", err)
	}
	if err := publishSiteContent(journal, key+".done", raw); err != nil {
		return "", true, restorePhase("receipt", err)
	}
	return receipt.Result, true, nil
}

func (n nativeRelease) witnessControl(ctx context.Context, approved ProjectReleaseIntent, before projectControlState) (projectControlWitness, error) {
	if ServiceStartupAction(approved.Action) {
		current, err := n.controlState(ctx)
		verified := current.unitRuntime
		// Reload may discard systemd's stopped-unit runtime metadata.
		if before.Active == "inactive" && before.Detail == "dead" && current.Active == "inactive" &&
			current.Detail == "dead" && current.transition == 0 && strings.Trim(current.Invocation, "0") == "" {
			verified.Transition = before.Transition
			verified.Invocation = before.Invocation
		}
		result := n.service(n.unit.SHA256).observedStartup(approved.Action, approved.BaselineSHA256, verified)
		if err != nil || result == "" {
			return projectControlWitness{}, fmt.Errorf("startup readback matches mode=%t active=%t detail=%t invocation=%t transition=%t (cleared=%t): %w",
				serviceStartupResult(approved.Action, current.Startup) != "", current.Active == before.Active, current.Detail == before.Detail,
				current.Invocation == before.Invocation, current.transition == before.transition, current.transition == 0, errors.Join(errProjectControl, err))
		}
		return projectControlWitness{Fingerprint: approved.SHA256, Revision: n.controlRevision(approved.Action, current), Result: result}, nil
	}
	var invocation string
	if approved.Action != "stop" {
		var err error
		invocation, err = n.verifyReadiness(ctx, before.Invocation)
		if err != nil {
			return projectControlWitness{}, err
		}
	}
	current, err := n.controlState(ctx)
	result := projectControlResult(approved.Action, current)
	// systemd 回收停机单元后会清空状态变更时间。
	transitionObserved := current.transition > before.transition || approved.Action == "stop" && current.transition == 0
	if err != nil || !transitionObserved || result == "" || invocation != "" && current.Invocation != invocation {
		return projectControlWitness{}, errors.Join(errProjectControl, err)
	}
	return projectControlWitness{Fingerprint: approved.SHA256, Revision: n.controlRevision(approved.Action, current), Result: result}, nil
}

func (n nativeRelease) observeControl(ctx context.Context, journal *os.Root, key string, marker []byte, approved ProjectReleaseIntent) (string, error) {
	if string(marker) != approved.SHA256 {
		return "", errProjectControl
	}
	raw, err := readSiteDestination(journal, key+".done")
	if err != nil {
		return "", err
	}
	var witness projectControlWitness
	if err := decodeSiteJSON(raw, &witness); err != nil || witness.Fingerprint != approved.SHA256 || !hexDigestPattern.MatchString(witness.Revision) {
		return "", errors.Join(errProjectControl, err)
	}
	current, err := n.controlState(ctx)
	result := projectControlResult(approved.Action, current)
	if err != nil || n.controlRevision(approved.Action, current) != witness.Revision || result == "" || result != witness.Result {
		return "", errors.Join(errProjectControl, err)
	}
	return result, nil
}

func projectControlResult(action string, state projectControlState) string {
	if ServiceStartupAction(action) {
		if state.simpleInstall {
			return serviceStartupResult(action, state.Startup)
		}
		return ""
	}
	if action == "stop" && state.Active == "inactive" && state.Detail == "dead" {
		return "stopped"
	}
	if action != "stop" && state.Active == "active" && state.Detail == "running" {
		return "running"
	}
	return ""
}
