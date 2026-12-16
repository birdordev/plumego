import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import type { ManagedContainerRuntime } from '../compose-catalog'
import { operationActionLabel } from '../labels'
import { PreflightResult } from '../PreflightResult'
import { useConnectorPreflight } from '../useConnectorPreflight'
import {
  resourceAPIs, type EngineCatalog,
} from './api'

const actions = [
  ['pull-image', 'images'], ['remove-image', 'images'],
  ['create-network', 'networks'], ['remove-network', 'networks'],
  ['create-volume', 'volumes'], ['remove-volume', 'volumes'],
] as const

type Props = { connector: string; runtime: ManagedContainerRuntime; saved: (operation: LocalOperation) => void }

export function EngineResourcesPanel({ connector, saved, runtime }: Props) {
  const [revision, refresh] = useState(0)
  return <section>
    <h3>{resourceAPIs[runtime].title}</h3>
    <button type="button" onClick={() => refresh((value) => value + 1)}>{translate('ui.refresh_list')}</button>
    <EngineCatalogForm key={connector + runtime + ':' + revision} connector={connector} runtime={runtime} saved={saved} />
  </section>
}

function EngineCatalogForm(props: Props) {
  const result = useResourceRead(props.connector, resourceAPIs[props.runtime].targets)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  if (Object.keys(result.data).length === 0) return <p role="status">{resourceAPIs[props.runtime].unavailable}</p>
  return <EngineResourceForm {...props} catalog={result.data} />
}

function EngineResourceForm({ connector, saved, catalog, runtime }: Props & { catalog: EngineCatalog }) {
  const api = resourceAPIs[runtime]
  const [profile, setProfile] = useState('')
  const [action, setAction] = useState('')
  const [resource, setResource] = useState('')
  const flow = useConnectorPreflight(connector, api, saved)
  const { waiting, error, reset } = flow
  const running = flow.running || flow.unconfirmed
  const input = actions.find(([name]) => name === action)
  const resources = input ? catalog[profile]?.[input[1]] ?? [] : []
  const available = actions.filter(([, kind]) => catalog[profile]?.[kind]?.length)

  function prepare(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!profile || !action || !resources.includes(resource)) return
    void flow.prepare(() => ({ profile, generation: catalog[profile].generation, action, resource }))
  }

  return <>
    <form className="filters" onSubmit={prepare}>
      <label>{api.engine}
        <select required value={profile} disabled={running}
          onChange={(event) => { setProfile(event.currentTarget.value); setAction(''); setResource(''); reset() }}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {Object.keys(catalog).sort().map((name) => <option key={name}>{name}</option>)}
        </select>
      </label>
      <label>{translate('ui.operation')}
        <select required value={action} disabled={!profile || running}
          onChange={(event) => { setAction(event.currentTarget.value); setResource(''); reset() }}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {available.map(([name]) => <option key={name} value={name}>{operationActionLabel(api.kind, name)}</option>)}
        </select>
      </label>
      <label>{translate('pod.release_target')}
        <select required value={resource} disabled={!action || running}
          onChange={(event) => { setResource(event.currentTarget.value); reset() }}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {resources.map((name) => <option key={name}>{name}</option>)}
        </select>
      </label>
      <button type="submit" disabled={!resource || running || waiting && !error}>{translate('podman.run_preflight')}</button>
    </form>
    <PreflightResult flow={flow} labels={{
      waiting: translate('podman.preflight_waiting'),
      ineligible: translate('podman.preflight_ineligible'),
      unavailable: translate('podman.preflight_unavailable'),
    }} />
  </>
}
