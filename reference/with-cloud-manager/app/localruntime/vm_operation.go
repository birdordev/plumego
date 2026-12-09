package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const VMUsage = "local-vm plan PROFILE {colima-profile,lima-vm} NAME {start,stop}"

type VMPlan struct {
	OperationPlan
	CurrentState string `json:"current_state"`
}

func ValidVMCommand(args []string) bool {
	return len(args) == 5 && args[0] == "plan" && cleanAbsolute(args[1]) &&
		(args[2] == "colima-profile" || args[2] == "lima-vm") &&
		validLabel.MatchString(args[3]) && (args[4] == "start" || args[4] == "stop")
}

func RunVM(ctx context.Context, args []string, output io.Writer) error {
	if !ValidVMCommand(args) {
		return ErrInvalid
	}
	config, err := readCollectorConfig(args[1])
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	request := OperationPlan{Kind: args[2], Target: args[3], Action: args[4]}
	plan, err := planVM(ctx, config, request)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(plan)
}

func vmForOperation(cfg collectorConfig, kind string) *vmSource {
	switch kind {
	case "colima-profile":
		return cfg.Colima
	case "lima-vm":
		return cfg.Lima
	default:
		return nil
	}
}

var errVMPlan = errors.New("cannot verify approved local virtual machine")

func planVM(ctx context.Context, config collectorConfig, plan OperationPlan) (VMPlan, error) {
	source := vmForOperation(config, plan.Kind)
	if source == nil || source.ManagedHome == "" || !hasName(source.Names, plan.Target) {
		return VMPlan{}, errVMPlan
	}
	filename := "colima.yaml"
	if plan.Kind == "lima-vm" {
		filename = "lima.yaml"
	}
	path := filepath.Join(source.ManagedHome, plan.Target, filename)
	settings, err := privateFile(path, 256<<10)
	if err != nil {
		return VMPlan{}, errVMPlan
	}
	realHome, err := filepath.EvalSymlinks(source.ManagedHome)
	if err != nil {
		return VMPlan{}, errVMPlan
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != filepath.Join(realHome, plan.Target, filename) {
		return VMPlan{}, errVMPlan
	}
	plan.SHA256, plan.Version = "", ""
	plan.ArtifactSHA256 = digest(settings)
	raw, err := json.Marshal(struct {
		OperationPlan
		Binary string
		Home   string
	}{plan, source.Binary, source.ManagedHome})
	if err != nil {
		return VMPlan{}, err
	}
	plan.SHA256 = digest(raw)
	items, err := collectVMs(ctx, vmSource{Binary: source.Binary, Names: []string{plan.Target}, ManagedHome: source.ManagedHome}, plan.Kind)
	if err != nil || len(items) != 1 {
		return VMPlan{}, errVMPlan
	}
	latest, err := privateFile(path, 256<<10)
	if err != nil || digest(latest) != plan.ArtifactSHA256 {
		return VMPlan{}, errVMPlan
	}
	return VMPlan{OperationPlan: plan, CurrentState: items[0].State}, nil
}

func vmOperation(ctx context.Context, config collectorConfig, op Operation, execute bool, beforeWrite operationGate) (string, bool) {
	plan, err := planVM(ctx, config, op.Plan)
	if err != nil || plan.OperationPlan != op.Plan {
		return "", false
	}
	if op.Plan.matchesState(plan.CurrentState) || !execute {
		return plan.CurrentState, false
	}
	if plan.CurrentState != "running" && plan.CurrentState != "stopped" {
		return "", false
	}
	source := vmForOperation(config, op.Plan.Kind)
	args := []string{op.Plan.Action, op.Plan.Target}
	if op.Plan.Kind == "lima-vm" {
		args = append(args, "--tty=false")
	} else if op.Plan.Action == "start" {
		args = append(args, "--activate=false")
	}
	env, err := vmCommandEnv(*source, op.Plan.Kind)
	if err != nil {
		return "", false
	}
	cmd := exec.CommandContext(ctx, source.Binary, args...)
	cmd.Env = env
	cmd.WaitDelay = time.Second
	if !beforeWrite.allowed(ctx) {
		return "", false
	}
	commandErr := cmd.Run()
	final, err := planVM(ctx, config, op.Plan)
	if err != nil || final.OperationPlan != op.Plan || commandErr != nil && !op.Plan.matchesState(final.CurrentState) {
		return "", true
	}
	return final.CurrentState, true
}

func vmCommandEnv(source vmSource, kind string) ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errObservation
	}
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "LC_ALL=C"}
	if source.ManagedHome == "" {
		return env, nil
	}
	key := "COLIMA_HOME"
	if kind == "lima-vm" {
		key = "LIMA_HOME"
	}
	return append(env, key+"="+source.ManagedHome), nil
}
