package kubernetes

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"with-cloud-manager/internal/provider"
)

const autoscalerVersion = "autoscaling/v1"
const autoscalerKind = "HorizontalPodAutoscaler"

type autoscalerPage struct {
	typeMeta
	Metadata listMetadata       `json:"metadata"`
	Items    []autoscalerObject `json:"items"`
}

type autoscalerObject struct {
	typeMeta
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Target autoscalerTarget `json:"scaleTargetRef"`
	} `json:"spec"`
}

type autoscalerTarget struct {
	typeMeta
	Name string `json:"name"`
}

func (t autoscalerTarget) matches(change provider.WorkloadScaleTarget) bool {
	if t.Kind != change.Kind || t.Name != change.Name {
		return false
	}
	group, version, qualified := strings.Cut(t.Version, "/")
	return t.Version == "" || (qualified && version != "" &&
		(group == "apps" || (group == "extensions" && t.Kind == "Deployment")))
}

func (c *Client) requireManualScale(ctx context.Context, target provider.WorkloadScaleTarget) error {
	path := (workloadSource{target.Namespace, collection{autoscalerVersion, "horizontalpodautoscalers", autoscalerKind}}).path()
	query := url.Values{"limit": {strconv.Itoa(pageSize)}}
	budget := newObservationBudget()
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	var version string
	cursors := make(map[string]struct{})
	names := make(map[string]struct{})
	uids := make(map[string]struct{})
	for range maxListCalls {
		var page autoscalerPage
		if err := c.get(ctx, path, query, maxPageBytes, budget, &page); err != nil {
			if provider.IsFailure(err, provider.Absent) {
				return invalid
			}
			return err
		}
		if page.Version != autoscalerVersion || page.Kind != autoscalerKind+"List" || !validResourceVersion(page.Metadata.ResourceVersion) ||
			(version != "" && version != page.Metadata.ResourceVersion) || page.Items == nil || len(page.Items) > pageSize ||
			len(names)+len(page.Items) > provider.MaxClusterWorkloads {
			return invalid
		}
		version = page.Metadata.ResourceVersion
		for _, item := range page.Items {
			meta, ref := item.Metadata, item.Spec.Target
			_, seenName := names[meta.Name]
			_, seenUID := uids[meta.UID]
			if seenName || seenUID || meta.Namespace != target.Namespace || !validOpaque(meta.Name, 253) ||
				!provider.ValidWorkloadUID(meta.UID) || (item.Kind != "" && item.Kind != autoscalerKind) ||
				(item.Version != "" && item.Version != autoscalerVersion) || !validOpaque(ref.Name, 253) || !validOpaque(ref.Kind, 128) ||
				(ref.Version != "" && !validOpaque(ref.Version, 253)) {
				return invalid
			}
			names[meta.Name] = struct{}{}
			uids[meta.UID] = struct{}{}
			if ref.matches(target) {
				return &provider.Failure{Kind: provider.WorkloadManagedByHPA}
			}
		}
		cursor := page.Metadata.Continue
		if cursor == "" {
			return nil
		}
		if _, found := cursors[cursor]; found || !validOpaque(cursor, maxCursorSize) {
			return invalid
		}
		cursors[cursor] = struct{}{}
		query.Set("continue", cursor)
	}
	return invalid
}
