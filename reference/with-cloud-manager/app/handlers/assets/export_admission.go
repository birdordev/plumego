package assets

import (
	"net/http"
	"sync"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/app/models"
)

const snapshotExportReplicaLimit = 2

type snapshotExportSlots struct {
	mu      sync.Mutex
	tenants map[string]struct{}
}

func (s *snapshotExportSlots) acquire(tenant string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, active := s.tenants[tenant]; active || len(s.tenants) >= snapshotExportReplicaLimit {
		return false
	}
	s.tenants[tenant] = struct{}{}
	return true
}

func (s *snapshotExportSlots) release(tenant string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tenants, tenant)
}

func writeSnapshotExportBusy(w http.ResponseWriter, r *http.Request, logger plumelog.StructuredLogger) {
	w.Header().Set(models.AssetExportAdmission, models.AssetExportBusy)
	w.Header().Set("Retry-After", "2")
	transport.WriteAccountError(w, r, contract.NewErrorBuilder().Type(contract.TypeRateLimited).
		Message("inventory snapshot export capacity is busy").Build(), logger)
}
