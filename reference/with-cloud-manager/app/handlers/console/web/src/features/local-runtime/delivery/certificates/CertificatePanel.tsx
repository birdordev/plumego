import { useEffect, useRef, useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '@/features/local-runtime/format'
import type { LocalOperation } from '../api'
import { PlanDetails } from '../PlanDetails'
import {
  certificatePreflightAPI, type CertificateCatalog, type CertificateMode, type CertificatePreflight, type CertificateRequest,
} from './api'

type Props = { connector: string; mode: CertificateMode; saved: (operation: LocalOperation) => void }

export function CertificatePanel(props: Props) {
  const [revision, refresh] = useState(0)
  return <section>
    <h3>{props.mode === 'automate' ? translate('certificates.acme_enable') : translate('certificates.binding')}</h3>
    <button type="button" onClick={() => refresh((value) => value + 1)}>{translate('ui.refresh_list')}</button>
    <CertificateCatalogForm key={props.connector + ':' + props.mode + ':' + revision} {...props} />
  </section>
}

function CertificateCatalogForm(props: Props) {
  const result = useResourceRead(props.connector, certificatePreflightAPI[props.mode].targets)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  if (!Object.keys(result.data).length) return <p role="status">{
    props.mode === 'automate' ? translate('certificates.acme_no_targets') : translate('certificates.no_targets')
  }</p>
  return <CertificateForm {...props} catalog={result.data} />
}

function CertificateForm({ connector, mode, saved, catalog }: Props & { catalog: CertificateCatalog }) {
  const [profile, setProfile] = useState('')
  const [state, setState] = useState<CertificatePreflight>()
  const [running, setRunning] = useState(false)
  const [error, setError] = useState('')
  const active = useRef<AbortController | null>(null)
  const attempt = useRef<CertificateRequest | null>(null)
  const target = catalog[profile]
  const waiting = state?.status === 'pending' || state?.status === 'claimed'
  const api = certificatePreflightAPI[mode]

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
    await perform(async (signal) => {
      const input = (!state && attempt.current) || { id: crypto.randomUUID(), profile, generation: target.generation }
      attempt.current = input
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
      <label>{mode === 'automate' ? translate('certificates.acme_select_target') : translate('certificates.select_target')}
        <select required value={profile} disabled={running}
          onChange={(event) => { setProfile(event.currentTarget.value); reset() }}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {Object.entries(catalog).sort(([, left], [, right]) => left.domain.localeCompare(right.domain) ||
            left.gateway.localeCompare(right.gateway) || left.version.localeCompare(right.version)).map(([key, item]) =>
            <option key={key} value={key}>{item.self_signed ?
              translate('certificates.self_signed_target', item.domain, item.version, item.gateway) :
              translate('certificates.target_option', item.domain, item.version, item.gateway)}</option>)}
        </select>
      </label>
      <button type="submit" disabled={!target || running || waiting && !error}>{
        mode === 'automate' ? translate('certificates.acme_preflight') : translate('certificates.preflight')
      }</button>
    </form>
    {waiting && !error ? <p role="status">{
      mode === 'automate' ? translate('certificates.acme_waiting') : translate('certificates.waiting')
    }</p> : null}
    {state?.status === 'ineligible' ? <p role="alert">{translate('certificates.ineligible')}</p> : null}
    {state?.status === 'unavailable' ? <p role="alert">{
      mode === 'automate' ? translate('certificates.acme_preflight_unavailable') : translate('certificates.preflight_unavailable')
    }</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    {error && waiting ? <button type="button" onClick={reset}>{translate('certificates.reset')}</button> : null}
    {state?.plan ? <section aria-label={translate('delivery.plan_preview')}>
      <p>{translate('certificates.preflight_expires', dateText(state.expires_at))}</p>
      <PlanDetails plan={state.plan} id={state.id} />
      <button type="button" disabled={running} onClick={() => { void submit() }}>{translate('delivery.submit')}</button>
    </section> : null}
  </>
}
