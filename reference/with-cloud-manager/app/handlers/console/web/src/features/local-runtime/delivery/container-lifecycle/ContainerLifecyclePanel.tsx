import { useState } from 'react'
import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight, type PreflightRequest } from '../connector-preflight-api'
import { operationActionLabel } from '../labels'

const kind = 'site-container-lifecycle'
const actionSchema = z.enum(['create', 'retire'])
type Action = z.infer<typeof actionSchema>

const hash = z.string().regex(/^[0-9a-f]{64}$/u)
const label = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u)
const catalog = z.record(hash, z.strictObject({
  name: label,
  version: label,
  runtime: z.enum(['docker', 'podman']),
  container: label,
  generation: hash,
})).refine((targets) => Object.keys(targets).length <= 32)

function lifecycleAPI(action: Action) {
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

const apis = { create: lifecycleAPI('create'), retire: lifecycleAPI('retire') }

export function ContainerLifecyclePanel({ connector, saved }: {
  connector: string
  saved: (operation: LocalOperation) => void
}) {
  const [action, setAction] = useState<Action>('create')
  return <>
    <div className="filters">
      <label>{translate('container_lifecycle.operation')}
        <select value={action} onChange={(event) => {
          const next = actionSchema.safeParse(event.currentTarget.value)
          if (next.success) setAction(next.data)
        }}>
          {actionSchema.options.map((entry) => <option value={entry} key={entry}>{operationActionLabel(kind, entry)}</option>)}
        </select>
      </label>
    </div>
    <ConnectorPreflightPanel key={action} connector={connector} saved={saved} api={apis[action]} labels={{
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
