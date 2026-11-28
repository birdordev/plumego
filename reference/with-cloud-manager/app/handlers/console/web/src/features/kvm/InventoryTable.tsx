import { translate } from '../../shared/i18n/runtime'
import { ConsoleTable } from '../../shared/components/ConsoleTable'
import { timestamp } from '../../shared/display/time'
import type { Project } from '../session/store'
import { showInventoryDetail } from './detail/open'
import { hostStatus, vmStatus } from './labels'
import type { InventoryItem, InventoryKind } from './schema'

const columns = {
  hosts: [translate('ui.cebu_host'), translate('ui.site'), translate('ui.fault_fields'), translate('ui.status'), translate('ui.it_s_been_reported_recently')],
  vms: [translate('ui.virtual_machine'), translate('ui.site'), translate('ui.cebu_host'), translate('ui.status'), 'IPv4'],
}

export function InventoryTable({ base, kind, items, role }: {
  base: string; kind: InventoryKind; items: readonly InventoryItem[]; role: Project['role']
}) {
  return <ConsoleTable columns={columns[kind]} rows={items.map((item) => ({
    key: item.site + '/' + item.id,
    cells: [
      <button type="button" onClick={() => showInventoryDetail(base, item, role)}>{item.id}</button>,
      item.site,
      ...(item.kind === 'hosts'
        ? [item.failure_domain, hostStatus(item), timestamp(item.reported_at)]
        : [item.host, vmStatus(item.state), item.ipv4]),
    ],
  }))} />
}
