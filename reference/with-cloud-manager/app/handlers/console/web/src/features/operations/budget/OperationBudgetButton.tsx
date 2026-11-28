import { translate } from '../../../shared/i18n/runtime'
import { useState, type FormEvent } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { openDetail, setDetailNotice } from '../../../shared/detail/store'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { projectPath } from '../../session/project'
import { sessionSnapshot } from '../../session/store'
import { readOperationBudget, saveOperationBudget, type OperationBudget } from './api'

export function OperationBudgetButton() {
  function open() {
    const session = sessionSnapshot()
    if (!session) return
    const target = projectPath(session) + '/operation-budget'
    openDetail(translate('ui.project_operation_quota'), (stamp, signal) => <BudgetDrawer key={stamp}
      target={target} admin={session.project.role === 'admin'} stamp={stamp} signal={signal} />)
  }
  return <button type="button" onClick={open}>{translate('ui.view_item_quota')}</button>
}

type Props = { target: string; admin: boolean; stamp: number; signal: AbortSignal }

function BudgetDrawer(props: Props) {
  const [refresh, setRefresh] = useState(0)
  function reload() {
    setDetailNotice(props.stamp)
    setRefresh((current) => current + 1)
  }
  return <BudgetContent key={refresh} {...props} reload={reload} />
}

function BudgetContent(props: Props & { reload: () => void }) {
  const result = useResourceRead(props.target, readOperationBudget, props.signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.reading_item_quota')}</p>
  if (result.state === 'error') return <>
    <p className="notice" role="alert" data-error="true">{requestErrorMessage(result.error)}</p>
    <button type="button" onClick={props.reload}>{translate('ui.try_again')}</button>
  </>
  return <BudgetEditor {...props} initial={result.data} />
}

function BudgetEditor({ initial, target, admin, stamp, signal, reload }: Props & {
  initial: OperationBudget; reload: () => void
}) {
  const [budget, setBudget] = useState(initial)
  const { busy, run } = useDetailAction(stamp)

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    const input = {
      max_active: Number(form.get('max_active')),
      max_managed_instances: Number(form.get('max_managed_instances')),
      approval_timeout_seconds: Number(form.get('approval_timeout_seconds')),
    }
    if (input.approval_timeout_seconds > 0 && input.approval_timeout_seconds < 60) {
      setDetailNotice(stamp, translate('ui.operation_approval_timeout_range'), true)
      return
    }
    void run(async () => {
      try {
        return await saveOperationBudget(target, budget.revision, input, signal)
      } catch (error) {
        if (error instanceof ConsoleRequestError && error.status === 412) {
          throw new Error(translate('ui.quota_version_changed_read_it_again_check_and_submit_the_amount'))
        }
        throw error
      }
    }, (saved) => {
      setBudget(saved)
      setDetailNotice(stamp, translate('ui.saved_item_quota'))
    })
  }

  return <>
    <DetailFields fields={[
      [translate('ui.active_operational_occupancy_maximum'), `${budget.active_operations} / ${budget.max_active}`],
      [translate('ui.pre_occupied_cap_for_instance'), `${budget.reserved_instances} / ${budget.max_managed_instances}`],
      [translate('ui.quota_version'), budget.revision],
      [translate('ui.operation_approval_timeout'), budget.approval_timeout_seconds || translate('ui.operation_approval_no_deadline')],
    ]} />
    {admin ? <form className="filters" key={budget.revision} onSubmit={save} aria-busy={busy}>
      <label>{translate('ui.active_operations_upper_limit')}<input name="max_active" type="number" step={1} min={1} max={10000}
        defaultValue={budget.max_active} required disabled={busy} /></label>
      <label>{translate('ui.set_a_cap_on_the_managed_case')}<input name="max_managed_instances" type="number" step={1} min={0} max={100000}
        defaultValue={budget.max_managed_instances} required disabled={busy} /></label>
      <label>{translate('ui.operation_approval_timeout')}<input name="approval_timeout_seconds" type="number" step={1} min={0}
        max={604800} defaultValue={budget.approval_timeout_seconds} required disabled={busy} /></label>
      <p className="hint">{translate('ui.operation_approval_timeout_range')}</p>
      <p className="hint">{translate('ui.the_established_ceiling_is_used_for_follow_up_processing_and_is_m')}</p>
      <div className="row-actions">
        <button type="submit" className="primary" disabled={busy}>{translate('ui.storage_level')}</button>
        <button type="button" disabled={busy} onClick={reload}>{translate('ui.reload')}</button>
      </div>
    </form> : <button type="button" onClick={reload}>{translate('ui.refresh_level')}</button>}
  </>
}
