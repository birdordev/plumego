package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/fleet"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/delivery"
)

var errNodeAlertDeliveryUnverified = errors.New("node alert delivery was not verified")

type nodeAlertDrillManifest struct {
	Plan              fleet.Plan                 `json:"plan"`
	PlanSHA           string                     `json:"plan_sha256"`
	Scenario          string                     `json:"scenario"`
	Node              string                     `json:"node"`
	Require20         bool                       `json:"require_20"`
	MaximumRecoveryMS int64                      `json:"maximum_recovery_ms"`
	MaximumAPIReadMS  int64                      `json:"maximum_api_read_ms"`
	Baseline          fleet.DrillSample          `json:"baseline"`
	Failure           fleet.DrillSample          `json:"failure"`
	Recovered         fleet.DrillSample          `json:"recovered"`
	Delivery          delivery.NodeAlertManifest `json:"delivery"`
}

func verifyNodeAlertReceipts(ctx context.Context, store delivery.Store, dest delivery.Destination, in io.Reader, out io.Writer) error {
	raw, err := projecthttp.ReadInput(in, 256<<10)
	if err != nil {
		return fmt.Errorf("%w: %v", delivery.ErrNodeAlertManifest, err)
	}
	var manifest nodeAlertDrillManifest
	if !models.DecodeUniqueJSONObject(raw, &manifest, true) {
		return delivery.ErrNodeAlertManifest
	}
	drill, window, err := manifest.checkDrill()
	if err != nil {
		return err
	}
	report, err := store.VerifyNodeAlertDelivery(ctx, dest, manifest.Delivery, window)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(out).Encode(struct {
		PlanSHA  string                   `json:"plan_sha256"`
		Drill    fleet.DrillReport        `json:"drill"`
		Delivery delivery.NodeAlertReport `json:"delivery"`
	}{PlanSHA: manifest.PlanSHA, Drill: drill, Delivery: report}); err != nil {
		return err
	}
	if !report.Passed {
		return errNodeAlertDeliveryUnverified
	}
	return nil
}

func (m nodeAlertDrillManifest) checkDrill() (fleet.DrillReport, delivery.NodeAlertWindow, error) {
	switch m.Scenario {
	case "agent-loss", "server-loss", "api-failover":
	default:
		return fleet.DrillReport{}, delivery.NodeAlertWindow{}, delivery.ErrNodeAlertManifest
	}
	if m.MaximumRecoveryMS <= 0 || m.MaximumRecoveryMS > math.MaxInt64/int64(time.Millisecond) ||
		m.PlanSHA != m.Baseline.PlanSHA || m.Plan.Tenant != m.Delivery.Tenant ||
		m.Plan.Project != m.Delivery.Project || m.Plan.Site != m.Delivery.Site {
		return fleet.DrillReport{}, delivery.NodeAlertWindow{}, delivery.ErrNodeAlertManifest
	}
	if err := m.Plan.Validate(); err != nil {
		return fleet.DrillReport{}, delivery.NodeAlertWindow{}, fmt.Errorf("%w: %v", delivery.ErrNodeAlertManifest, err)
	}
	drill, err := fleet.CheckDrill(m.Plan, m.Scenario, m.Node, time.Duration(m.MaximumRecoveryMS)*time.Millisecond,
		m.MaximumAPIReadMS, m.Require20, m.Baseline, m.Failure, m.Recovered)
	if err != nil {
		return drill, delivery.NodeAlertWindow{}, fmt.Errorf("%w: %v", delivery.ErrNodeAlertManifest, err)
	}
	for _, node := range m.Baseline.Observation.Nodes {
		if node.Name == m.Node {
			return drill, delivery.NodeAlertWindow{NodeUID: node.UID, BaselineAt: m.Baseline.Observation.At,
				FailureAt: m.Failure.Observation.At, RecoveredAt: m.Recovered.Observation.At}, nil
		}
	}
	return drill, delivery.NodeAlertWindow{}, delivery.ErrNodeAlertManifest
}
