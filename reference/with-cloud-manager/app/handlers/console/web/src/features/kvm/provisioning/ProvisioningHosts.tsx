import { translate } from '../../../shared/i18n/runtime'
import { formatList } from '../../../shared/display/list'
import { useCallback } from 'react'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { PagedResults } from '../../../shared/collection/PagedResults'
import { listHosts } from './api'
import type { HostOption } from './schema'

export default function ProvisioningHosts({ base, site, signal, refresh, select }: {
  base: string; site?: string; signal: AbortSignal; refresh: () => void; select: (host: HostOption) => void
}) {
  const read = useCallback((target: string, after: string, readSignal: AbortSignal) => listHosts(target, after, readSignal, site), [site])
  return <>
    <p>{translate('ui.select_a_host_with_a_valid_capacity_to_report_the_actual_remainin')}</p>
    <div className="row-actions"><button type="button" onClick={refresh}>{translate('ui.refresh_candidate_host')}</button></div>
    <PagedResults target={base} read={read} signal={signal}>{(items) => items.length === 0
      ? <p role="status">{translate('ui.there_is_no_room_for_submission_of_the_reserved_host')}</p>
      : <ConsoleTable columns={[translate('ui.cebu_host'), translate('ui.site'), translate('ui.network'), translate('ui.storage_pool')]} rows={items.map((item) => ({
        key: item.site + '/' + item.id,
        cells: [<button type="button" onClick={() => select(item)}>{item.id}</button>, item.site,
          formatList(item.networks), item.shared_storage_pool_id ?? item.storage_pool],
      }))} />}</PagedResults>
  </>
}
