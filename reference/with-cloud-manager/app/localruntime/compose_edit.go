package localruntime

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/delivery"
)

type composeEdit struct {
	Anchor composeCatalogTarget  `json:"anchor"`
	Draft  delivery.ComposeDraft `json:"draft"`
}

func composeEditOpenAPI(hints map[string]openapi.Op) {
	key := "POST " + composeCatalogHTTP().route() + "-preflights"
	body := hints[key].Body
	serviceSettings := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"cpu_millis": openapi.Integer, "memory_mib": openapi.Integer, "restart": openapi.String,
	}}
	body.Content["application/json"].Schema.Properties["draft"] = openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"title": openapi.String,
		"tuning": {Type: "object", Properties: map[string]openapi.Schema{
			"web": serviceSettings, "database": serviceSettings, "php": serviceSettings,
		}},
	}}
	body.Content["application/json"].Schema.Properties["project_scope"] = openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"project": openapi.String, "runtime": openapi.String, "engine_sha256": openapi.String,
	}}
	body.Description += ". An optional draft requests a versioned configuration edit. The optional project scope binds the request to the selected project and engine."
}

func (m composeCatalogManifest) authorizationTarget() composeCatalogTarget {
	if m.Edit != nil {
		return m.Edit.Anchor
	}
	return m.Target
}

func (m composeCatalogManifest) validEdit() bool {
	if m.Edit == nil {
		return true
	}
	edit := m.Edit
	return edit.Anchor.valid() && edit.Anchor.Editable && edit.Draft.Valid(edit.Anchor.Template) &&
		delivery.IsComposeRevision(m.Target.Version) &&
		m.Target == edit.target(m.Target.Version, m.Target.BundleSHA) &&
		m.Diff != nil && m.Diff.Baseline == "verified" && composeDiffContainsEdit(*m.Diff)
}

func (e composeEdit) target(version, bundleSHA string) composeCatalogTarget {
	next := e.Anchor
	next.Version, next.BundleSHA, next.Editable = version, bundleSHA, false
	next.Generation = digest([]byte(strings.Join([]string{"compose-edit-v1", e.Anchor.Generation, version, bundleSHA}, "\x00")))
	return next
}

func prepareComposeEdit(ctx context.Context, cfg collectorConfig, work composeCatalogInput, anchor composeCatalogTarget,
	entry composeCatalogEntry, base delivery.ComposeBundle,
) (_ *OperationPlan, retErr error) {
	edit := composeEdit{Anchor: anchor, Draft: *work.Draft}
	if entry.ConfigurationRoot == "" {
		return nil, ErrConflict
	}
	bundle, profile, cleanup, err := previewComposeRevision(ctx, cfg, base, edit.Draft, entry.ConfigurationRoot)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, cleanup()) }()
	target := edit.target(bundle.Application.Version, bundle.SHA256)
	return prepareComposeCandidate(ctx, cfg, work, target, entry, profile, &edit)
}

func previewComposeRevision(ctx context.Context, cfg collectorConfig, base delivery.ComposeBundle, draft delivery.ComposeDraft, root string,
) (delivery.ComposeBundle, ComposeProfile, func() error, error) {
	var bundle delivery.ComposeBundle
	app, err := delivery.DeriveComposeApplication(base, draft)
	if err != nil {
		return bundle, ComposeProfile{}, nil, errors.Join(ErrConflict, err)
	}
	versions, err := delivery.ComposeRevisionVersions(root, app.Name)
	if err != nil {
		return bundle, ComposeProfile{}, nil, operationError("configuration_revisions", err)
	}
	if len(versions) >= delivery.MaxComposeRevisions {
		if _, err := delivery.ReadComposeRevision(base, root, app.Version); err != nil {
			return bundle, ComposeProfile{}, nil, errors.Join(ErrConflict, delivery.ErrComposeRevisionLimit, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return bundle, ComposeProfile{}, nil, err
	}
	dir, err := os.MkdirTemp("", "cmp-compose-revision-")
	if err != nil {
		return bundle, ComposeProfile{}, nil, err
	}
	cleanup := func() error { return os.RemoveAll(dir) }
	bundle, err = delivery.PrepareCompose(app, base.Target, dir)
	if err != nil {
		return bundle, ComposeProfile{}, nil, errors.Join(err, cleanup())
	}
	profile, err := registeredComposeProfile(cfg, OperationPlan{Kind: "compose", Target: app.Name, Version: app.Version}, []string{bundle.Profile}, composeProfileEngine{})
	if err != nil {
		return bundle, ComposeProfile{}, nil, errors.Join(err, cleanup())
	}
	return bundle, profile, cleanup, nil
}

func verifyComposeEditBaseline(cfg collectorConfig, entry composeCatalogEntry, anchor composeCatalogTarget, state composeCatalogState,
	diff composeConfigDiff,
) error {
	if diff.Baseline != "verified" || diff.CurrentVersion != state.version || !composeDiffContainsEdit(diff) {
		return ErrConflict
	}
	if state.version == anchor.Version {
		return nil
	}
	base, err := configuredComposeAnchor(cfg, entry)
	if err != nil {
		return err
	}
	_, err = delivery.ReadComposeRevision(base, entry.ConfigurationRoot, state.version)
	if err != nil {
		return errors.Join(ErrConflict, err)
	}
	return nil
}

func composeDiffContainsEdit(diff composeConfigDiff) bool {
	for _, change := range diff.Changes {
		if change.Path == "/services/web/environment/SITE_TITLE" || isComposeTuningPath(change.Path) {
			return true
		}
	}
	return false
}

func openComposeEdit(ctx context.Context, cfg collectorConfig, approved composeCatalogManifest) (ComposeProfile, func(context.Context) error, func() error, error) {
	edit := approved.Edit
	targets, entries, catalogErr := composeCatalogEntries(ctx, cfg)
	current, found := targets.matchApproval(edit.Anchor, approved.Resolved.EngineSHA256)
	if !found {
		return ComposeProfile{}, nil, nil, errors.Join(ErrConflict, catalogErr)
	}
	entry := entries[current.key()]
	base, err := configuredComposeAnchor(cfg, entry)
	if err != nil {
		return ComposeProfile{}, nil, nil, errors.Join(err, catalogErr)
	}
	bundle, profile, cleanup, err := previewComposeRevision(ctx, cfg, base, edit.Draft, entry.ConfigurationRoot)
	if err != nil {
		return ComposeProfile{}, nil, nil, errors.Join(err, catalogErr)
	}
	if approved.Target != edit.target(bundle.Application.Version, bundle.SHA256) || catalogErr != nil {
		return ComposeProfile{}, nil, nil, errors.Join(ErrConflict, catalogErr, cleanup())
	}
	persist := func(ctx context.Context) error {
		saved, err := delivery.PublishComposeRevision(ctx, base, edit.Draft, entry.ConfigurationRoot)
		if err != nil || saved.SHA256 != bundle.SHA256 || saved.Application.Version != bundle.Application.Version {
			return errors.Join(ErrConflict, err)
		}
		return nil
	}
	return profile, persist, cleanup, nil
}
