import { useState } from 'react'
import { projectURL } from '@/features/session/project'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { alertRules } from '../labels'
import { cancelMaintenance, readMaintenance } from './api'
import { MaintenanceForm } from './MaintenanceForm'

const dateFormat = new Intl.DateTimeFormat(consoleLocale, { dateStyle: 'medium', timeStyle: 'short' })
const statusLabels = {
  active: translate('alert_maintenance.active'),
  scheduled: translate('alert_maintenance.scheduled'),
  ended: translate('alert_maintenance.ended'),
  cancelled: translate('alert_maintenance.cancelled'),
}

export function MaintenancePanel() {
  const target = projectURL() + '/alert-maintenance-windows'
  const [generation, setGeneration] = useState(0)
  const [status, setStatus] = useState('')
  const refresh = () => setGeneration((value) => value + 1)
  const onChanged = (message: string) => {
    setStatus(message)
    refresh()
  }
  return <section aria-label={translate('alert_maintenance.title')}>
    <h3>{translate('alert_maintenance.title')}</h3>
    <p>{translate('alert_maintenance.help')}</p>
    <button type="button" onClick={refresh}>{translate('alert_maintenance.reload')}</button>
    {status ? <p role="status">{status}</p> : null}
    <MaintenanceList key={target + '/' + generation} target={target} onChanged={onChanged} />
  </section>
}

function MaintenanceList({ target, onChanged }: { target: string; onChanged: (message: string) => void }) {
  const state = useResourceRead(target, readMaintenance)
  const [selected, select] = useState('')
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  async function cancel(id: string) {
    setError('')
    setPending(true)
    try {
      await cancelMaintenance(target, id)
      onChanged(translate('alert_maintenance.cancelled_notice', id))
    } catch (reason: unknown) {
      setError(requestErrorMessage(reason))
    } finally {
      setPending(false)
    }
  }
  if (state.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (state.state === 'error') return <p role="alert">{requestErrorMessage(state.error)}</p>
  return <>
    {state.data.items.length ? <ConsoleTable columns={[
      translate('alert_maintenance.name'), translate('alert_maintenance.rules'), translate('alert_maintenance.starts'),
      translate('alert_maintenance.ends'), translate('ui.status'), translate('ui.details'),
    ]} rows={state.data.items.map((item) => ({
      key: item.id,
      cells: [
        item.id,
        item.rules.map((rule) => rule === '*' ? translate('alert_groups.all_rules') : (alertRules[rule] ?? rule)).join(', '),
        dateFormat.format(new Date(item.starts_at)),
        dateFormat.format(new Date(item.cancelled_at ?? item.ends_at)),
        statusLabels[item.status],
        item.status === 'active' || item.status === 'scheduled'
          ? <button type="button" aria-pressed={selected === item.id} disabled={pending} onClick={() => select(item.id)}>
            {translate('alert_maintenance.end_window')}
          </button> : null,
      ],
    }))} /> : <p>{translate('alert_maintenance.empty')}</p>}
    {selected ? <fieldset disabled={pending}>
      <legend>{translate('alert_maintenance.confirm', selected)}</legend>
      <button type="button" onClick={() => { void cancel(selected) }}>{translate('alert_maintenance.confirm_end')}</button>
      <button type="button" onClick={() => { setError(''); select('') }}>{translate('alert_maintenance.keep')}</button>
    </fieldset> : null}
    {error ? <p role="alert">{error}</p> : null}
    <MaintenanceForm target={target} onSaved={() => onChanged(translate('alert_maintenance.saved'))} />
  </>
}
