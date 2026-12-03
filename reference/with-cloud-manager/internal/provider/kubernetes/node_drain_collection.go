package kubernetes

import (
	"context"
	"net/url"
	"strconv"

	"with-cloud-manager/internal/provider"
)

const maxDrainCollectionPages = 12

func readDrainCollection[T any](ctx context.Context, client *Client, budget *observationBudget,
	path, version, kind string, query url.Values, maximum int) ([]T, error) {
	type list struct {
		typeMeta
		Metadata listMetadata `json:"metadata"`
		Items    []T          `json:"items"`
	}
	query.Set("limit", strconv.Itoa(pageSize))
	var collectionVersion string
	var items []T
	seen := make(map[string]struct{}, maxDrainCollectionPages)
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	for range maxDrainCollectionPages {
		if budget.lists.Add(1) > maxListCalls {
			return nil, invalid
		}
		var page list
		if err := client.get(ctx, path, query, maxPageBytes, budget, &page); err != nil {
			return nil, err
		}
		if page.Kind != kind || page.Version != version || !validResourceVersion(page.Metadata.ResourceVersion) ||
			(collectionVersion != "" && page.Metadata.ResourceVersion != collectionVersion) ||
			page.Items == nil || len(page.Items) > pageSize || len(items)+len(page.Items) > maximum {
			return nil, invalid
		}
		collectionVersion = page.Metadata.ResourceVersion
		items = append(items, page.Items...)
		cursor := page.Metadata.Continue
		if cursor == "" {
			return items, nil
		}
		if _, duplicate := seen[cursor]; duplicate || !validOpaque(cursor, maxCursorSize) {
			return nil, invalid
		}
		seen[cursor] = struct{}{}
		query.Set("continue", cursor)
	}
	return nil, invalid
}
