package kvmapp

import (
	"context"
	"errors"
	"io"
	"net/url"

	"with-cloud-manager/internal/kvm"
)

func runKVMStartJob(ctx context.Context, api KVMVMAPI, target *url.URL, agent kvm.AgentIdentity, job kvm.VM, output io.Writer, runner KVMVMRunner) error {
	if job.State == "powering_on" || job.State == "restart_starting" {
		return observeKVMStart(ctx, api, target, agent, job, output, runner.Read)
	}
	if err := verifyKVMStart(ctx, api, target, agent, job, output, runner); err != nil {
		return err
	}
	next := "powering_on"
	if job.State == "restart_start_queued" {
		next = "restart_starting"
	}
	job, err := armKVMJob(ctx, api, target, agent, job, next)
	if err != nil {
		return err
	}
	if err := verifyKVMStart(ctx, api, target, agent, job, output, runner); err != nil {
		return err
	}
	_, writeErr := runner.Write(ctx, "start", job.ID)
	return errors.Join(writeErr, observeKVMStart(ctx, api, target, agent, job, output, runner.Read))
}

func verifyKVMStart(ctx context.Context, api KVMVMAPI, target *url.URL, agent kvm.AgentIdentity, job kvm.VM, output io.Writer, runner KVMVMRunner) error {
	if err := validateKVMVolume(ctx, runner, job); err != nil {
		return err
	}
	observed, err := inspectPersistentKVMVM(ctx, runner.Read, job)
	if err != nil {
		return err
	}
	state := observed.state
	if state == "defined" {
		info, err := runner.Read(ctx, "dominfo", job.ID)
		if err != nil {
			return err
		}
		if inactiveKVMDomainInfoMatches(string(info), job.ID) {
			return nil
		}
	}
	if state != "absent" {
		state = "mismatch"
	}
	return errors.Join(ErrKVMUnsafeTarget, submitKVMObservation(ctx, api, target, agent, job, state, output))
}

func observeKVMStart(ctx context.Context, api KVMVMAPI, target *url.URL, agent kvm.AgentIdentity, job kvm.VM, output io.Writer, read VirshReader) error {
	observed, err := inspectPersistentKVMVM(ctx, read, job)
	if err != nil {
		return err
	}
	if observed.state == "running" {
		if err := validateKVMNetwork(ctx, read, job); err != nil {
			return err
		}
	}
	return submitKVMObservation(ctx, api, target, agent, job, observed.state, output)
}
