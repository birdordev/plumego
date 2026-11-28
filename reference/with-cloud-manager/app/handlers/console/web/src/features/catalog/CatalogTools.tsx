import { translate } from '../../shared/i18n/runtime'
import { useSyncExternalStore } from 'react'
import { catalogCollection } from './collection'
import { subscribeCatalogRetry } from './launch/attempts'
import { canRetryCatalogLaunch, retryPendingCatalogLaunch } from './launch/retry'
import { showCatalogEditor } from './templates/publish'
import { showCatalogTemplate } from './templates/detail'

export function CatalogTools({ admin }: { admin: boolean }) {
  const canRetry = useSyncExternalStore(subscribeCatalogRetry, canRetryCatalogLaunch)
  return (
    <div id="catalog-tools" className="filters">
      {admin ? <button id="catalog-create" onClick={() => showCatalogEditor(undefined, showCatalogTemplate)} className="primary" type="button">{translate('ui.publishing_templates')}</button> : null}
      <button id="catalog-refresh" onClick={() => void catalogCollection.refresh()} type="button">{translate('ui.refresh_directory')}</button>
      {canRetry ? <button id="catalog-retry" onClick={retryPendingCatalogLaunch} type="button">{translate('ui.applications_pending_confirmation')}</button> : null}
    </div>
  )
}
