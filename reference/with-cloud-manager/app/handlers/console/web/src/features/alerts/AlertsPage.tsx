import { useState } from 'react'
import { alertsCollection } from './collection'
import { CollectionPage } from '@/shared/collection/CollectionPage'
import { useCollection } from '@/shared/collection/useCollection'
import { AlertsTable } from './AlertsTable'
import { CollectionFilters } from '@/shared/collection/CollectionFilters'
import { AlertFilters } from './filters'
import { AlertGroupsPanel } from './groups/AlertGroupsPanel'
import { translate } from '@/shared/i18n/runtime'

export default function AlertsPage({ admin }: { admin: boolean }) {
  const page = useCollection(alertsCollection)
  const [groups, setGroups] = useState(false)
  if (!page) return null
  const filters = <CollectionFilters values={page.filters} onApply={alertsCollection.applyFilters}>
    {(values) => <AlertFilters values={values} admin={admin} />}
  </CollectionFilters>
  return <CollectionPage {...page} onLoadNext={alertsCollection.loadNext} filters={filters} tools={admin ? <button type="button" aria-expanded={groups}
    onClick={() => setGroups((open) => !open)}>{translate('alert_groups.title')}</button> : undefined}>
    {admin && groups ? <AlertGroupsPanel /> : null}
    <AlertsTable items={page.items} />
  </CollectionPage>
}
