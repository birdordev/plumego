import { useState } from 'react'
import { projectURL } from '@/features/session/project'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { alertRules } from '../labels'
import { AlertGroupForm } from './AlertGroupForm'
import { readGroups } from './api'

export function AlertGroupsPanel() {
  const target = projectURL() + '/alert-notification-groups'
  const [generation, setGeneration] = useState(0)
  const [saved, setSaved] = useState('')
  return <section>
    <h3>{translate('alert_groups.title')}</h3>
    <p>{translate('alert_groups.help')}</p>
    <button type="button" onClick={() => setGeneration((value) => value + 1)}>{translate('alert_groups.reload')}</button>
    {saved ? <p role="status">{translate('alert_groups.saved', saved)}</p> : null}
    <GroupList key={target + '/' + generation} target={target} onSaved={(id) => {
      setSaved(id)
      setGeneration((value) => value + 1)
    }} />
  </section>
}

function GroupList({ target, onSaved }: { target: string; onSaved: (id: string) => void }) {
  const state = useResourceRead(target, readGroups)
  const [selected, select] = useState<string>()
  if (state.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (state.state === 'error') return <p role="alert">{requestErrorMessage(state.error)}</p>
  const existing = state.data.items.find((group) => group.id === selected)
  return <>
    {state.data.items.length ? <ConsoleTable columns={[
      translate('alert_groups.name'), translate('alert_groups.rules'), translate('alert_groups.receivers'), translate('ui.status'), translate('ui.details'),
    ]} rows={state.data.items.map((group) => ({
      key: group.id,
      cells: [
        group.id,
        <ul>{group.rules.map((rule) => <li key={rule}>{rule === '*' ? translate('alert_groups.all_rules') : (alertRules[rule] ?? rule)}</li>)}</ul>,
        group.active_receivers,
        group.enabled ? translate('alert_groups.enabled') : translate('alert_groups.disabled'),
        <button type="button" onClick={() => select(group.id)} aria-pressed={selected === group.id}>{translate('alert_groups.edit')}</button>,
      ],
    }))} /> : <p>{translate('alert_groups.empty')}</p>}
    {existing ? <button type="button" onClick={() => select(undefined)}>{translate('alert_groups.create')}</button> : null}
    <AlertGroupForm key={existing ? 'edit/' + existing.id : 'create'} target={target} existing={existing} onSaved={(group) => onSaved(group.id)} />
  </>
}
