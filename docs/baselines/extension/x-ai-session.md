# x/ai/session Beta Evidence

Module: `x/ai/session`

Owner: `ai-gateway`

Family status: `experimental`

Subpackage tier: `stable`

Candidate status: `beta`

Evidence state: complete

## Current Coverage

- Session manager tests cover create, get, update, delete, list, and active
  session lookup behavior.
- In-memory storage coverage includes TTL expiry, pagination, and message
  append flows.
- Message lifecycle coverage exercises token counting, auto-trim behavior, and
  context key/value storage.
- Runnable offline examples demonstrate in-memory session lifecycle and active
  context retrieval without external services.

## Primer And Boundary State

- Primer: `docs/modules/x/ai/README.md`
- Manifest: `x/ai/module.yaml`
- Boundary state: documented as explicit session ownership in the consuming
  service, not a hidden global session manager.

## Required Release Evidence

Recorded. Promotion evidence uses two consecutive minor release refs with no
exported `x/ai/session` API changes.

Release refs:

- `6a99c5e0bc61c12378bcdab5a6a7c4d756b9fa96` (`v1.0.0` tag target)
- `v1.1.0`

## API Snapshot Evidence

Release-backed API snapshots are recorded for the promotion pair below. The
current-head baseline snapshot remains useful during development, but the
release-backed comparison is the promotion evidence.

Generate a fresh snapshot with:

```bash
go run ./internal/checks/extension-api-snapshot -module ./x/ai/session -out /tmp/plumego-x-ai-session-api.snapshot
```

Snapshot refs:

- `docs/baselines/extension/snapshots/ai-stable-tier/x-ai-session-head.snapshot`
- `docs/baselines/extension/snapshots/x-ai-session/base.snapshot`
- `docs/baselines/extension/snapshots/x-ai-session/head.snapshot`

v1 baseline intake artifacts:

- `docs/baselines/extension/snapshots/v1-baseline/x-ai-session/base.snapshot`
- `docs/baselines/extension/snapshots/v1-baseline/x-ai-session/head.snapshot`

## Release Comparison Workflow

Use the release-aware evidence tool when two concrete release refs are
available:

```bash
go run ./internal/checks/extension-release-evidence \
  -module ./x/ai/session \
  -base <older-minor-release-ref> \
  -head <newer-minor-release-ref> \
  -out-dir /tmp/plumego-x-ai-session-release-evidence
```

Do not clear `release_history_missing` or `api_snapshot_missing` until two
release refs and release-backed snapshot evidence are recorded.

## Release Evidence

Release refs: `v1.0.0`, `v1.1.0`

API snapshot comparison:

- Base: `docs/baselines/extension/snapshots/x-ai-session/base.snapshot`
- Head: `docs/baselines/extension/snapshots/x-ai-session/head.snapshot`
- Result: **API unchanged** across both refs

## Owner Sign-Off

Signed off by `ai-gateway` for v1.1.0:

> I confirm that the `x/ai/session` stable-tier subpackage meets the beta
> criteria in docs/reference/extension-stability-policy.md and accept the beta
> compatibility obligations for the documented public surface.

## Scope Exclusions

This record does not cover orchestration state machines, semantic cache state,
distributed execution persistence, or any session behavior owned by another
extension family.

## Blockers

None. All promotion blockers cleared.

## Promotion Posture

Do not promote the root `x/ai` family. Treat `x/ai/session` as a beta-ready
stable-tier subpackage only.
