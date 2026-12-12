import { useEffect, useRef, useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '@/features/local-runtime/format'
import { PlanDetails } from '../PlanDetails'
import type { LocalOperation } from '../api'
import {
  readRetirementPreflight, readRetirementTargets, requestRetirementPreflight, submitRetirementPreflight,
  type RetirementCatalog, type RetirementPreflight, type RetirementRequest,
} from './api'

type Props = { connector: string; saved: (operation: LocalOperation) => void }

export function RetirementPanel(props: Props) {
  const [revision, refresh] = useState(0)
  return <section>
    <h3>{translate('delivery.retirement_workbench')}</h3>
    <button type="button" onClick={() => refresh((current) => current + 1)}>{translate('ui.refresh_list')}</button>
    <RetirementCatalogForm key={props.connector + ':' + revision} {...props} />
  </section>
}

function RetirementCatalogForm(props: Props) {
  const result = useResourceRead(props.connector, readRetirementTargets)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  if (!Object.keys(result.data).length) return <p role="status">{translate('delivery.retirement_no_targets')}</p>
  return <RetirementForm {...props} catalog={result.data} />
}

function RetirementForm({ connector, catalog, saved }: Props & { catalog: RetirementCatalog }) {
  const [profile, setProfile] = useState('')
  const [recovery, setRecovery] = useState('')
  const [day, setDay] = useState('')
  const [state, setState] = useState<RetirementPreflight>()
  const [error, setError] = useState('')
  const [running, setRunning] = useState(false)
  const active = useRef<AbortController | null>(null)
  const attempt = useRef<RetirementRequest | null>(null)
  const target = catalog[profile]
  const point = target?.recovery_points.find(({ id }) => id === recovery)
  const waiting = state?.status === 'pending' || state?.status === 'claimed'
  const plan = state?.plan
  const today = new Date().toISOString().slice(0, 10)
  const minimum = target?.min_protect_until?.slice(0, 10) ?? today
  const deadline = day && day >= today && day >= minimum ? day + 'T23:59:59Z' : ''

  useEffect(() => () => active.current?.abort(), [])

  useEffect(() => {
    if (!waiting || !state || error) return
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      readRetirementPreflight(connector, state.id, controller.signal).then((status) => {
        if (!controller.signal.aborted) setState(status)
      }, (failure: unknown) => {
        if (!controller.signal.aborted) setError(requestErrorMessage(failure))
      })
    }, 1250)
    return () => { window.clearTimeout(timer); controller.abort() }
  }, [connector, error, state, waiting])

  function reset() {
    setState(undefined)
    setError('')
    attempt.current = null
  }

  async function perform(work: (signal: AbortSignal) => Promise<void>) {
    if (active.current) return
    const controller = new AbortController()
    active.current = controller
    setError('')
    setRunning(true)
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
    if (!target || !point || !deadline || active.current) return
    if (waiting) {
      setError('')
      return
    }
    await perform(async (signal) => {
      const input = (!state && attempt.current) || {
        id: crypto.randomUUID(), profile, generation: target.generation,
        recovery_point: point.id, recovery_sha256: point.sha256, protect_until: deadline,
      }
      attempt.current = input
      setState(undefined)
      const next = await requestRetirementPreflight(connector, input, signal)
      if (!signal.aborted) setState(next)
    })
  }

  async function submit() {
    if (!state || !plan) return
    await perform(async (signal) => {
      const operation = await submitRetirementPreflight(connector, state.id, plan.sha256, signal)
      if (!signal.aborted) saved(operation)
    })
  }

  return <>
    <form className="filters" onSubmit={(event) => { void prepare(event) }}>
      <label>{translate('delivery.retirement_site')}
        <select required value={profile} disabled={running}
          onChange={(event) => { setProfile(event.currentTarget.value); setRecovery(''); setDay(''); reset() }}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {Object.entries(catalog).sort(([left], [right]) => left.localeCompare(right)).map(([key, site]) =>
            <option key={key} value={key}>{site.application} / {site.release} ({site.domains.join(', ')})</option>)}
        </select>
      </label>
      <label>{translate('delivery.retirement_point')}
        <select required value={recovery} disabled={!target || running}
          onChange={(event) => { setRecovery(event.currentTarget.value); reset() }}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {target?.recovery_points.map((option) =>
            <option key={option.id} value={option.id}>{option.id} · {dateText(option.window_end)}</option>)}
        </select>
      </label>
      <label>{translate('delivery.retirement_deadline')}
        <input type="date" required value={day} disabled={!point || running} min={minimum > today ? minimum : today} max="9999-12-31"
          onChange={(event) => { setDay(event.currentTarget.value); reset() }} />
      </label>
      <button type="submit" disabled={!point || !deadline || running || waiting && !error}>
        {translate('delivery.retirement_preflight')}
      </button>
    </form>
    {waiting && !error ? <p role="status">{translate('delivery.retirement_waiting')}</p> : null}
    {state?.status === 'ineligible' ? <p role="alert">{translate('delivery.retirement_ineligible')}</p> : null}
    {state?.status === 'unavailable' ? <p role="alert">{translate('delivery.retirement_unavailable')}</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    {error && waiting ? <button type="button" onClick={reset}>{translate('delivery.retirement_reset')}</button> : null}
    {plan && state ? <section aria-label={translate('delivery.plan_preview')}>
      <p>{translate('delivery.retirement_expires', dateText(state.expires_at))}</p>
      <PlanDetails plan={plan} id={state.id} />
      <button type="button" disabled={running} onClick={() => { void submit() }}>{translate('delivery.submit')}</button>
    </section> : null}
  </>
}
