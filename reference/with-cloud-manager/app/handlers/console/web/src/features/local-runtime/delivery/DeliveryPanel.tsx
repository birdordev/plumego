import { useState } from 'react'
import { sessionSnapshot } from '@/features/session/store'
import { canExecute } from '@/features/session/project'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { ProjectInventory } from '../projects/ProjectInventory'
import { composeOperationProject, ComposeOperationPage } from '../projects/ComposeProjectHistory'
import { readOperation, readOperations, type LocalOperation } from './api'
import { operationActionLabel, operationStatuses } from './labels'
import { OperationReview } from './OperationReview'
import { SubmitPlan } from './SubmitPlan'
import { SiteCatalog } from './SiteCatalog'
import { EngineResourcesPanel } from './engine-resources/EngineResourcesPanel'
import { ContainerLifecyclePanel } from './container-lifecycle/ContainerLifecyclePanel'
import { RetirementPanel } from './retirement/RetirementPanel'
import { NativeLNMPProvisionPanel } from './native-lnmp/NativeLNMPProvisionPanel'
import { NativeLNMPDatabasePanel } from './native-lnmp/NativeLNMPDatabasePanel'
import { NativeLNMPPackagePanel } from './native-lnmp/NativeLNMPPackagePanel'
import { NativeLNMPPanel } from './native-lnmp/NativeLNMPPanel'
import { SelfSignedCertificatePanel } from './certificates/SelfSignedCertificatePanel'
import { CertificatePanel } from './certificates/CertificatePanel'
import { PVCRecoveryPanel } from './pvc-recovery/PVCRecoveryPanel'
import { PITRPanel } from './pitr/PITRPanel'
import { ClickHouseRecoveryPanel } from './clickhouse-recovery/ClickHouseRecoveryPanel'
import { CacheAOFRecoveryPanel } from './cache-aof-recovery/CacheAOFRecoveryPanel'
import { SiteRecoveryPanel } from './site-recovery/SiteRecoveryPanel'
import { ComposeCatalogPanel } from './compose/ComposeCatalogPanel'
import { FirewallPanel } from './firewall/FirewallPanel'
import { GatewayReleasePanel } from './gateway-release/GatewayReleasePanel'
import { GatewayAccessPanel } from './gateway-access/GatewayAccessPanel'
import { RuntimeInstallPanel } from './project-runtime/RuntimeInstallPanel'

export function DeliveryPanel({ connector, observedAt, initialOperation }: {
  connector: string; observedAt?: string; initialOperation?: string
}) {
  const target = connector + '/operations'
  const [after, setAfter] = useState('')
  const [revision, setRevision] = useState(0)
  const [entry, select] = useState<LocalOperation>()
  const [preflight, showPreflight] = useState<'compose' | 'firewall' | 'gateway-access' | 'gateway-release' | 'podman' | 'container-lifecycle' | 'retirement' | 'native-lnmp' | 'lnmp-packages' | 'lnmp-database' | 'lnmp-provision' | 'certificate' | 'certificate-acme' | 'certificate-self-signed' | 'pvc-recovery' | 'site-recovery' | 'pitr' | 'clickhouse' | 'cache-aof' | 'project-runtime'>()
  const [projectView, showProjects] = useState<{ name?: string }>()
  const [composeView, showComposeProject] = useState<ReturnType<typeof composeOperationProject>>()
  function openComposeProject(operation: LocalOperation) {
    showComposeProject(composeOperationProject(operation))
  }
  function saved(updated: LocalOperation) {
    showPreflight(undefined)
    select(updated)
    setRevision((value) => value + 1)
  }

  if (projectView) return <section>
    <h2>{translate('delivery.title')}</h2>
    <button type="button" onClick={() => showProjects(undefined)}>{translate('delivery.project_back_to_operations')}</button>
    <ProjectInventory connector={connector} initialProject={projectView.name} />
  </section>
  if (composeView) return <section>
    <h2>{composeView.project}</h2>
    <p>{translate('delivery.project_release_history')}</p>
    <button type="button" onClick={() => showComposeProject(undefined)}>{translate('delivery.project_back_to_operations')}</button>
    <ComposeOperationPage connector={connector} {...composeView} />
  </section>
  return <section>
    <h2>{translate('delivery.title')}</h2>
    <button type="button" onClick={() => showProjects({})}>{translate('delivery.native_projects')}</button>
    <details><summary>{translate('delivery.site_catalog')}</summary><SiteCatalog connector={connector} observedAt={observedAt} /></details>
    {sessionSnapshot()?.project.role === 'admin' ? <div className="row-actions">
      <button type="button" aria-expanded={preflight === 'project-runtime'}
        onClick={() => showPreflight((open) => open === 'project-runtime' ? undefined : 'project-runtime')}>{translate('delivery.project_runtime_install')}</button>
      <button type="button" aria-expanded={preflight === 'compose'}
        onClick={() => showPreflight((open) => open === 'compose' ? undefined : 'compose')}>{translate('delivery.compose_catalog')}</button>
      <button type="button" aria-expanded={preflight === 'gateway-release'}
        onClick={() => showPreflight((open) => open === 'gateway-release' ? undefined : 'gateway-release')}>{translate('gateway_release.title')}</button>
      <button type="button" aria-expanded={preflight === 'gateway-access'}
        onClick={() => showPreflight((open) => open === 'gateway-access' ? undefined : 'gateway-access')}>{translate('gateway_access.title')}</button>
      <button type="button" aria-expanded={preflight === 'firewall'}
        onClick={() => showPreflight((open) => open === 'firewall' ? undefined : 'firewall')}>{translate('firewall.workbench')}</button>
      <button type="button" aria-expanded={preflight === 'podman'}
        onClick={() => showPreflight((open) => open === 'podman' ? undefined : 'podman')}>{translate('podman.operations')}</button>
      <button type="button" aria-expanded={preflight === 'container-lifecycle'}
        onClick={() => showPreflight((open) => open === 'container-lifecycle' ? undefined : 'container-lifecycle')}>{translate('delivery.container_lifecycle')}</button>
      <button type="button" aria-expanded={preflight === 'retirement'}
        onClick={() => showPreflight((open) => open === 'retirement' ? undefined : 'retirement')}>{translate('delivery.retirement_workbench')}</button>
      <button type="button" aria-expanded={preflight === 'lnmp-provision'}
        onClick={() => showPreflight((open) => open === 'lnmp-provision' ? undefined : 'lnmp-provision')}>{translate('delivery.lnmp_provision')}</button>
      <button type="button" aria-expanded={preflight === 'lnmp-packages'}
        onClick={() => showPreflight((open) => open === 'lnmp-packages' ? undefined : 'lnmp-packages')}>{translate('delivery.lnmp_packages')}</button>
      <button type="button" aria-expanded={preflight === 'lnmp-database'}
        onClick={() => showPreflight((open) => open === 'lnmp-database' ? undefined : 'lnmp-database')}>{translate('delivery.lnmp_database_init')}</button>
      <button type="button" aria-expanded={preflight === 'native-lnmp'}
        onClick={() => showPreflight((open) => open === 'native-lnmp' ? undefined : 'native-lnmp')}>{translate('delivery.lnmp_release')}</button>
      <button type="button" aria-expanded={preflight === 'certificate'}
        onClick={() => showPreflight((open) => open === 'certificate' ? undefined : 'certificate')}>{translate('certificates.binding')}</button>
      <button type="button" aria-expanded={preflight === 'certificate-self-signed'}
        onClick={() => showPreflight((open) => open === 'certificate-self-signed' ? undefined : 'certificate-self-signed')}>{translate('certificate_generation.open')}</button>
      <button type="button" aria-expanded={preflight === 'certificate-acme'}
        onClick={() => showPreflight((open) => open === 'certificate-acme' ? undefined : 'certificate-acme')}>{translate('certificates.acme_enable')}</button>
      <button type="button" aria-expanded={preflight === 'pvc-recovery'}
        onClick={() => showPreflight((open) => open === 'pvc-recovery' ? undefined : 'pvc-recovery')}>{translate('delivery.pvc_recovery')}</button>
      <button type="button" aria-expanded={preflight === 'site-recovery'}
        onClick={() => showPreflight((open) => open === 'site-recovery' ? undefined : 'site-recovery')}>{translate('site_recovery.title')}</button>
      <button type="button" aria-expanded={preflight === 'pitr'}
        onClick={() => showPreflight((open) => open === 'pitr' ? undefined : 'pitr')}>{translate('delivery.pitr_console')}</button>
      <button type="button" aria-expanded={preflight === 'clickhouse'}
        onClick={() => showPreflight((open) => open === 'clickhouse' ? undefined : 'clickhouse')}>{translate('delivery.clickhouse_console')}</button>
      <button type="button" aria-expanded={preflight === 'cache-aof'}
        onClick={() => showPreflight((open) => open === 'cache-aof' ? undefined : 'cache-aof')}>{translate('delivery.cache_aof_restore')}</button>
    </div> : null}
    {preflight === 'project-runtime' ? <RuntimeInstallPanel connector={connector} saved={saved} /> : null}
    {preflight === 'compose' ? <ComposeCatalogPanel connector={connector} saved={saved} /> : null}
    {preflight === 'gateway-release' ? <GatewayReleasePanel connector={connector} saved={saved} /> : null}
    {preflight === 'gateway-access' ? <GatewayAccessPanel /> : null}
    {preflight === 'firewall' ? <FirewallPanel connector={connector} saved={saved} /> : null}
    {preflight === 'podman' ? <EngineResourcesPanel connector={connector} runtime="podman" saved={saved} /> : null}
    {preflight === 'container-lifecycle' ? <ContainerLifecyclePanel connector={connector} saved={saved} /> : null}
    {preflight === 'lnmp-provision' ? <NativeLNMPProvisionPanel connector={connector} saved={saved} /> : null}
    {preflight === 'lnmp-packages' ? <NativeLNMPPackagePanel connector={connector} saved={saved} /> : null}
    {preflight === 'lnmp-database' ? <NativeLNMPDatabasePanel connector={connector} saved={saved} /> : null}
    {preflight === 'native-lnmp' ? <NativeLNMPPanel connector={connector} saved={saved} /> : null}
    {preflight === 'certificate-self-signed' ? <SelfSignedCertificatePanel connector={connector} saved={saved} /> : null}
    {preflight === 'certificate' || preflight === 'certificate-acme' ?
      <CertificatePanel connector={connector} mode={preflight === 'certificate-acme' ? 'automate' : 'bind'} saved={saved} /> : null}
    {preflight === 'retirement' ? <RetirementPanel connector={connector} saved={saved} /> : null}
    {preflight === 'pvc-recovery' ? <PVCRecoveryPanel connector={connector} saved={saved} /> : null}
    {preflight === 'site-recovery' ? <SiteRecoveryPanel connector={connector} saved={saved} /> : null}
    {preflight === 'pitr' ? <PITRPanel connector={connector} saved={saved} /> : null}
    {preflight === 'clickhouse' ? <ClickHouseRecoveryPanel connector={connector} saved={saved} /> : null}
    {preflight === 'cache-aof' ? <CacheAOFRecoveryPanel connector={connector} saved={saved} /> : null}
    {canExecute() ? <details><summary>{translate('delivery.submit')}</summary><SubmitPlan target={target} saved={saved} /></details> : null}
    <div className="row-actions">
      <button type="button" onClick={() => { select(undefined); setRevision((value) => value + 1) }}>{translate('ui.refresh_list')}</button>
      {after && <button type="button" onClick={() => setAfter('')}>{translate('ui.back_to_first_page')}</button>}
    </div>
    <Operations key={after + ':' + revision} target={target + (after ? '?' + new URLSearchParams({ after }) : '')}
      select={select} next={setAfter} />
    {entry?.plan.kind === 'site-project-release' &&
      <button type="button" onClick={() => showProjects({ name: entry.plan.target })}>{translate('delivery.project_open')}</button>}
    {entry ? <DeliveryOperationReview key={entry.id} target={target} entry={entry} openProject={openComposeProject} saved={(updated) => {
      select((current) => current?.id === entry.id ? updated : current)
      setRevision((value) => value + 1)
    }} /> : initialOperation ? <InitialOperation key={revision} target={target} id={initialOperation} saved={saved}
      openProject={openComposeProject} /> : null}
  </section>
}

type OperationSelection = { saved: (entry: LocalOperation) => void; openProject: (entry: LocalOperation) => void }

function InitialOperation({ target, id, saved, openProject }: OperationSelection & { target: string; id: string }) {
  const result = useResourceRead(target + '/' + encodeURIComponent(id), readOperation)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  return <DeliveryOperationReview target={target} entry={result.data} saved={saved} openProject={openProject} />
}

function DeliveryOperationReview({ target, entry, saved, openProject }: OperationSelection & { target: string; entry: LocalOperation }) {
  return <>
    {composeOperationProject(entry) &&
      <button type="button" onClick={() => openProject(entry)}>{translate('delivery.project_open')}</button>}
    <OperationReview key={entry.id} target={target} entry={entry} saved={saved} />
  </>
}

function Operations({ target, select, next }: { target: string; select: (entry: LocalOperation) => void; next: (cursor: string) => void }) {
  const result = useResourceRead(target, readOperations)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  return <>
    <ConsoleTable columns={[translate('ui.name'), translate('pod.release_target'), translate('ui.operation'), translate('ui.status')]}
      rows={result.data.items.map((entry) => ({
        key: entry.id,
        cells: [<button type="button" onClick={() => select(entry)}>{entry.id}</button>, entry.plan.target,
          operationActionLabel(entry.plan.kind, entry.plan.action), operationStatuses[entry.status] ?? entry.status],
      }))} />
    {result.data.next ? <button type="button" onClick={() => next(result.data.next ?? '')}>{translate('ui.next_page')}</button> : null}
  </>
}
