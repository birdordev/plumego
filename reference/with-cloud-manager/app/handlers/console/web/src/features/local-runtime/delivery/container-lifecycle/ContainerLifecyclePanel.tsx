import { useMemo, useState } from 'react'
import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight, type PreflightRequest } from '../connector-preflight-api'
import { operationActionLabel } from '../labels'
import { containerLifecycleAction, type ContainerLifecycleAction } from './schema'

const kind = 'site-container-lifecycle'

const hash = z.string().regex(/^[0-9a-f]{64}$/u)
const label = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u)
const catalog = z.record(hash, z.strictObject({
  name: label,
  version: label,
  runtime: z.enum(['docker', 'podman']),
  container: label,
  generation: hash,
})).refine((targets) => Object.keys(targets).length <= 32)

function lifecycleAPI(action: ContainerLifecycleAction) {
  const api = defineConnectorPreflight('container-lifecycle', catalog,
    (plan) => plan.kind === kind && plan.action === action && Boolean(plan.generation))
  return {
    ...api,
    preflight: (connector: string, input: PreflightRequest, signal: AbortSignal) => {
      const request = { ...input, action }
      return api.preflight(connector, request, signal)
    },
  }
}

export function ContainerLifecyclePanel({ connector, saved }: {
  connector: string
  saved: (operation: LocalOperation) => void
}) {
  const [action, setAction] = useState<ContainerLifecycleAction>('create')
  const api = useMemo(() => lifecycleAPI(action), [action])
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
    <ConnectorPreflightPanel key={action} connector={connector} saved={saved} api={api} labels={{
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
