package ticketbridge

import (
	"bytes"
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/x/messaging/webhook"

	bridge "with-cloud-manager/app/services/ticketbridge"
)

const maxBody = 8192
const signatureHeader = "X-Webhook-Signature"
const timestampHeader = "X-Webhook-Timestamp"

var sinkPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

type SigningConfig struct {
	SinkID         string `json:"sink_id"`
	RequestSecret  string `json:"request_secret"`
	DecisionSecret string `json:"decision_secret"`
}

func New(service bridge.Bridge, signing SigningConfig) (http.Handler, error) {
	if !sinkPattern.MatchString(signing.SinkID) || !validSecret(signing.RequestSecret) ||
		!validSecret(signing.DecisionSecret) ||
		subtle.ConstantTimeCompare([]byte(signing.RequestSecret), []byte(signing.DecisionSecret)) == 1 {
		return nil, bridge.ErrConfig
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("POST /events", func(w http.ResponseWriter, r *http.Request) {
		if !exactHeader(r.Header, "X-Webhook-Id", signing.SinkID) || len(r.Header.Values("X-Webhook-Event")) != 1 ||
			len(r.Header.Values("X-Webhook-Delivery")) != 1 || r.Header.Get("X-Webhook-Delivery") == "" {
			writeBridgeError(w, r, contract.TypeUnauthorized, "invalid change ticket signature or destination")
			return
		}
		deliveryID, topic := r.Header.Get("X-Webhook-Delivery"), r.Header.Get("X-Webhook-Event")
		if topic != bridge.RequestTopic {
			var envelope struct {
				bridge.Scope
				ID   string `json:"id"`
				Type string `json:"type"`
			}
			if readSignedJSON(w, r, signing.RequestSecret, &envelope, true) {
				if !service.AcceptsScope(envelope.Scope) || envelope.ID != deliveryID || envelope.Type != topic || envelope.Type == "" {
					finish(w, r, bridge.ErrInvalid)
					return
				}
				finish(w, r, nil)
			}
			return
		}
		var event bridge.Event
		if readSignedJSON(w, r, signing.RequestSecret, &event, false) {
			finish(w, r, service.Receive(r.Context(), event, deliveryID))
		}
	})
	mux.HandleFunc("POST /decisions", func(w http.ResponseWriter, r *http.Request) {
		var notice bridge.DecisionNotice
		if readSignedJSON(w, r, signing.DecisionSecret, &notice, false) {
			finish(w, r, service.ReportDecision(r.Context(), notice))
		}
	})
	return mux, nil
}

func validSecret(secret string) bool {
	return len(secret) >= 32 && len(secret) <= 512 && strings.TrimSpace(secret) == secret
}

func exactHeader(headers http.Header, key, expected string) bool {
	values := headers.Values(key)
	return len(values) == 1 && values[0] == expected
}

func readSignedJSON(w http.ResponseWriter, r *http.Request, secret string, dst any, allowUnknown bool) bool {
	if len(r.Header.Values(signatureHeader)) != 1 || len(r.Header.Values(timestampHeader)) != 1 {
		writeBridgeError(w, r, contract.TypeUnauthorized, "invalid change ticket signature")
		return false
	}
	result, err := webhook.VerifyHMAC(r, webhook.HMACConfig{
		Secret: []byte(secret), Header: signatureHeader, Prefix: "v1=", MaxBody: maxBody,
		SignedFormat: webhook.PayloadTimestampBody,
		Replay:       webhook.HMACReplayConfig{TimestampHeader: timestampHeader, Tolerance: 5 * time.Minute},
	})
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			writeBridgeError(w, r, contract.TypePayloadTooLarge, "change ticket body exceeds its limit")
			return false
		}
		writeBridgeError(w, r, contract.TypeUnauthorized, "invalid change ticket signature")
		return false
	}
	verified := r.Clone(r.Context())
	verified.Body = io.NopCloser(bytes.NewReader(result.Body))
	verified.ContentLength = int64(len(result.Body))
	if err := contract.DecodeUniqueJSONRequest(verified, dst, contract.JSONRequestOptions{MaxBytes: maxBody, AllowUnknownFields: allowUnknown}); err != nil {
		if apiErr, ok := contract.AsAPIError(err); ok {
			_ = contract.WriteError(w, r, apiErr)
		} else {
			writeBridgeError(w, r, contract.TypeInternal, "change ticket request could not be decoded")
		}
		return false
	}
	return true
}

func finish(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, bridge.ErrInvalid):
		writeBridgeError(w, r, contract.TypeBadRequest, "invalid change ticket notification or scope")
	case errors.Is(err, bridge.ErrConflict):
		writeBridgeError(w, r, contract.TypeConflict, "change ticket binding or revision conflict")
	default:
		writeBridgeError(w, r, contract.TypeUnavailable, "change ticket provider unavailable")
	}
}

func writeBridgeError(w http.ResponseWriter, r *http.Request, kind contract.ErrorType, message string) {
	w.Header().Set("Cache-Control", "no-store")
	_ = contract.WriteError(w, r, contract.NewErrorBuilder().Type(kind).Message(message).Build())
}
