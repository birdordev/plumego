import { useMemo, useState } from 'react'
import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import type { ManagedContainerRuntime } from '../compose-catalog'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight, type PreflightRequest } from '../connector-preflight-api'
import { LimitSnapshot, limitObservation } from './LimitSnapshot'
import { operationActionLabel } from '../labels'
import { containerLifecycleAction, containerResourceLimits, containerRestartPolicy, readContainerLifecycle, type ContainerLifecycleAction } from './schema'

const kind = 'site-container-lifecycle'

const hash = z.string().regex(/^[0-9a-f]{64}$/u)
const label = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u)
const catalog = z.record(hash, z.strictObject({
  name: label,
  version: label,
  runtime: z.enum(['docker', 'podman']),
  container: label,
  generation: hash,
  restart_policy: containerRestartPolicy.optional(),
  limits: containerResourceLimits.optional(),
  observation: limitObservation.optional(),
})).refine((targets) => Object.keys(targets).length <= 32)

function lifecycleAPI(action: ContainerLifecycleAction, runtime?: ManagedContainerRuntime) {
  const api = defineConnectorPreflight('container-lifecycle', catalog,
    (plan) => plan.kind === kind && plan.action === action && Boolean(plan.generation) &&
      (!runtime || readContainerLifecycle(plan.manifest ?? '')?.runtime === runtime))
  return {
    ...api,
    preflight: (connector: string, input: PreflightRequest, signal: AbortSignal) => {
      const request = { ...input, action }
      return api.preflight(connector, request, signal)
    },
  }
}

export function ContainerLifecyclePanel({ connector, saved, runtime }: {
  connector: string
  saved: (operation: LocalOperation) => void
  runtime?: ManagedContainerRuntime
}) {
  const [action, setAction] = useState<ContainerLifecycleAction>('create')
  const api = useMemo(() => lifecycleAPI(action, runtime), [action, runtime])
  return <>
    <div className="filters">
      <label>{translate('container_lifecycle.operation')}
        <select value={action} onChange={(event) => {
          const next = containerLifecycleAction.safeParse(event.currentTarget.value)
          if (next.success) setAction(next.data)
        }}>
          {containerLifecycleAction.options.map((entry) => <option value={entry} key={entry}>{operationActionLabel(kind, entry)}</option>)}
        </select>
      </label>
    </div>
    <ConnectorPreflightPanel key={action + ':' + runtime} connector={connector} saved={saved} api={api}
      fields={(target) => target.runtime === 'podman' && target.limits && <LimitSnapshot limits={target.limits} sample={target.observation} />}
      include={runtime ? (target) => target.runtime === runtime : undefined} labels={{
      title: translate('delivery.container_lifecycle'),
      empty: translate('container_lifecycle.empty'),
      target: translate('container_lifecycle.profile'),
      prepare: translate('container_lifecycle.prepare'),
      waiting: translate('container_lifecycle.waiting'),
      ineligible: translate('container_lifecycle.ineligible'),
      unavailable: translate('container_lifecycle.unavailable'),
    }} option={(target) => [target.container, target.runtime, target.name, target.version].join(' · ')} />
  </>
}
