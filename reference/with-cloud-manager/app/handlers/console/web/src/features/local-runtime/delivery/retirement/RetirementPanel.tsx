import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '@/features/local-runtime/format'
import { PreflightResult } from '../PreflightResult'
import { useConnectorPreflight } from '../useConnectorPreflight'
import type { LocalOperation } from '../api'
import { retirementAPI, type RetirementCatalog } from './api'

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
  const result = useResourceRead(props.connector, retirementAPI.targets)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  if (!Object.keys(result.data).length) return <p role="status">{translate('delivery.retirement_no_targets')}</p>
  return <RetirementForm {...props} catalog={result.data} />
}

function RetirementForm({ connector, catalog, saved }: Props & { catalog: RetirementCatalog }) {
  const [profile, setProfile] = useState('')
  const [recovery, setRecovery] = useState('')
  const [day, setDay] = useState('')
  const flow = useConnectorPreflight(connector, retirementAPI, saved)
  const { waiting, error, reset } = flow
  const running = flow.running || flow.unconfirmed
  const target = catalog[profile]
  const point = target?.recovery_points.find(({ id }) => id === recovery)
  const today = new Date().toISOString().slice(0, 10)
  const minimum = target?.min_protect_until?.slice(0, 10) ?? today
  const deadline = day && day >= today && day >= minimum ? day + 'T23:59:59Z' : ''


  function prepare(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!target || !point || !deadline) return
    void flow.prepare(() => ({
      profile, generation: target.generation, recovery_point: point.id, recovery_sha256: point.sha256, protect_until: deadline,
    }))
  }

  return <>
    <form className="filters" onSubmit={prepare}>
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
    <PreflightResult flow={flow} labels={{
      waiting: translate('delivery.retirement_waiting'),
      ineligible: translate('delivery.retirement_ineligible'),
      unavailable: translate('delivery.retirement_unavailable'),
    }} />
  </>
}
