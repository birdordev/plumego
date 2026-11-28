import { translate } from '../../../shared/i18n/runtime'
import type { Grant } from '../schema'
import { RowAction, StateBadge } from '../../../shared/components/RowAction'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { grantPurposes } from '../labels'
import { timestamp } from '../../../shared/display/time'
import { showNativeGrant } from '../access/detail'

export function GrantsTable({ items }: { items: readonly Grant[] }) {
  const columns = [translate('ui.instance'), translate('ui.use'), translate('ui.applicant'), translate('ui.status'), translate('ui.valid_period'), translate('ui.details')]
  const rows = items.map((item) => ({
    key: item.id,
    cells: [
      item.asset_id, grantPurposes[item.purpose as keyof typeof grantPurposes] || item.purpose, item.requester, <StateBadge status={item.status} />,
      timestamp(item.expires_at), <RowAction onClick={() => showNativeGrant(item.id)}>{translate('ui.view')}</RowAction>,
    ],
  }))
  return <ConsoleTable columns={columns} rows={rows} />
}
