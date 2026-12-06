package commands

import (
	"crypto/sha256"
	"maps"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/delivery"
)

type verifiedRecoveryEffect struct {
	status, account, region, action, resourceKind, assetID, volumeID string
	acceptedAt                                                       time.Time
	terminalAt                                                       time.Time
}

func verifiedRecoveryReceipts(archive releaseArchive, files releaseRecoveryArchive, timeline releaseRecoveryTimeline, expectedSHA256 string,
	representatives map[string]releaseVerifiedOperation,
) map[string]verifiedRecoveryEffect {
	manifestData, manifestOK := archive.readVerified(files.ReceiptManifest)
	reportData, reportOK := archive.readVerified(files.ReceiptReport)
	var manifest delivery.ReceiptManifest
	var report delivery.Reconciliation
	if !manifestOK || !reportOK || !models.DecodeUniqueJSONObject(manifestData, &manifest, true) || !models.DecodeUniqueJSONObject(reportData, &report, true) {
		return nil
	}
	if !report.Clean || !releaseIdentifier(manifest.Sink) || manifest.Sink != report.Sink ||
		manifest.Tenant != timeline.Tenant || manifest.Project != timeline.Project || report.Tenant != manifest.Tenant ||
		report.Project != manifest.Project || !validRecoveryReceiptWindow(manifest, report, timeline) {
		return nil
	}
	if len(manifest.ExpectedEffects) < 2 || len(manifest.ExpectedEffects) > delivery.MaxReconcileReceipts ||
		len(manifest.Receipts) < len(manifest.ExpectedEffects) || len(manifest.Receipts) > delivery.MaxReconcileReceipts ||
		len(report.ExpectedEffects) != len(manifest.ExpectedEffects) || len(report.Items) != len(manifest.Receipts) {
		return nil
	}
	verified := verifiedRecoveryReceiptItems(manifest, report, timeline.ConfirmedOperation, representatives)
	if verified == nil {
		return nil
	}
	expected := make(map[string]string, len(manifest.ExpectedEffects))
	for i, effect := range manifest.ExpectedEffects {
		check := report.ExpectedEffects[i]
		if !releaseIdentifier(effect.OperationID) || expected[effect.OperationID] != "" ||
			(effect.Status != "succeeded" && effect.Status != "failed") || check.ExpectedTerminalEffect != effect ||
			check.State != "verified" || check.SourceStatus != effect.Status || verified[effect.OperationID].status != effect.Status {
			return nil
		}
		expected[effect.OperationID] = effect.Status
	}
	if expected[timeline.ConfirmedOperation] != "succeeded" || expected[timeline.RecoveredOperation] != "succeeded" ||
		recoveryExpectedEffectsSHA256(expected) != expectedSHA256 {
		return nil
	}
	for operationID := range verified {
		if _, approved := expected[operationID]; !approved {
			delete(verified, operationID)
		}
	}
	return verified
}

func recoveryExpectedEffectsSHA256(expected map[string]string) string {
	var entries strings.Builder
	for _, id := range slices.Sorted(maps.Keys(expected)) {
		entries.WriteString(id)
		entries.WriteByte('\t')
		entries.WriteString(expected[id])
		entries.WriteByte('\n')
	}
	return releaseSHA256([]byte(entries.String()))
}

func validRecoveryReceiptWindow(manifest delivery.ReceiptManifest, report delivery.Reconciliation, timeline releaseRecoveryTimeline) bool {
	if manifest.Coverage == nil || report.Coverage == nil {
		return false
	}
	from, until := manifest.Coverage.From, manifest.Coverage.Until
	return !from.IsZero() && from.Before(until) && !from.After(timeline.RecoveryPointAt) && !until.Before(timeline.CloudReconciledAt) &&
		report.Coverage.From.Equal(from) && report.Coverage.Until.Equal(until) && !report.CheckedAt.Before(until) &&
		report.CheckedAt.Before(timeline.ThawedAt)
}

func verifiedRecoveryReceiptItems(manifest delivery.ReceiptManifest, report delivery.Reconciliation, confirmed string,
	representatives map[string]releaseVerifiedOperation,
) map[string]verifiedRecoveryEffect {
	seen := make(map[string]bool, len(manifest.Receipts))
	counts := make(map[string]int)
	verified := make(map[string]verifiedRecoveryEffect, len(manifest.Receipts))
	for i, receipt := range manifest.Receipts {
		item := report.Items[i]
		kind, status, ok := strings.Cut(receipt.Type, ".operation.")
		if !ok || !releaseIdentifier(kind) || (status != "succeeded" && status != "failed") ||
			!releaseIdentifier(receipt.OperationID) || !releaseIdentifier(receipt.DeliveryID) || seen[receipt.DeliveryID] ||
			receipt.EffectID != "cmp-op-final-v1:"+receipt.OperationID || !validReleaseHex(receipt.BodySHA256, sha256.Size) ||
			receipt.OccurredAt == nil || receipt.OccurredAt.Before(manifest.Coverage.From) || !receipt.OccurredAt.Before(manifest.Coverage.Until) ||
			item.OperationID != receipt.OperationID || item.EffectID != receipt.EffectID || item.DeliveryID != receipt.DeliveryID ||
			item.SourceStatus != status || !releaseIdentifier(item.SourceDelivery) {
			return nil
		}
		acceptedAt, terminalAt := item.SourceAcceptedAt, item.SourceOccurredAt
		if observation, required := representatives[item.OperationID]; required {
			if !matchesLiveRecoveryReceipt(receipt, item.State, observation) ||
				(acceptedAt != nil && !acceptedAt.Equal(observation.operation.CreatedAt)) ||
				(terminalAt != nil && !terminalAt.Equal(observation.terminalEvent.RecordedAt)) {
				return nil
			}
			acceptedAt, terminalAt = &observation.operation.CreatedAt, &observation.terminalEvent.RecordedAt
		}
		if acceptedAt == nil || terminalAt == nil || acceptedAt.IsZero() || terminalAt.IsZero() ||
			terminalAt.After(report.CheckedAt) || receipt.OccurredAt.Before(*acceptedAt) {
			return nil
		}
		switch item.State {
		case "matched":
			if item.SourceDelivery != item.DeliveryID || !receipt.OccurredAt.Equal(*terminalAt) {
				return nil
			}
		case "regenerated":
			if item.SourceDelivery == item.DeliveryID || item.OperationID == confirmed || receipt.OccurredAt.After(*terminalAt) {
				return nil
			}
		default:
			return nil
		}
		effect := verifiedRecoveryEffect{status: status, account: receipt.Account, region: receipt.Region,
			action: receipt.Action, resourceKind: kind, assetID: receipt.Asset, volumeID: receipt.Volume,
			acceptedAt: acceptedAt.UTC(), terminalAt: terminalAt.UTC()}
		if previous, exists := verified[item.OperationID]; exists {
			if previous.terminalAt.After(effect.terminalAt) {
				effect.terminalAt = previous.terminalAt
			}
			previous.terminalAt = effect.terminalAt
			if previous != effect {
				return nil
			}
		}
		seen[receipt.DeliveryID] = true
		counts[item.State]++
		verified[item.OperationID] = effect
	}
	if !maps.Equal(counts, report.Counts) {
		return nil
	}
	return verified
}

func matchesLiveRecoveryReceipt(receipt delivery.TerminalReceipt, state string, observed releaseVerifiedOperation) bool {
	op := observed.operation
	if receipt.OperationID != op.ID || receipt.Account != op.Account || receipt.Region != op.Region || receipt.Action != op.Action ||
		receipt.Asset != op.AssetID || receipt.Volume != op.VolumeID || receipt.Type != string(op.ResourceKind)+".operation."+op.Status {
		return false
	}
	if state != "regenerated" {
		return true
	}
	// 代表操作还要核对原始派发时间，本地终态上限由逐条回执校验处理。
	dispatchedAt := observed.dispatchEvent.RecordedAt
	return !dispatchedAt.IsZero() && !receipt.OccurredAt.Before(dispatchedAt)
}
