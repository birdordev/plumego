import { useEffect, useRef, useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '@/features/local-runtime/format'
import { PlanDetails } from '../PlanDetails'
import { operationActionLabel } from '../labels'
import { nativeLNMPModeLabel } from '../native-lnmp'
import type { LocalOperation } from '../api'
import {
  readNativeLNMPPreflight, readNativeLNMPTargets, requestNativeLNMPPreflight, submitNativeLNMPPreflight,
  type NativeLNMPCatalog, type NativeLNMPPreflight, type NativeLNMPRequest,
} from './api'

type Props = { connector: string; saved: (operation: LocalOperation) => void }

export function NativeLNMPPanel(props: Props) {
  const [revision, refresh] = useState(0)
  return <section>
    <h3>{translate('delivery.lnmp_release')}</h3>
    <button type="button" onClick={() => refresh((value) => value + 1)}>{translate('ui.refresh_list')}</button>
    <NativeLNMPCatalogForm key={props.connector + ':' + revision} {...props} />
  </section>
}

function NativeLNMPCatalogForm(props: Props) {
  const result = useResourceRead(props.connector, readNativeLNMPTargets)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  if (!Object.keys(result.data).length) return <p role="status">{translate('delivery.lnmp_no_targets')}</p>
  return <NativeLNMPForm {...props} catalog={result.data} />
}

function NativeLNMPForm({ connector, saved, catalog }: Props & { catalog: NativeLNMPCatalog }) {
  const [profile, setProfile] = useState('')
  const [requestedAction, setAction] = useState('')
  const [state, setState] = useState<NativeLNMPPreflight>()
  const [running, setRunning] = useState(false)
  const [error, setError] = useState('')
  const active = useRef<AbortController | null>(null)
  const attempt = useRef<NativeLNMPRequest | null>(null)
  const target = catalog[profile]
  const action = target?.actions.find((value) => value === requestedAction)
  const waiting = state?.status === 'pending' || state?.status === 'claimed'
  const plan = state?.plan

  useEffect(() => () => active.current?.abort(), [])

  useEffect(() => {
    if (!waiting || !state || error) return
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      readNativeLNMPPreflight(connector, state.id, controller.signal).then((status) => {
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
    if (!target || !action || active.current) return
    if (waiting) {
      setError('')
      return
    }
    await perform(async (signal) => {
      const input = (!state && attempt.current) || {
        id: crypto.randomUUID(), profile, generation: target.generation, action,
      }
      attempt.current = input
      setState(undefined)
      const result = await requestNativeLNMPPreflight(connector, input, signal)
      if (!signal.aborted) setState(result)
    })
  }

  async function submit() {
    if (!state || !plan) return
    await perform(async (signal) => {
      const operation = await submitNativeLNMPPreflight(connector, state.id, plan.sha256, signal)
      if (!signal.aborted) saved(operation)
    })
  }

  return <>
    <form className="filters" onSubmit={(event) => { void prepare(event) }}>
      <label>{translate('delivery.lnmp_select_release')}
        <select required value={profile} disabled={running}
          onChange={(event) => { setProfile(event.currentTarget.value); setAction(''); reset() }}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {Object.entries(catalog).sort(([, left], [, right]) =>
            left.site.localeCompare(right.site) || left.version.localeCompare(right.version)).map(([key, item]) =>
            <option key={key} value={key}>{translate('delivery.lnmp_target_option', item.site,
              item.plan.current_version ?? '—', item.version, nativeLNMPModeLabel(item.plan.mode))}</option>)}
        </select>
      </label>
      <label>{translate('ui.operation')}
        <select required value={requestedAction} disabled={!target || running}
          onChange={(event) => { setAction(event.currentTarget.value); reset() }}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {target?.actions.map((item) => <option key={item} value={item}>{operationActionLabel('site-native-lnmp-release', item)}</option>)}
        </select>
      </label>
      <button type="submit" disabled={!action || running || waiting && !error}>{translate('delivery.lnmp_preflight')}</button>
    </form>
    {waiting && !error ? <p role="status">{translate('delivery.lnmp_waiting')}</p> : null}
    {state?.status === 'ineligible' ? <p role="alert">{translate('delivery.lnmp_ineligible')}</p> : null}
    {state?.status === 'unavailable' ? <p role="alert">{translate('delivery.lnmp_unavailable')}</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    {error && waiting ? <button type="button" onClick={reset}>{translate('delivery.lnmp_reset')}</button> : null}
    {plan && state ? <section aria-label={translate('delivery.plan_preview')}>
      <p>{translate('delivery.retirement_expires', dateText(state.expires_at))}</p>
      <PlanDetails plan={plan} id={state.id} />
      <button type="button" disabled={running} onClick={() => { void submit() }}>{translate('delivery.submit')}</button>
    </section> : null}
  </>
}
