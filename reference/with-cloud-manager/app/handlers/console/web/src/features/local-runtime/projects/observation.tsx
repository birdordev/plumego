import { useEffect, useState } from 'react'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'
import type { ProjectObservation } from './schema'

const states: Record<ProjectObservation['state'], string> = {
  running: translate('ui.running'),
  stopped: translate('ui.local_stopped'),
  unknown: translate('ui.unknown'),
  degraded: translate('ui.local_degraded'),
  undeployed: translate('delivery.project_undeployed'),
  retired: translate('project_retirement.retired'),
}

export function observedProjectState(observation?: ProjectObservation) {
  return observation ? states[observation.state] : translate('delivery.project_no_observation')
}

const startupLabels = {
  enabled: () => translate('host_service.boot_enabled'),
  disabled: () => translate('host_service.boot_disabled'),
  unsupported: () => translate('host_service.boot_unsupported'),
}

export function projectStartupLabel(startup?: ProjectObservation['startup']) {
  return startup ? startupLabels[startup]() : '—'
}

export function ObservationAge({ status, observedAt }: { status: string; observedAt?: string }) {
  const expiresAt = (observedAt ? Date.parse(observedAt) : 0) + 90_000
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    const delay = expiresAt - Date.now()
    if (status !== 'online' || delay <= 0) return
    const timer = window.setTimeout(() => setNow(Date.now()), delay + 1)
    return () => window.clearTimeout(timer)
  }, [expiresAt, status])
  if (!observedAt) return <p>{translate('delivery.project_no_observation')}</p>
  return <p>{translate('delivery.project_observed_at', dateText(observedAt))}
    {status !== 'online' || Math.max(now, Date.now()) >= expiresAt ? <> · {translate('delivery.project_observation_stale')}</> : null}
  </p>
}
