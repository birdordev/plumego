import type { ComponentProps } from 'react'
import { CollectionFilters } from '../../../shared/collection/CollectionFilters'
import { CollectionPage } from '../../../shared/collection/CollectionPage'
import { useCollection } from '../../../shared/collection/useCollection'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { SelectField } from '../../../shared/components/SelectField'
import { providerName } from '../../../shared/display/providers'
import { timestamp } from '../../../shared/display/time'
import { translate } from '../../../shared/i18n/runtime'
import { idleResourceCollection, type IdleResource } from './collection'

const labels = { volume: translate('ui.idle_resource_data_volume'), 'elastic-ip': translate('ui.idle_resource_elastic_ip') }
const choices = [['', translate('ui.all')], ['volume', labels.volume], ['elastic-ip', labels['elastic-ip']]] as const
const columns = [translate('ui.name'), translate('ui.resource_type'), translate('ui.account_geographical'),
  translate('ui.idle_resource_capacity'), translate('ui.idle_resource_observed_at'), translate('ui.idle_resource_full_scan')]

type AssetLink = (asset: IdleResource) => Pick<ComponentProps<'a'>, 'href' | 'onClick'>

export default function IdleResourcesPage({ assetLink }: { assetLink: AssetLink }) {
  const page = useCollection(idleResourceCollection)
  if (!page) return null
  const filters = <CollectionFilters values={page.filters} onApply={idleResourceCollection.applyFilters}>{(values) => <>
    <SelectField label={translate('ui.resource_type')} name="kind" initialValue={values.get('kind')} options={choices} />
    <label>{translate('ui.account')}<input name="account" defaultValue={values.get('account') ?? ''} maxLength={256} /></label>
    <label>{translate('ui.region')}<input name="region" defaultValue={values.get('region') ?? ''} maxLength={256} /></label>
  </>}</CollectionFilters>
  const rows = page.items.map((item) => ({
    key: JSON.stringify([item.account, item.region, item.kind, item.id]),
    cells: [
      <div><a {...assetLink(item)}>{item.name || item.id}</a>{item.name && item.name !== item.id && <span className="minor">{item.id}</span>}</div>,
      labels[item.kind],
      <div>{item.account} / {item.region}<span className="minor">{providerName(item.provider)}</span></div>,
      item.size_gib ?? '—',
      timestamp(item.observed_at),
      timestamp(item.completed_at),
    ],
  }))
  return <CollectionPage {...page} onLoadNext={idleResourceCollection.loadNext} filters={filters}
    tools={<p className="hint">{translate('ui.idle_resource_review_hint')}</p>}>
    <ConsoleTable columns={columns} rows={rows} />
  </CollectionPage>
}
