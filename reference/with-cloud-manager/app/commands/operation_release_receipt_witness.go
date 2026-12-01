package commands

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"with-cloud-manager/app/models"
)

const maxReleaseReceiptLossWitness = 16 << 10

type releaseReceiptLossWitness struct {
	PolicySHA256       string                    `json:"policy_sha256"`
	Case               string                    `json:"case"`
	Operation          string                    `json:"operation_id"`
	Provider           string                    `json:"provider"`
	Account            string                    `json:"account"`
	Region             string                    `json:"region"`
	Action             string                    `json:"action"`
	AssetID            string                    `json:"asset_id"`
	ProviderAPIVersion string                    `json:"provider_api_version"`
	ObservedFrom       time.Time                 `json:"observed_from"`
	ObservedUntil      time.Time                 `json:"observed_until"`
	Writes             []releaseReceiptLossWrite `json:"write_attempts"`
	Readback           releaseReceiptLossRead    `json:"readback"`
	Version            int                       `json:"version"`
}

type releaseReceiptLossWrite struct {
	RequestSHA256    string    `json:"request_sha256"`
	ReceiptSHA256    string    `json:"provider_receipt_sha256"`
	RequestAt        time.Time `json:"requested_at"`
	AcceptedAt       time.Time `json:"provider_accepted_at"`
	ReplyDiscardedAt time.Time `json:"reply_discarded_at"`
}

type releaseReceiptLossRead struct {
	RequestAt  time.Time `json:"requested_at"`
	ObservedAt time.Time `json:"observed_at"`
	State      string    `json:"power_state"`
}

type releaseReceiptLossWitnessResult struct {
	Issue  string `json:"issue,omitempty"`
	Passed bool   `json:"passed"`
}

func validReleaseReceiptLossWitnessPolicy(policy operationReleasePolicy, c operationReleaseCase) bool {
	return c.ReceiptLossWitnessKey == "" || (c.RequireReceiptLossReadback && c.ProviderAPIVersion != "" &&
		validReleaseHex(c.ReceiptLossWitnessKey, ed25519.PublicKeySize) &&
		!strings.EqualFold(c.ReceiptLossWitnessKey, policy.ReviewerPublicKey))
}

func releaseRecordedProviderReceipts(cases []operationReleaseCase, records map[string]operationEvidenceRecord) map[[4]string]bool {
	result := make(map[[4]string]bool, len(cases))
	for _, c := range cases {
		if receipt := records[c.Name].ProviderRequestID; receipt != "" {
			result[[4]string{c.Provider, c.Account, c.Region, releaseSHA256([]byte(receipt))}] = true
		}
	}
	return result
}

func verifyReleaseReceiptLossWitness(archive releaseArchive, policyDigest string, policy operationReleasePolicy,
	c operationReleaseCase, entry operationEvidenceRecord, verified releaseVerifiedOperation, receipts map[[4]string]bool) releaseReceiptLossWitnessResult {
	raw, rawOK := archive.readVerifiedWithin(entry.RawResult, maxReleaseReceiptLossWitness)
	signature, signatureOK := archive.readVerifiedWithin(*entry.ReceiptLossWitnessSignature, ed25519.SignatureSize)
	if !rawOK || !signatureOK || len(signature) != ed25519.SignatureSize {
		return releaseReceiptLossWitnessResult{Issue: "receipt_loss_witness_archive_unverified"}
	}
	key, err := hex.DecodeString(c.ReceiptLossWitnessKey)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(ed25519.PublicKey(key), raw, signature) {
		return releaseReceiptLossWitnessResult{Issue: "receipt_loss_witness_signature_unverified"}
	}
	var witness releaseReceiptLossWitness
	if !models.DecodeUniqueJSONObject(raw, &witness, true) ||
		!witness.matches(policyDigest, policy, c, entry, verified) {
		return releaseReceiptLossWitnessResult{Issue: "receipt_loss_witness_mismatch"}
	}
	scoped := [4]string{c.Provider, c.Account, c.Region, witness.Writes[0].ReceiptSHA256}
	if receipts[scoped] {
		return releaseReceiptLossWitnessResult{Issue: "receipt_loss_witness_receipt_reused"}
	}
	receipts[scoped] = true
	return releaseReceiptLossWitnessResult{Passed: true}
}

func (w releaseReceiptLossWitness) matches(policyDigest string, policy operationReleasePolicy, c operationReleaseCase,
	entry operationEvidenceRecord, verified releaseVerifiedOperation) bool {
	if w.Version != 1 || w.PolicySHA256 != policyDigest || w.Case != c.Name || w.Operation != entry.Operation ||
		w.Provider != c.Provider || w.Account != c.Account || w.Region != c.Region || w.Action != c.Action ||
		w.AssetID != entry.AssetID || w.ProviderAPIVersion != c.ProviderAPIVersion || len(w.Writes) != 1 ||
		w.ObservedFrom.Before(policy.From) || w.ObservedUntil.After(policy.Until) {
		return false
	}
	write := w.Writes[0]
	if !validReleaseHex(write.RequestSHA256, sha256.Size) || !validReleaseHex(write.ReceiptSHA256, sha256.Size) {
		return false
	}
	expectedState := "stopped"
	if c.Action == "start" {
		expectedState = "running"
	}
	if w.Readback.State != expectedState {
		return false
	}
	var previous time.Time
	for _, instant := range [...]time.Time{w.ObservedFrom, verified.dispatchEvent.RecordedAt, write.RequestAt, write.AcceptedAt, write.ReplyDiscardedAt,
		verified.receiptLossEvent.RecordedAt, w.Readback.RequestAt, w.Readback.ObservedAt, verified.terminalEvent.RecordedAt, w.ObservedUntil} {
		if instant.IsZero() || instant.Before(previous) {
			return false
		}
		previous = instant
	}
	return true
}
