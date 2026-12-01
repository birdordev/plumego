package kubernetes

import (
	"context"
	"net/url"
	"strconv"

	"with-cloud-manager/internal/provider"
)

func (c *Client) visitConvergenceList(ctx context.Context, namespace, version, resource, kind string,
	budget *observationBudget, visit func(convergenceItem) error,
) error {
	path := "/api/v1/namespaces/" + namespace + "/" + resource
	if version != "v1" {
		path = (workloadSource{namespace: namespace, collection: collection{version: version, resource: resource}}).path()
	}
	query := url.Values{"limit": {strconv.Itoa(pageSize)}}
	cursors := make(map[string]bool)
	items := make(map[string]bool)
	var snapshot string
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	for {
		if budget.lists.Add(1) > maxListCalls {
			return invalid
		}
		var page struct {
			typeMeta
			Metadata listMetadata      `json:"metadata"`
			Items    []convergenceItem `json:"items"`
		}
		if err := c.get(ctx, path, query, maxPageBytes, budget, &page); err != nil {
			return err
		}
		rv := page.Metadata.ResourceVersion
		if page.Version != version || page.Kind != kind || !validResourceVersion(rv) || (snapshot != "" && snapshot != rv) ||
			page.Items == nil || len(page.Items) > pageSize || len(items)+len(page.Items) > provider.MaxClusterWorkloads {
			return invalid
		}
		snapshot = rv
		for _, item := range page.Items {
			meta := item.Metadata
			if meta.Namespace != namespace || !provider.ValidWorkloadUID(meta.UID) || !provider.ValidWorkloadName(meta.Name) || items[meta.UID] {
				return invalid
			}
			items[meta.UID] = true
			if err := visit(item); err != nil {
				return err
			}
		}
		cursor := page.Metadata.Continue
		if cursor == "" {
			return nil
		}
		if cursors[cursor] || !validOpaque(cursor, maxCursorSize) {
			return invalid
		}
		cursors[cursor] = true
		query.Set("continue", cursor)
	}
}
