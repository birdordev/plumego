package assets

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"time"

	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/cmdb"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

const CMDBSnapshotRoute = transport.GovernanceRoute + "/" + models.CMDBSnapshotPath

func CMDBSnapshotHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	slots := snapshotExportSlots{tenants: make(map[string]struct{})}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok || token == "" {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		if r.URL.RawQuery != "" {
			transport.WriteAccountError(w, r, identity.ErrAccountInvalid, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		scope := identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}
		buffer := bufio.NewWriterSize(w, 32<<10)
		stream := cmdb.NewSnapshotWriter(buffer, cmdb.Project{Tenant: scope.Tenant, Project: scope.Project})
		started := false
		admitted := false
		defer func() {
			if admitted {
				slots.release(scope.Tenant)
			}
		}()
		start := func(captured time.Time) error {
			if r.Method != http.MethodHead {
				admitted = slots.acquire(scope.Tenant)
				if !admitted {
					return inventory.ErrSnapshotExportBusy
				}
			}
			w.Header().Set("Content-Type", cmdb.MediaType+"; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(http.StatusOK)
			started = true
			if r.Method == http.MethodHead {
				return nil
			}
			return stream.Start(captured)
		}
		write := stream.Asset
		if r.Method == http.MethodHead {
			write = nil
		}
		err := store.StreamCMDB(ctx, token, scope, start, write)
		if errors.Is(err, inventory.ErrSnapshotExportBusy) && !started {
			writeSnapshotExportBusy(w, r, logger)
			return
		}
		if err != nil && !started {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		if err == nil && write != nil {
			err = errors.Join(stream.Finish(), buffer.Flush())
		}
		if err != nil {
			logger.Warn("CMDB snapshot stream interrupted", plumelog.Fields{})
		}
	})
}

func CMDBSnapshotOpenAPI() openapi.Op {
	return openapi.Op{OperationID: "streamProjectCMDBSnapshot", Security: []openapi.SecurityRequirement{{"serviceBearer": {}}},
		Responses: map[string]openapi.Response{
			"200": {Description: "Project assets and visible topology in a single database snapshot. NDJSON contains manifest, asset, and complete frames in order; the receiver must verify the final frame count and SHA-256.",
				Content: map[string]openapi.MediaType{cmdb.MediaType: {Schema: openapi.String}}},
			"400": {Description: "unsupported query parameters present"},
			"401": {Description: "service credentials missing, invalid, expired, or revoked"},
			"403": {Description: "no project read permission"},
			"429": {Description: "The tenant is exporting a snapshot or this replica has no free CMDB download slot. Includes Retry-After and X-Cloud-Manager-Export-Admission: busy."},
			"503": {Description: "unable to start reading the snapshot"},
		}}
}
