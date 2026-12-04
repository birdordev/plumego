package kubernetes

import (
	"context"
	"net/url"
	"strconv"

	"with-cloud-manager/internal/provider"
)

const maxSiteCollectionPages = 12

func readSiteCollection[T any](ctx context.Context, client *Client, budget *observationBudget,
	path, version, kind string, query url.Values, maximum int) ([]T, error) {
	type list struct {
		typeMeta
		Metadata listMetadata `json:"metadata"`
		Items    []T          `json:"items"`
	}
	query.Set("limit", strconv.Itoa(pageSize))
	var collectionVersion string
	var items []T
	seen := make(map[string]struct{}, maxSiteCollectionPages)
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	for range maxSiteCollectionPages {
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

func validSiteCollectionObject(typ typeMeta, meta objectMeta, namespace, version, kind string) bool {
	return meta.Namespace == namespace && provider.ValidWorkloadName(meta.Name) && provider.ValidWorkloadUID(meta.UID) &&
		validResourceVersion(meta.ResourceVersion) && (typ.Version == "" || typ.Version == version) &&
		(typ.Kind == "" || typ.Kind == kind)
}
