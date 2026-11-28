import { translate } from '../../shared/i18n/runtime'
import { useState } from 'react'
import { PagedResults } from '../../shared/collection/PagedResults'
import { ConsoleTable } from '../../shared/components/ConsoleTable'
import { StateBadge } from '../../shared/components/RowAction'
import { providerName } from '../../shared/display/providers'
import { listAccounts } from './api'
import { modes } from './labels'
import { openAccount, openNewAccount } from './open'

type Props = { base: string; project: string; projects: string[] }

export default function AccountsPage(props: Props) {
  return <ProjectAccounts key={props.base} {...props} />
}

function ProjectAccounts({ base, project, projects }: Props) {
  const [refresh, setRefresh] = useState(0)
  const target = base + '/cloud-accounts'
  const context = { target, project, projects, onChanged: () => setRefresh((value) => value + 1) }
  return <>
    <div className="row-actions">
      <button type="button" className="primary" onClick={() => openNewAccount(context)}>{translate('ui.registration_of_cloud_accounts')}</button>
      <button type="button" onClick={context.onChanged}>{translate('ui.refresh_account_list')}</button>
    </div>
    <PagedResults key={refresh} target={target} read={listAccounts}>{(items) => items.length
      ? <ConsoleTable columns={[translate('ui.account'), translate('ui.provider'), translate('ui.status'), translate('ui.version_5f76b2bf')]} rows={items.map((item) => ({
        key: item.id,
        cells: [<button type="button" onClick={() => openAccount(context, item.id)}>{item.id}</button>,
          providerName(item.provider), <StateBadge status={item.mode} label={modes[item.mode]} />, item.revision],
      }))} />
      : <p>{translate('ui.the_current_project_does_not_have_its_own_cloud_account')}</p>}</PagedResults>
  </>
}
