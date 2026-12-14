import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { readSnapshot } from '../api'
import { submitPlan, type LocalPlan, type LocalOperation } from '../delivery/api'
import { operationActionLabel } from '../delivery/labels'
import { PlanDetails } from '../delivery/PlanDetails'
import { formatHostMetric } from './metrics'
import { hostServiceState } from './schema'

const startupLabels = {
  enabled: translate('host_service.boot_enabled'),
  disabled: translate('host_service.boot_disabled'),
  unsupported: translate('host_service.boot_unsupported'),
}

export function HostServicePanel({ target, resource, canManage, saved }: {
  target: string; resource: string; canManage: boolean; saved: (entry: LocalOperation) => void
}) {
  const [selection, select] = useState<LocalPlan>()
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const result = useMonitorRead(target, readSnapshot, 20_000)
  const source = result?.data
  const items = source?.resources.find((item) => item.id === resource && item.kind === 'linux-host')?.host?.service_controls ?? []
  const available = canManage && source?.status === 'online' && source.observed_at !== undefined &&
    Date.now() - Date.parse(source.observed_at) < 90_000
  const ready = available && selection !== undefined && items.some((item) => item.plans.some((plan) => plan.sha256 === selection.plan.sha256 &&
    plan.source === selection.plan.source && plan.resource === selection.plan.resource))

  async function send() {
    if (!selection || !ready || pending) return
    setError('')
    setPending(true)
    try {
      const entry = await submitPlan(target + '/operations', selection)
      select(undefined)
      saved(entry)
    } catch (reason: unknown) {
      setError(requestErrorMessage(reason))
    } finally {
      setPending(false)
    }
  }

  return <section aria-label={translate('host_service.title')}>
    <h4>{translate('host_service.title')}</h4>
    {!result && <p role="status">{translate('ui.loading_21bd738e')}</p>}
    {result?.failed && <p role="alert">{requestErrorMessage(result.error)}</p>}
    {source && <ConsoleTable columns={[
      translate('host_service.unit'), translate('pod.release_version'), translate('ui.status'),
      translate('host_service.boot_status'), translate('ui.actions'),
    ]} rows={items.map((item) => {
      const status = hostServiceState.safeParse(item.active)
      return { key: item.unit, cells: [
        <bdi>{item.unit}</bdi>, item.version, status.success ? formatHostMetric(status.data, 'state') : translate('ui.unknown'),
        item.startup ? startupLabels[item.startup] : translate('host.sample_missing'),
        available ? <div className="row-actions">{item.plans.map((plan) =>
          <button key={plan.action} type="button" disabled={pending}
            onClick={() => { setError(''); select({ id: crypto.randomUUID(), plan }) }}>
            {operationActionLabel(plan.kind, plan.action)}
          </button>)}</div> : undefined,
      ] }
    })} />}
    {selection && <section aria-label={translate('delivery.plan_preview')}>
      <PlanDetails id={selection.id} plan={selection.plan} />
      {!ready && <p role="status">{translate('host_service.outdated')}</p>}
      <button type="button" disabled={!ready || pending} onClick={() => { void send() }}>{translate('delivery.submit')}</button>
    </section>}
    {error && <p role="alert">{error}</p>}
  </section>
}
