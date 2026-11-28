import { translate } from '../../shared/i18n/runtime'
import type { z } from 'zod'
import type { catalogTemplateSchema } from './schema'
import { RowAction } from '../../shared/components/RowAction'
import { ConsoleTable } from '../../shared/components/ConsoleTable'
import { showCatalogTemplate } from './templates/detail'

type Template = z.infer<typeof catalogTemplateSchema>

export function CatalogTable({ items }: { items: readonly Template[] }) {
  const columns = [translate('ui.templates'), translate('ui.version_5f76b2bf'), translate('ui.account_geographical'), translate('ui.specifications'), translate('ui.status'), translate('ui.operation')]
  const rows = items.map((item) => ({
    key: item.id,
    cells: [
      <div>{item.title}<span className="minor">{item.id}</span></div>,
      item.version, item.account + ' / ' + item.region, item.size, item.enabled ? translate('ui.enabled') : translate('ui.disabled_a8c3698b'),
      <RowAction onClick={() => showCatalogTemplate(item)}>{translate('ui.view')}</RowAction>,
    ],
  }))
  return <ConsoleTable columns={columns} rows={rows} />
}
