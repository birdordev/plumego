package commands

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"slices"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/nativeconsole"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func projectIsolationChecks(project *url.URL, scope, peer projectIsolationScope) []projectIsolationCheck {
	coordinates := url.Values{"account": {scope.Account}, "region": {scope.Region}}
	detail := project.JoinPath("assets", "instances", url.PathEscape(scope.Instance), "power-management")
	detail.RawQuery = coordinates.Encode()
	coordinates.Set("kind", string(provider.Instance))
	coordinates.Set("limit", "200")
	list := project.JoinPath("assets")
	list.RawQuery = coordinates.Encode()
	coordinates.Set("q", scope.Instance)
	search := project.JoinPath("assets")
	search.RawQuery = coordinates.Encode()
	export := project.JoinPath("assets", "export")
	coordinates.Del("limit")
	export.RawQuery = coordinates.Encode()
	operation := project.JoinPath("operations", url.PathEscape(scope.Operation))
	events := operation.JoinPath("events")
	events.RawQuery = "limit=1"
	var first operations.OperationEvent
	assetList := isolationJSON(func(page inventory.Assets) bool {
		return slices.ContainsFunc(page.Items, scope.matchesInstance) && !slices.ContainsFunc(page.Items, peer.matchesInstance)
	})
	matchOperation := func(op operations.Operation) bool {
		return op.ID == scope.Operation && op.Account == scope.Account && op.Region == scope.Region && op.AssetID == scope.Instance
	}
	return []projectIsolationCheck{
		{name: "asset_list", media: "application/json", target: list, verify: assetList},
		{name: "asset_search", media: "application/json", target: search, verify: assetList},
		{name: "asset_export", media: "text/csv", target: export, verify: isolationAssetCSV(scope, peer)},
		{name: "asset_detail", media: "application/json", target: detail, member: true, verify: isolationJSON(func(mode inventory.PowerManagement) bool {
			return mode.OwnershipRevision > 0 && slices.Contains([]string{"account", "platform", "observe", "external"}, mode.Mode) &&
				(mode.Coverage == "power" || mode.Coverage == "lifecycle")
		})},
		{name: "operation_detail", media: "application/json", target: operation, member: true, verify: isolationJSON(matchOperation)},
		{name: "operation_events", media: "application/json", target: events, member: true, verify: isolationJSON(func(page operations.EventPage) bool {
			if len(page.Events) != 1 || page.Events[0].Sequence < 1 || !operations.ValidEventCursorFingerprint(page.Events[0].CursorFingerprint) {
				return false
			}
			first = page.Events[0]
			return true
		})},
		{name: "operation_stream", media: "text/event-stream", target: operation.JoinPath("events", "stream"), member: true, verify: func(body io.Reader) bool {
			if first.Sequence == 0 {
				return false
			}
			var result isolationEventWitness
			var cursor operations.EventCursor
			_, err := consumeOperationWatch(io.LimitReader(body, isolationBodyLimit), &cursor, &result)
			return errors.Is(err, errIsolationFirstEvent) && result.event.Sequence == first.Sequence && result.event.Status == first.Status &&
				result.event.RecordedAt.Equal(first.RecordedAt) && result.event.CursorFingerprint == first.CursorFingerprint
		}},
		{name: "batch_receipt", media: "application/json", target: project.JoinPath("operation-batches", url.PathEscape(scope.Batch)), member: true,
			verify: isolationJSON(func(batch operations.BatchReceipt) bool {
				return batch.ID == scope.Batch && slices.ContainsFunc(batch.Operations, matchOperation) &&
					!slices.ContainsFunc(batch.Operations, func(op operations.Operation) bool { return op.ID == peer.Operation })
			})},
		{name: "console_grant", media: "application/json", target: project.JoinPath("console-grants", url.PathEscape(scope.ConsoleGrant)), member: true,
			verify: isolationJSON(func(grant nativeconsole.Grant) bool {
				return grant.ID == scope.ConsoleGrant && grant.Account == scope.Account && grant.Region == scope.Region && grant.AssetID == scope.Instance
			})},
	}
}

func (s projectIsolationScope) matchesInstance(asset inventory.Asset) bool {
	return asset.Account == s.Account && asset.Region == s.Region && asset.ID == s.Instance && asset.Kind == provider.Instance
}

func isolationJSON[T any](verify func(T) bool) func(io.Reader) bool {
	return func(body io.Reader) bool {
		raw, err := io.ReadAll(io.LimitReader(body, isolationBodyLimit+1))
		var envelope struct {
			Data T `json:"data"`
		}
		return err == nil && len(raw) <= isolationBodyLimit && models.DecodeUniqueJSONObject(raw, &envelope, false) && verify(envelope.Data)
	}
}

func isolationAssetCSV(target, peer projectIsolationScope) func(io.Reader) bool {
	return func(body io.Reader) bool {
		raw, err := io.ReadAll(io.LimitReader(body, isolationBodyLimit+1))
		if err != nil || len(raw) > isolationBodyLimit {
			return false
		}
		reader := csv.NewReader(bytes.NewReader(raw))
		header, err := reader.Read()
		if err != nil || len(header) < 4 || !slices.Equal(header[:4], []string{"account", "region", "kind", "id"}) {
			return false
		}
		found := false
		for {
			row, err := reader.Read()
			if err == io.EOF {
				return found
			}
			if err != nil {
				return false
			}
			asset := inventory.Asset{Account: row[0], Region: row[1], Kind: provider.Kind(row[2]), ID: row[3]}
			if peer.matchesInstance(asset) {
				return false
			}
			found = found || target.matchesInstance(asset)
		}
	}
}

var errIsolationFirstEvent = errors.New("first operation event received")

type isolationEventWitness struct{ event operations.OperationEvent }

func (w *isolationEventWitness) Write(data []byte) (int, error) {
	if err := json.Unmarshal(data, &w.event); err != nil {
		return 0, err
	}
	return len(data), errIsolationFirstEvent
}
