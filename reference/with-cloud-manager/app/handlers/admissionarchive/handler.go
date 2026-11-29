package admissionarchive

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/x/messaging/webhook"

	"with-cloud-manager/internal/delivery"
)

const sinkHeader = "X-Webhook-Id"
const topicHeader = "X-Webhook-Event"
const deliveryHeader = "X-Webhook-Delivery"
const signatureHeader = "X-Webhook-Signature"
const timestampHeader = "X-Webhook-Timestamp"

func New(store delivery.AdmissionArchive, bindings []delivery.ArchiveBinding) (http.Handler, error) {
	if len(bindings) == 0 {
		return nil, delivery.ErrBinding
	}
	h := receiver{store: store, bindings: make(map[string]delivery.ArchiveBinding, len(bindings))}
	for _, binding := range bindings {
		if _, duplicate := h.bindings[binding.Sink]; duplicate || !binding.Valid() {
			return nil, delivery.ErrBinding
		}
		h.bindings[binding.Sink] = binding
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /readyz", h.ready)
	mux.HandleFunc("POST /events", h.receive)
	return mux, nil
}

type receiver struct {
	store    delivery.AdmissionArchive
	bindings map[string]delivery.ArchiveBinding
}

func (h receiver) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if h.store.Ready(ctx) != nil {
		writeError(w, r, contract.TypeUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h receiver) receive(w http.ResponseWriter, r *http.Request) {
	binding, ok := h.bindings[r.Header.Get(sinkHeader)]
	if !ok || !validHeaders(r.Header) {
		writeError(w, r, contract.TypeUnauthorized)
		return
	}
	verified, err := webhook.VerifyHMAC(r, webhook.HMACConfig{
		Secret: []byte(binding.Secret), Header: signatureHeader, Prefix: "v1=", MaxBody: delivery.AdmissionBodyLimit,
		SignedFormat: webhook.PayloadTimestampBody,
		Replay:       webhook.HMACReplayConfig{TimestampHeader: timestampHeader, Tolerance: 5 * time.Minute},
	})
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, r, contract.TypePayloadTooLarge)
			return
		}
		writeError(w, r, contract.TypeUnauthorized)
		return
	}

	request := r.Clone(r.Context())
	request.Body = io.NopCloser(bytes.NewReader(verified.Body))
	request.ContentLength = int64(len(verified.Body))
	topic, deliveryID := r.Header.Get(topicHeader), r.Header.Get(deliveryHeader)
	if topic != delivery.AdmissionTopic {
		var other struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Tenant  string `json:"tenant"`
			Project string `json:"project"`
		}
		if !decode(w, request, &other, true) {
			return
		}
		if other.ID != deliveryID || other.Type != topic || other.Tenant != binding.Tenant || other.Project != binding.Project {
			writeError(w, r, contract.TypeBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	var event delivery.AdmissionEvent
	if !decode(w, request, &event, false) {
		return
	}
	if event.DeliveryID != deliveryID {
		writeError(w, r, contract.TypeBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	switch err := h.store.Record(ctx, binding, event, verified.Body); {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, delivery.ErrArchiveEvent):
		writeError(w, r, contract.TypeBadRequest)
	case errors.Is(err, delivery.ErrArchiveConflict):
		writeError(w, r, contract.TypeConflict)
	default:
		writeError(w, r, contract.TypeUnavailable)
	}
}

func validHeaders(headers http.Header) bool {
	for _, name := range [...]string{sinkHeader, topicHeader, deliveryHeader, signatureHeader, timestampHeader} {
		values := headers.Values(name)
		if len(values) != 1 || values[0] == "" {
			return false
		}
	}
	return true
}

func decode(w http.ResponseWriter, r *http.Request, dst any, allowUnknown bool) bool {
	err := contract.DecodeUniqueJSONRequest(r, dst, contract.JSONRequestOptions{
		MaxBytes: delivery.AdmissionBodyLimit, AllowUnknownFields: allowUnknown,
	})
	if err == nil {
		return true
	}
	if apiErr, ok := contract.AsAPIError(err); ok {
		w.Header().Set("Cache-Control", "no-store")
		_ = contract.WriteError(w, r, apiErr)
	} else {
		writeError(w, r, contract.TypeInternal)
	}
	return false
}

func writeError(w http.ResponseWriter, r *http.Request, kind contract.ErrorType) {
	w.Header().Set("Cache-Control", "no-store")
	_ = contract.WriteError(w, r, contract.NewErrorBuilder().Type(kind).Build())
}
