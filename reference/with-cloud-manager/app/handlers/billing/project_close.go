package billinghttp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/app/models"
	billingservice "with-cloud-manager/app/services/billing"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/identity"
)

const ProjectCloseRoute = "/v1/tenants/:tenant/projects/:project/billing/close-verification"

func ProjectCloseHandler(verifier billingservice.ProjectCloseVerifier, logger plumelog.StructuredLogger, buildRevision string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, authenticated := transport.RequestCredential(r)
		if !authenticated {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		if r.URL.RawQuery != "" {
			writeBillingError(w, r, billing.ErrInvalid, logger)
			return
		}
		var manifest billing.ProjectCloseManifest
		digest := sha256.New()
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = struct {
				io.Reader
				io.Closer
			}{io.TeeReader(r.Body, digest), r.Body}
		}
		var raw json.RawMessage
		if err := contract.DecodeJSONRequest(r, &raw, contract.JSONRequestOptions{MaxBytes: billingservice.ProjectCloseManifestLimit}); err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		if err := billingservice.DecodeCloseManifest(raw, &manifest); err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		if manifest.Tenant != router.Param(r, "tenant") || manifest.Project != router.Param(r, "project") {
			writeBillingError(w, r, billing.ErrInvalid, logger)
			return
		}
		report, err := verifier.Verify(r.Context(), token, manifest)
		switch {
		case errors.Is(err, billing.ErrProjectCloseAccountLimit), errors.Is(err, billing.ErrProjectCloseReplayLimit):
			err = contract.NewErrorBuilder().Type(contract.TypeInvalidRequest).Message("billing close is too large for online verification").Build()
		case errors.Is(err, billingservice.ErrProjectCloseBusy):
			w.Header().Set("Retry-After", "2")
			err = contract.NewErrorBuilder().Type(contract.TypeRateLimited).Message("online billing close capacity is busy").Build()
		}
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		evidence := billingservice.ProjectCloseEvidence{ProjectCloseReport: report, ManifestSHA256: hex.EncodeToString(digest.Sum(nil))}
		if buildRevision != "" {
			w.Header().Set(models.BuildRevisionHeader, buildRevision)
		}
		if err := contract.WriteResponse(w, r, http.StatusOK, evidence, nil); err != nil {
			logger.Warn("project billing close response write failed", plumelog.Fields{})
		}
	})
}
