import { translate } from '../../shared/i18n/runtime'
import { useState } from 'react'
import { useDetailAction } from '../../shared/detail/useDetailAction'
import { changeAccount } from './api'
import { actions } from './labels'
import { credentialPattern, credentialRef, type Account, type AccountChange } from './schema'

export type AccountIntent = { action: AccountChange['action']; project?: string }

const effects: Partial<Record<AccountChange['action'], string>> = {
  rotate: translate('ui.account_needs_recalibration_the_disabled_account_will_be_disabled'),
  suspend: translate('ui.after_disablement_the_new_inventory_plan_was_stopped_and_the_old'),
  resume: translate('ui.upon_recovery_access_to_identification_is_pending'),
  share: translate('ui.the_target_item_can_read_the_assets_to_which_the_inheritance_acco'),
  unshare: translate('ui.the_target_project_will_lose_access_to_assets_acquired_through_th'),
  transfer: translate('ui.the_account_attribution_will_be_transferred_to_the_target_project'),
  'enable-write': translate('ui.the_account_can_accept_cloud_operations_under_each_action_s_permi'),
  'disable-write': translate('ui.the_account_returns_to_read_only_earlier_tasks_without_a_recorded'),
  'enable-bare-metal-power': translate('ui.the_account_is_allowed_to_handle_naked_metal_power_operations_tha'),
  'disable-bare-metal-power': translate('ui.account_will_be_restored_to_read_only'),
}

export function AccountChangeForm({ account, intent, target, projects, stamp, signal, cancel, refresh, onSaved }: {
  account: Account; intent: AccountIntent; target: string; projects: string[]; stamp: number; signal: AbortSignal
  cancel: () => void; refresh: () => void; onSaved: (account: Account) => void
}) {
  const [ref, setRef] = useState('')
  const [project, setProject] = useState(intent.project ?? '')
  const { busy, run } = useDetailAction(stamp)
  const { action } = intent
  const chooseProject = action === 'share' || action === 'transfer'
  const enabled = action === 'rotate' ? credentialRef.safeParse(ref).success : !chooseProject || projects.includes(project)

  return <form className="catalog-form" onSubmit={(event) => {
    event.preventDefault()
    if (!enabled) return
    const change: AccountChange = action === 'rotate' ? { action, credential_ref: ref }
      : action === 'share' || action === 'transfer' || action === 'unshare' ? { action, target_project: project } : { action }
    void run(() => changeAccount(target, account.revision, change, signal), onSaved)
  }}>
    <h3>{actions[action]}</h3>
    <p>{intent.project ? translate('ui.account_project_reference_with_revision', account.id, account.revision, intent.project)
      : translate('ui.account_reference_with_revision', account.id, account.revision)}</p>
    <p>{effects[action]}</p>
    {action === 'rotate' && <label>{translate('ui.new_credential_reference')}<input type="password" autoComplete="off" value={ref} required
      pattern={credentialPattern} maxLength={256} disabled={busy} onChange={(event) => setRef(event.target.value)} /></label>}
    {chooseProject && <label>{translate('ui.target_items')}<select value={project} required disabled={busy} onChange={(event) => setProject(event.target.value)}>
      <option value="">{translate('ui.select_target_item')}</option>
      {projects.map((id) => <option key={id} value={id}>{id}</option>)}
    </select></label>}
    <div className="row-actions">
      <button className="primary" disabled={busy || !enabled}>{translate('ui.confirm_named_action', actions[action])}</button>
      <button type="button" disabled={busy} onClick={cancel}>{translate('ui.cancel')}</button>
      <button type="button" disabled={busy} onClick={refresh}>{translate('ui.reread_accounts')}</button>
    </div>
  </form>
}
