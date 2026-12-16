import { useState } from 'react'
import { alertsCollection } from './collection'
import { CollectionPage } from '@/shared/collection/CollectionPage'
import { useCollection } from '@/shared/collection/useCollection'
import { AlertsTable } from './AlertsTable'
import { CollectionFilters } from '@/shared/collection/CollectionFilters'
import { AlertFilters } from './filters'
import { AlertGroupsPanel } from './groups/AlertGroupsPanel'
import { MaintenancePanel } from './maintenance/MaintenancePanel'
import { AlertDeliveryPanel } from './delivery/AlertDeliveryPanel'
import { AlertRulesPanel } from './rules/AlertRulesPanel'
import { translate } from '@/shared/i18n/runtime'

export default function AlertsPage({ admin }: { admin: boolean }) {
  const page = useCollection(alertsCollection)
  const [panel, setPanel] = useState<'rules' | 'groups' | 'maintenance' | 'delivery'>()
  if (!page) return null
  const filters = <CollectionFilters values={page.filters} onApply={alertsCollection.applyFilters}>
    {(values) => <AlertFilters values={values} admin={admin} />}
  </CollectionFilters>
  return <CollectionPage {...page} onLoadNext={alertsCollection.loadNext} filters={filters} tools={admin ? <>
    <button type="button" aria-expanded={panel === 'rules'} onClick={() => setPanel(panel === 'rules' ? undefined : 'rules')}>
      {translate('alert_rules.title')}
    </button>
    <button type="button" aria-expanded={panel === 'groups'} onClick={() => setPanel(panel === 'groups' ? undefined : 'groups')}>
      {translate('alert_groups.title')}
    </button>
    <button type="button" aria-expanded={panel === 'maintenance'} onClick={() => setPanel(panel === 'maintenance' ? undefined : 'maintenance')}>
      {translate('alert_maintenance.title')}
    </button>
    <button type="button" aria-expanded={panel === 'delivery'} onClick={() => setPanel(panel === 'delivery' ? undefined : 'delivery')}>
      {translate('alert_delivery.title')}
    </button>
  </> : undefined}>
    {admin && panel === 'rules' ? <AlertRulesPanel /> : null}
    {admin && panel === 'groups' ? <AlertGroupsPanel /> : null}
    {admin && panel === 'maintenance' ? <MaintenancePanel /> : null}
    {admin && panel === 'delivery' ? <AlertDeliveryPanel reference={new URLSearchParams(page.filters).get('ref') ?? ''} /> : null}
    <AlertsTable items={page.items} />
  </CollectionPage>
}
