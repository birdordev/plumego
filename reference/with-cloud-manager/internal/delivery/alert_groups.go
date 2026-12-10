package delivery

import (
	"crypto/sha256"

	"with-cloud-manager/internal/alerts"
)

func groupedDestination(dest Destination, cfg Config) (Destination, error) {
	if cfg.AlertGroup == "" {
		return dest, nil
	}
	if !cfg.IncludeAlerts || !alerts.ValidGroupID(cfg.AlertGroup) {
		return Destination{}, ErrBinding
	}
	dest.alertGroup = cfg.AlertGroup
	binding := append([]byte("alert-group\x00"), dest.endpointHash[:]...)
	dest.endpointHash = sha256.Sum256(append(binding, dest.alertGroup...))
	return dest, nil
}
