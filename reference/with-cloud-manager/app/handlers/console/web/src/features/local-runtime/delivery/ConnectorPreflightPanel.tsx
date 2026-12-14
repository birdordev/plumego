import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '@/features/local-runtime/format'
import type { LocalOperation } from './api'
import { PlanDetails } from './PlanDetails'
import type { ConnectorPreflight, PreflightRequest, defineConnectorPreflight } from './connector-preflight-api'

type Target = { generation: string }
type Labels = {
  title: string
  empty: string
  target: string
  prepare: string
  waiting: string
  ineligible: string
  unavailable: string
}
type Props<T extends Target> = {
  connector: string
  saved: (operation: LocalOperation) => void
  api: ReturnType<typeof defineConnectorPreflight<T>>
  labels: Labels
  option: (target: T) => string
  compare?: (left: T, right: T) => number
  include?: (target: T) => boolean
  fields?: (target: T, disabled: boolean) => ReactNode
  extraInput?: (form: FormData, target: T) => object
}

export function ConnectorPreflightPanel<T extends Target>(props: Props<T>) {
  const [revision, refresh] = useState(0)
  return <section>
    <h3>{props.labels.title}</h3>
    <button type="button" onClick={() => refresh((value) => value + 1)}>{translate('ui.refresh_list')}</button>
    <ConnectorPreflightCatalog key={props.connector + ':' + revision} {...props} />
  </section>
}

function ConnectorPreflightCatalog<T extends Target>(props: Props<T>) {
  const { include } = props
  const result = useResourceRead(props.connector, props.api.targets)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const catalog = include ? Object.fromEntries(Object.entries(result.data).filter(([, target]) => include(target))) : result.data
  if (!Object.keys(catalog).length) return <p role="status">{props.labels.empty}</p>
  return <ConnectorPreflightForm {...props} catalog={catalog} />
}

function ConnectorPreflightForm<T extends Target>({ connector, api, saved, labels, option, compare, catalog, fields, extraInput }: Props<T> & { catalog: Record<string, T> }) {
  const [profile, setProfile] = useState('')
  const [state, setState] = useState<ConnectorPreflight>()
  const [running, setRunning] = useState(false)
  const [error, setError] = useState('')
  const active = useRef<AbortController | null>(null)
  const attempt = useRef<{ key: string; input: PreflightRequest } | null>(null)
  const target = catalog[profile]
  const waiting = state?.status === 'pending' || state?.status === 'claimed'

  useEffect(() => () => active.current?.abort(), [])

  useEffect(() => {
    if (!waiting || !state || error) return
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      api.status(connector, state.id, controller.signal).then((result) => {
        if (!controller.signal.aborted) setState(result)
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

  async function perform(work: (signal: AbortSignal) => Promise<void>) {
    if (active.current) return
    const controller = new AbortController()
    active.current = controller
    setRunning(true)
    setError('')
    try {
      await work(controller.signal)
    } catch (failure) {
      if (!controller.signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      active.current = null
      if (!controller.signal.aborted) setRunning(false)
    }
  }

  async function prepare(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!target || active.current) return
    if (waiting) {
      setError('')
      return
    }
    const form = new FormData(event.currentTarget)
    await perform(async (signal) => {
      const fields = { profile, generation: target.generation, ...extraInput?.(form, target) }
      const key = JSON.stringify(fields)
      const input = !state && attempt.current?.key === key ? attempt.current.input : { id: crypto.randomUUID(), ...fields }
      attempt.current = { key, input }
      setState(undefined)
      const result = await api.preflight(connector, input, signal)
      if (!signal.aborted) setState(result)
    })
  }

  async function submit() {
    if (!state?.plan) return
    const { id, plan } = state
    await perform(async (signal) => {
      const operation = await api.submit(connector, id, plan.sha256, signal)
      if (!signal.aborted) saved(operation)
    })
  }

  return <>
    <form className="filters" onSubmit={(event) => { void prepare(event) }}>
      <label>{labels.target}
        <select required value={profile} disabled={running}
          onChange={(event) => { setProfile(event.currentTarget.value); reset() }}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {Object.entries(catalog).sort(([, left], [, right]) =>
            compare ? compare(left, right) : option(left).localeCompare(option(right))).map(([key, item]) =>
            <option key={key} value={key}>{option(item)}</option>)}
        </select>
      </label>
      {target && fields && <div key={profile} onChange={reset}>{fields(target, running || Boolean(waiting))}</div>}
      <button type="submit" disabled={!target || running || waiting && !error}>{
        labels.prepare
      }</button>
    </form>
    {waiting && !error ? <p role="status">{
      labels.waiting
    }</p> : null}
    {state?.status === 'ineligible' ? <p role="alert">{labels.ineligible}</p> : null}
    {state?.status === 'unavailable' ? <p role="alert">{
      labels.unavailable
    }</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    {error && waiting ? <button type="button" onClick={reset}>{translate('delivery.preflight_reset')}</button> : null}
    {state?.plan ? <section aria-label={translate('delivery.plan_preview')}>
      <p>{translate('delivery.preflight_expires', dateText(state.expires_at))}</p>
      <PlanDetails plan={state.plan} id={state.id} />
      <button type="button" disabled={running} onClick={() => { void submit() }}>{translate('delivery.submit')}</button>
    </section> : null}
  </>
}
