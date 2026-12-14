import { useEffect, useRef, useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import type { ManagedContainerRuntime } from '../compose-catalog'
import { operationActionLabel } from '../labels'
import { PlanDetails } from '../PlanDetails'
import { dateText } from '@/features/local-runtime/format'
import {
  resourceAPIs, type EngineCatalog, type EnginePreflight, type EngineResourceRequest,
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
    <EngineCatalogForm key={runtime + ':' + revision} connector={connector} runtime={runtime} saved={saved} />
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
  const [running, setRunning] = useState(false)
  const [state, setState] = useState<EnginePreflight>()
  const [error, setError] = useState('')
  const active = useRef<AbortController | null>(null)
  const attempt = useRef<EngineResourceRequest | null>(null)
  const input = actions.find(([name]) => name === action)
  const resources = input ? catalog[profile]?.[input[1]] ?? [] : []
  const available = actions.filter(([, kind]) => catalog[profile]?.[kind]?.length)
  const waiting = state?.status === 'pending' || state?.status === 'claimed'
  const plan = state?.plan

  useEffect(() => () => active.current?.abort(), [])

  useEffect(() => {
    if (!waiting || !state || error) return
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      api.status(connector, state.id, controller.signal).then((status) => {
        if (!controller.signal.aborted) setState(status)
      }, (failure: unknown) => {
        if (!controller.signal.aborted) setError(requestErrorMessage(failure))
      })
    }, 1250)
    return () => { window.clearTimeout(timer); controller.abort() }
  }, [api, connector, error, state, waiting])

  function reset() {
    setState(undefined)
    setError('')
    attempt.current = null
  }

  async function prepare(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!profile || !action || !resources.includes(resource) || active.current) return
    const previous = attempt.current
    if (state && waiting) {
      setError('')
      return
    }
    const controller = new AbortController()
    active.current = controller
    setRunning(true)
    setError('')
    setState(undefined)
    try {
      const next = previous && !state ? previous :
        { id: crypto.randomUUID(), profile, generation: catalog[profile].generation, action, resource }
      attempt.current = next
      const result = await api.preflight(connector, next, controller.signal)
      if (!controller.signal.aborted) setState(result)
    } catch (failure) {
      if (!controller.signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      active.current = null
      if (!controller.signal.aborted) setRunning(false)
    }
  }

  async function submit() {
    if (!state || !plan || active.current) return
    const controller = new AbortController()
    active.current = controller
    setRunning(true)
    setError('')
    try {
      const operation = await api.submit(connector, state.id, plan.sha256, controller.signal)
      if (!controller.signal.aborted) saved(operation)
    } catch (failure) {
      if (!controller.signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      active.current = null
      if (!controller.signal.aborted) setRunning(false)
    }
  }

  return <>
    <form className="filters" onSubmit={(event) => { void prepare(event) }}>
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
    {waiting && !error ? <p role="status">{translate('podman.preflight_waiting')}</p> : null}
    {state?.status === 'ineligible' ? <p role="alert">{translate('podman.preflight_ineligible')}</p> : null}
    {state?.status === 'unavailable' ? <p role="alert">{translate('podman.preflight_unavailable')}</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    {error && waiting ? <button type="button" onClick={reset}>{translate('podman.discard_preflight')}</button> : null}
    {plan && state ? <section aria-label={translate('delivery.plan_preview')}>
      <p>{translate('podman.preflight_expires', dateText(state.expires_at))}</p>
      <PlanDetails plan={plan} id={state.id} />
      <button type="button" disabled={running} onClick={() => { void submit() }}>{translate('delivery.submit')}</button>
    </section> : null}
  </>
}
