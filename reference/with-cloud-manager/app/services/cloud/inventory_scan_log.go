package cloud

import (
	"io"

	plumelog "github.com/birdordev/plumego/log"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
)

func InventoryScanLogger(output io.Writer) func(inventory.ScanObservation) {
	return inventoryScanLogger(newControllerLogger(output, models.CurrentBuildRevision()))
}

func inventoryScanLogger(logger plumelog.StructuredLogger) func(inventory.ScanObservation) {
	return func(event inventory.ScanObservation) {
		logger.Info(inventory.InventoryScanObservationEvent, plumelog.Fields{"schema_version": 1, "scan": event})
	}
}
