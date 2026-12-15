import { useState, type FormEvent } from 'react'
import { translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { recoveryConnector, recoveryDate, recoveryKind, recoveryOutcome, recoveryStatus } from './api'
import { recoveryKindLabel, recoveryOutcomeLabel, recoveryStatusLabel } from './labels'
import { RecoveryLedgerTable } from './RecoveryLedgerTable'
import { RecoveryLedgerExport } from './RecoveryLedgerExport'

type Props = { base: string; tenant: string; project: string; filters: string; commitFilters: (filters: string) => string; admin: boolean }

export default function RecoveryLedgerPage(props: Props) {
  return <LedgerWorkspace key={JSON.stringify([props.base, props.filters])} {...props} />
}

function LedgerWorkspace({ base, tenant, project, filters, commitFilters, admin }: Props) {
  const applied = new URLSearchParams(filters)
  const [connector, setConnector] = useState(applied.get('connector') ?? '')
  const [kind, setKind] = useState(applied.get('kind') ?? '')
  const [status, setStatus] = useState(applied.get('status') ?? '')
  const [outcome, setOutcome] = useState(recoveryOutcome.safeParse(applied.get('outcome')).data ?? '')
  const [from, setFrom] = useState(applied.get('from') ?? '')
  const [through, setThrough] = useState(applied.get('through') ?? '')
  const [after, setAfter] = useState('')
  const [revision, refresh] = useState(0)
  const connectorOK = connector === '' || recoveryConnector.safeParse(connector).success
  const datesOK = (!from || recoveryDate.safeParse(from).success) && (!through || recoveryDate.safeParse(through).success) &&
    (!from || !through || from <= through)

  function apply(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!connectorOK || !datesOK) return
    const selected = new URLSearchParams()
    if (connector) selected.set('connector', connector)
    if (kind) selected.set('kind', kind)
    if (status) selected.set('status', status)
    if (outcome) selected.set('outcome', outcome)
    if (from) selected.set('from', from)
    if (through) selected.set('through', through)
    setAfter('')
    commitFilters(selected.toString())
  }

  function clear() {
    setConnector('')
    setKind('')
    setStatus('')
    setOutcome('')
    setFrom('')
    setThrough('')
    setAfter('')
    commitFilters('')
  }

  const siteQuery = new URLSearchParams({ delivery: '1' })
  const activeConnector = applied.get('connector')
  if (activeConnector) siteQuery.set('connector', activeConnector)
  if (after) applied.set('after', after)
  const target = base + '/recovery-operations' + (applied.size ? '?' + applied : '')
  return <>
    <form className="filters" onSubmit={apply}>
      <label>{translate('recovery_ledger.connector')}
        <input type="text" maxLength={128} autoComplete="off" value={connector}
          onChange={(event) => setConnector(event.currentTarget.value)} aria-invalid={!connectorOK} />
      </label>
      <label>{translate('recovery_ledger.kind')}
        <select value={kind} onChange={(event) => setKind(event.currentTarget.value)}>
          <option value="">{translate('ui.all')}</option>
          {recoveryKind.options.map((option) => <option key={option} value={option}>{recoveryKindLabel(option)}</option>)}
        </select>
      </label>
      <label>{translate('ui.status')}
        <select value={status} onChange={(event) => setStatus(event.currentTarget.value)}>
          <option value="">{translate('ui.all')}</option>
          {recoveryStatus.options.map((option) => <option key={option} value={option}>{recoveryStatusLabel(option)}</option>)}
        </select>
      </label>
      <label>{translate('recovery_ledger.outcome')}
        <select value={outcome} onChange={(event) => setOutcome(recoveryOutcome.safeParse(event.currentTarget.value).data ?? '')}>
          <option value="">{translate('ui.all')}</option>
          {recoveryOutcome.options.map((option) => <option key={option} value={option}>{recoveryOutcomeLabel(option)}</option>)}
        </select>
      </label>
      <label>{translate('recovery_ledger.created_from')}
        <input type="date" min="0001-01-01" max="9999-12-31" value={from} aria-invalid={!datesOK}
          onChange={(event) => setFrom(event.currentTarget.value)} />
      </label>
      <label>{translate('recovery_ledger.created_through')}
        <input type="date" min="0001-01-01" max="9999-12-31" value={through} aria-invalid={!datesOK}
          onChange={(event) => setThrough(event.currentTarget.value)} />
      </label>
      <button type="submit" disabled={!connectorOK || !datesOK}>{translate('recovery_ledger.apply')}</button>
      <button type="button" onClick={clear}>{translate('ui.clear_filters')}</button>
    </form>
    {!connectorOK && <p role="alert">{translate('recovery_ledger.invalid_connector')}</p>}
    {!datesOK && <p role="alert">{translate('recovery_ledger.invalid_dates')}</p>}
    <div className="row-actions">
      {admin && <a href={workspaceHref(project, 'local-runtime', siteQuery.toString())}>{translate('recovery_ledger.open_site')}</a>}
      <button type="button" onClick={() => { setAfter(''); refresh((value) => value + 1) }}>{translate('ui.refresh_list')}</button>
      <RecoveryLedgerExport base={base} tenant={tenant} project={project} filters={filters} />
      {after && <button type="button" onClick={() => setAfter('')}>{translate('ui.back_to_first_page')}</button>}
    </div>
    <RecoveryLedgerTable key={JSON.stringify([target, revision])} target={target} project={project} next={setAfter} />
  </>
}
