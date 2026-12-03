package provider

import (
	"context"
	"time"
)

const (
	StageBareMetalPXE  = "stage-bare-metal-pxe"
	CancelBareMetalPXE = "cancel-bare-metal-pxe"
)

const BootOverrideAlreadyInState FailureKind = "boot_override_already_in_state"

// BareMetalDispatch 返回 BMC 建议首次只读核验的最早时刻。
type BareMetalDispatch func(context.Context) (time.Time, error)

type BareMetalPowerPreparer interface {
	PrepareBareMetalPower(context.Context, Scope, string, string) (BareMetalDispatch, error)
}

type BareMetalBootOperator interface {
	PrepareBareMetalPXE(context.Context, Scope, string, string) (BareMetalDispatch, error)
	ObserveBareMetalPXE(context.Context, Scope, string, string) (bool, error)
}

type BareMetalDeploymentOperator interface {
	PrepareBareMetalDeploymentBoot(context.Context, Scope, string) (BareMetalDispatch, error)
	ObserveBareMetalDeploymentBoot(context.Context, Scope, string) (bool, error)
}
