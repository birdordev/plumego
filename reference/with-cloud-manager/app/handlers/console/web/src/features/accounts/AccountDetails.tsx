import { translate, translateRich } from '../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../shared/api/requests'
import { useResourceRead } from '../../shared/api/useResourceRead'
import { DetailFields } from '../../shared/components/DetailFields'
import { setDetailNotice } from '../../shared/detail/store'
import { AccountChangeForm, type AccountIntent } from './AccountChangeForm'
import { AccountGrants } from './AccountGrants'
import { AccountEventSources } from './event-sources/AccountEventSources'
import { AccountRollout } from './rollout/AccountRollout'
import { AccountSchedules } from './schedules/AccountSchedules'
import { TagAssignment } from './tag-assignment/TagAssignment'
import { readAccount } from './api'
import { providerName } from '../../shared/display/providers'
import { actions, modes, priorityClouds, rolloutProviders, scheduleProviders, verifyCommand, writableClouds } from './labels'
import type { Account } from './schema'

type Props = { target: string; signal: AbortSignal; stamp: number; projects: string[]; refresh: () => void; onSaved: (account: Account) => void }

export default function AccountDetails(props: Props) {
  const result = useResourceRead(props.target, readAccount, props.signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.reading_cloud_account')}</p>
  if (result.state === 'error') return <>
    <p role="alert">{requestErrorMessage(result.error)}</p>
    <button type="button" onClick={props.refresh}>{translate('ui.refresh_cloud_account')}</button>
  </>
  return <AccountWorkspace {...props} account={result.data} />
}

function AccountWorkspace({ account, ...props }: Props & { account: Account }) {
  const [intent, setIntent] = useState<AccountIntent>()
  const [view, setView] = useState<'schedules' | 'rollout' | 'events' | 'tag-assignment'>()
  const command = verifyCommand(account.provider)
  const canChange = account.mode !== 'revoked'
  function choose(next?: AccountIntent) {
    setDetailNotice(props.stamp)
    setIntent(next)
  }
  function backToAccount() {
    setDetailNotice(props.stamp)
    setView(undefined)
  }
  if (intent) return <AccountChangeForm {...props} account={account} intent={intent} cancel={() => choose()} />
  if (view === 'schedules') return <AccountSchedules account={account} target={props.target} stamp={props.stamp} signal={props.signal}
    back={backToAccount} />
  if (view === 'events') return <AccountEventSources target={props.target} stamp={props.stamp} signal={props.signal} back={backToAccount} />
  if (view === 'rollout') return <AccountRollout account={account} target={props.target} stamp={props.stamp} signal={props.signal}
    back={backToAccount} />
  if (view === 'tag-assignment') return <TagAssignment target={props.target} stamp={props.stamp} signal={props.signal}
    projects={[...new Set([account.project, ...props.projects])]} back={backToAccount} />
  const options: AccountIntent['action'][] = ['rotate', account.mode === 'suspended' ? 'resume' : 'suspend']
  if (props.projects.length) options.push('share', 'transfer')
  if (writableClouds.has(account.provider)) {
    if (account.mode === 'read_only') options.push('enable-write')
    if (account.mode === 'write_enabled') options.push('disable-write')
  }
  if (account.provider === 'redfish' && account.mode === 'read_only') options.push('enable-bare-metal-power')
  if (account.provider === 'redfish' && account.mode === 'write_enabled') options.push('disable-bare-metal-power')
  const verificationCommand = 'cloud-manager ' + command + ' TENANT ACCOUNT'
  return <>
    <DetailFields fields={[
      [translate('ui.account'), account.id], [translate('ui.provider'), providerName(account.provider)], [translate('ui.status'), modes[account.mode]], [translate('ui.owning_project'), account.project],
      [translate('ui.version_5f76b2bf'), account.revision],
    ]} />
    {account.mode === 'pending' && command && <p>{translateRich('ui.account_verification_command_hint', <code>{verificationCommand}</code>)}</p>}
    <div className="row-actions">
      <button type="button" onClick={props.refresh}>{translate('ui.refresh_cloud_account')}</button>
      {canChange && <button type="button" onClick={() => setView('tag-assignment')}>{translate('ui.account_tag_assignment')}</button>}
      {scheduleProviders.has(account.provider) && <button type="button" onClick={() => setView('schedules')}>{translate('ui.inventory_schedule')}</button>}
      {(priorityClouds.has(account.provider) || account.provider === 'redfish') && <button type="button" onClick={() => setView('events')}>{translate('ui.inventory_event_sources')}</button>}
      {rolloutProviders.has(account.provider) && <button type="button" onClick={() => setView('rollout')}>{translate('ui.operation_quantification_policy')}</button>}
      {canChange && options.map((action) => <button type="button" key={action} onClick={() => choose({ action })}>{actions[action]}</button>)}
    </div>
    <AccountGrants target={props.target} signal={props.signal} revoke={canChange ? (project) => choose({ action: 'unshare', project }) : undefined} />
  </>
}
