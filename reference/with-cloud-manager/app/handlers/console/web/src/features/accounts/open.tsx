import { translate } from '../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { closeDetail, openDetail } from '../../shared/detail/store'
import { setWorkspaceNotice } from '../../shared/feedback/notice'

const AccountDetails = lazy(() => import('./AccountDetails'))
const CreateAccount = lazy(() => import('./CreateAccount'))

type Context = { target: string; project: string; projects: string[]; onChanged: () => void }

export function openAccount(context: Context, id: string) {
  const refresh = () => openAccount(context, id)
  openDetail(translate('ui.cloud_account_details'), (stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.loading_cloud_account')}</p>}>
    <AccountDetails target={context.target + '/' + encodeURIComponent(id)} stamp={stamp} signal={signal}
      projects={context.projects} refresh={refresh} onSaved={(updated) => {
        context.onChanged()
        if (updated.project === context.project) {
          refresh()
          return
        }
        closeDetail()
        setWorkspaceNotice((translate('ui.account_transferred_to_item') + ' ') + updated.project + '。')
      }} />
  </Suspense>)
}

export function openNewAccount(context: Context) {
  openDetail(translate('ui.registration_of_cloud_accounts'), (stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.loading_registration_form')}</p>}>
    <CreateAccount target={context.target} stamp={stamp} signal={signal} onSaved={(account) => {
      context.onChanged()
      openAccount(context, account.id)
    }} />
  </Suspense>)
}
