import { useMemo, useState } from 'react'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { composeCatalogTargets, readComposeCatalogManifest, readComposeVolumeCatalogManifest, type ManagedContainerRuntime } from '../compose-catalog'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { operationActionLabel } from '../labels'
import { siteTemplateLabel } from '../site-catalog'
import { ComposeEditFields } from './ComposeEditFields'
import { composeDraftInput } from './configuration-draft'

export function ComposeCatalogPanel({ connector, saved, runtime }: {
  connector: string; saved: (operation: LocalOperation) => void; runtime?: ManagedContainerRuntime
}) {
  const [editing, setEditing] = useState(false)
  const api = useMemo(() => defineConnectorPreflight('compose', composeCatalogTargets, (plan) => {
    if (plan.kind === 'compose-volume') {
      const volume = readComposeVolumeCatalogManifest(plan.manifest)
      return !editing && !!volume && (!runtime || volume.target.runtime === runtime)
    }
    const manifest = plan.kind === 'compose' ? readComposeCatalogManifest(plan.manifest) : undefined
    return Boolean(manifest && Boolean(manifest.configuration_edit) === editing && (!runtime || manifest.target.runtime === runtime))
  }), [editing, runtime])
  return <>
    <div className="filters">
      <button type="button" aria-pressed={!editing} onClick={() => setEditing(false)}>{translate('delivery.compose_catalog')}</button>
      <button type="button" aria-pressed={editing} onClick={() => setEditing(true)}>{translate('compose_edit.title')}</button>
    </div>
    <ConnectorPreflightPanel key={String(editing) + ':' + runtime} connector={connector} saved={saved} api={api}
      include={(target) => (!runtime || target.runtime === runtime) && (!editing || ('editable' in target && !!target.editable))}
      fields={(target, disabled) => editing
        ? <ComposeEditFields template={target.template} disabled={disabled} />
        : target.action === 'uninstall' ? <p>{translate('compose_uninstall.prerequisites')}</p>
          : target.action === 'remove-volume' ? <p>{translate('delivery.impact_volume')}</p> : null}
      extraInput={editing ? (form, target) => composeDraftInput(form, target.template) : undefined} labels={{
    title: editing ? translate('compose_edit.title') : translate('delivery.compose_catalog'),
    empty: editing ? translate('compose_edit.empty') : translate('delivery.compose_catalog_empty'),
    target: translate('delivery.site_target'),
    prepare: editing ? translate('compose_edit.preview') : translate('delivery.compose_catalog_prepare'),
    waiting: translate('delivery.compose_catalog_waiting'),
    ineligible: translate('delivery.compose_catalog_ineligible'),
    unavailable: translate('delivery.compose_catalog_unavailable'),
  }} option={(target) => [
    target.project + ' / ' + target.version,
    siteTemplateLabel(target.template),
    target.runtime === 'docker' ? 'Docker' : 'Podman',
    ...(editing ? [] : [operationActionLabel('compose', target.action)]),
    ...('volume' in target ? [target.volume] : []),
  ].join(' · ')} />
  </>
}
