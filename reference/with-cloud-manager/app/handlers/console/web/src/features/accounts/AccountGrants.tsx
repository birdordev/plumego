import { translate } from '../../shared/i18n/runtime'
import { PagedResults } from '../../shared/collection/PagedResults'
import { ConsoleTable } from '../../shared/components/ConsoleTable'
import { listGrants } from './api'

export function AccountGrants({ target, signal, revoke }: {
  target: string; signal: AbortSignal; revoke?: (project: string) => void
}) {
  const columns = [translate('ui.shared_items'), translate('ui.permissions')]
  if (revoke) columns.push(translate('ui.operation'))
  return <section aria-label={translate('ui.account_sharing_authorization')}>
    <h3>{translate('ui.shared_authorizations')}</h3>
    <PagedResults target={target} signal={signal} read={listGrants}>{(items) => items.length
      ? <ConsoleTable columns={columns} rows={items.map((item) => ({
        key: item.project,
        cells: [item.project, item.allow_write ? translate('ui.read_and_write') : translate('ui.read_only'), ...(revoke ? [
          <button type="button" onClick={() => revoke(item.project)} aria-label={(translate('ui.unshare_sharing') + ' ') + item.project}>{translate('ui.unshare_sharing')}</button>,
        ] : [])],
      }))} />
      : <p>{translate('ui.there_is_no_shared_mandate')}</p>}</PagedResults>
  </section>
}
