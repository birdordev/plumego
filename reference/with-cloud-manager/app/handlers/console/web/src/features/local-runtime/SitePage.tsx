import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { readSnapshot } from './api'
import { dateText } from './format'
import { ConnectorPicker } from './container-operations/ConnectorPicker'
import { ManagedRuntimeWorkspace } from './container-operations/ManagedRuntimeWorkspace'
import { SnapshotResources, localDomain } from './SnapshotResources'
import { SiteCatalog } from './delivery/SiteCatalog'
import { SiteHistory } from './SiteHistory'
import { SiteActions } from './SiteActions'
import { clusters, machines, templates, tools } from './site-templates'
import { FleetPanel } from './FleetPanel'
import { GitRelease } from './projects/GitRelease'
import { WebsiteTrafficPanel } from './traffic/WebsiteTrafficPanel'
import { WebsiteCertificatesPanel } from './certificates/WebsiteCertificatesPanel'
import { ProjectInventory } from './projects/ProjectInventory'
import { WorkspaceFilesPanel } from './files/WorkspaceFilesPanel'
import { ComposeCatalogPanel } from './delivery/compose/ComposeCatalogPanel'
import { NativeLNMPPanel } from './delivery/native-lnmp/NativeLNMPPanel'
import { SiteRecoveryPanel } from './delivery/site-recovery/SiteRecoveryPanel'
import { ProtectionStatusPanel } from './protection/ProtectionStatusPanel'
import { MySQLInventoryPanel } from './databases/MySQLInventoryPanel'
import { PostgresInventoryPanel } from './databases/PostgresInventoryPanel'
import type { LocalOperation } from './delivery/api'
import './container-operations/styles.css'

export type SiteArea = 'site-store' | 'site-hosts' | 'site-kiri' | 'site-clusters' | 'site-k3s' | 'site-compose' | 'site-web' |
  'site-git' | 'site-preview' | 'site-machines' | 'site-templates' | 'site-domains' | 'site-share' |
  'site-databases' | 'site-files' | 'site-backup'
const actions: Partial<Record<SiteArea, string[]>> = {
  'site-kiri': tools, 'site-k3s': clusters, 'site-preview': ['preview'], 'site-machines': machines,
  'site-templates': templates, 'site-share': ['share'],
}
type Props = { area: SiteArea; base: string; admin: boolean; project: string; filters: string; commitFilters: (filters: string) => string }

export default function SitePage(props: Props) {
  const connector = new URLSearchParams(props.filters).get('connector') ?? ''
  const [revision, refresh] = useState(0)
  const root = props.base + '/local-connectors'
  return <div className="container-operations">
    <ConnectorPicker key={root} base={root} connector={connector} select={id => props.commitFilters(new URLSearchParams({ connector: id }).toString())}
      onRefresh={() => refresh(n => n + 1)} />
    {/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/u.test(connector) && <Site key={[root, connector, props.area, revision].join(':')}
      {...props} target={root + '/' + encodeURIComponent(connector)} />}
  </div>
}

function Site({ target, area, project, admin, base }: Props & { target: string }) {
  const result = useResourceRead(target, readSnapshot)
  const [entry, saved] = useState<LocalOperation>()
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { resources, observed_at, status, id } = result.data
  const ready = status === 'online' && Boolean(observed_at && Math.abs(Date.now() - Date.parse(observed_at)) < 120000)
  const href = (view: string, params = {}) => workspaceHref(project, view, new URLSearchParams({ connector: id, ...params }).toString())
  const fleet = resources.find(item => item.fleet)
  const engines = resources.filter(item => item.kind === 'docker-engine' && item.kiri)
  const byID = new Map(resources.map(item => [item.id, item]))
  const domains = resources.flatMap(item => {
    const domain = localDomain(item, byID)
    return domain ? [<li key={item.id}>{item.name} · {domain}</li>] : []
  })
  const options = actions[area]
  const available = engines.length > 0
  return <>
    <div className="row-actions">
      <span>{translate('ui.operation_backlog_observed_at', dateText(observed_at))}</span>
      <a href={href('local-runtime')}>{translate('ui.local_connectors')}</a>
      <a href={href('local-runtime', { delivery: '1', ...(entry ? { operation: entry.id } : {}) })}>
        {entry ? translate('container_operations.open_operation', entry.id) : translate('delivery.title')}</a>
    </div>
    {!ready && <p role="status">{translate('site.stale')}</p>}
    {area === 'site-hosts' && <SnapshotResources connector={target} resources={resources.filter(r => r.kind === 'linux-host')} />}
    {area === 'site-clusters' && <>
      <a href={href('pod-monitor')}>{translate('pod.title')}</a>
      {fleet?.fleet && <FleetPanel fleet={{ ...fleet, fleet: fleet.fleet }} connected={status === 'online'}
        members={resources.filter(r => r.kind === 'k3s-fleet-node' && r.parent === fleet.id)} />}
      <SnapshotResources connector={target} resources={resources.filter(r => r.kind.startsWith('kubernetes-'))} />
    </>}
    {area === 'site-files' && <WorkspaceFilesPanel connector={target} canManage={admin} />}
    {area === 'site-databases' && <>
      <MySQLInventoryPanel resources={resources} current={ready} connector={target} canManage={admin} saved={saved} />
      <PostgresInventoryPanel resources={resources} current={ready} connector={target} canManage={admin} saved={saved} />
      {!resources.some(r => r.mysql_inventory || r.postgres_inventory) && <p>{translate('site.empty')}</p>}
    </>}
    {area === 'site-backup' && <>
      <ProtectionStatusPanel resources={resources} current={ready} />
      {admin && <SiteRecoveryPanel connector={target} saved={saved} />}
    </>}
    {area === 'site-store' && <>
      <SiteCatalog connector={target} observedAt={observed_at} />
      <div className="row-actions">
        <a href={href('site-compose')}>{translate('site.site-compose')}</a>
        <a href={href('site-web')}>{translate('site.site-web')}</a>
        <a href={href('site-clusters')}>{translate('site.site-clusters')}</a>
      </div>
    </>}
    {area === 'site-compose' && <>
      {admin && <ComposeCatalogPanel connector={target} saved={saved} />}
      <SnapshotResources connector={target} resources={resources.filter(r => r.kind.startsWith('compose-') || r.kind === 'container' || r.kind.endsWith('-engine'))} />
    </>}
    {area === 'site-web' && <>
      <WebsiteTrafficPanel connector={target} />
      <WebsiteCertificatesPanel connector={target} />
      {admin && <NativeLNMPPanel connector={target} saved={saved} />}
      <a href={href('local-runtime', { delivery: '1' })}>{translate('delivery.title')}</a>
    </>}
    {area === 'site-git' && <GitRelease admin={admin}><ProjectInventory connector={target} /></GitRelease>}
    {area === 'site-domains' && <><p>{translate('ui.local_kiri_domain')}</p>
      {domains.length ? <ul>{domains}</ul> : <p>{translate('site.empty')}</p>}</>}
    {options && <SiteHistory key={entry?.id} target={target} project={project} connector={id} actions={options} />}
    {options && !available && <p role="status">{translate('site.missing')}</p>}
    {options && available && area !== 'site-kiri' && <SnapshotResources resources={engines.map(engine => ({
      ...engine, kiri: engine.kiri && { ...engine.kiri, environments: engine.kiri.environments?.filter(e =>
        area === 'site-k3s' ? e.kind === 'k3s' : area === 'site-machines' ? e.kind === 'machine' : false) },
    }))} />}
    {options && admin && (available || area === 'site-templates') && <SiteActions actions={options} saved={saved} target={target} ready={ready && available} />}
    {area === 'site-kiri' && available && <ManagedRuntimeWorkspace base={base} project={project} connector={id} admin={admin} runtime="docker" />}
  </>
}
