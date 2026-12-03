import { translate } from '../../../shared/i18n/runtime'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { openDetail } from '../../../shared/detail/store'
import { showOperation } from '../../operations/detail/open'
import { projectURL } from '../../session/project'
import { sessionSnapshot } from '../../session/store'
import { pendingCatalogLaunch } from './attempts'
import { sendCatalogLaunch } from './submit'

function currentPendingLaunch() {
  return sessionSnapshot() ? pendingCatalogLaunch(projectURL()) : undefined
}

export function canRetryCatalogLaunch() {
  return Boolean(currentPendingLaunch())
}

export function retryPendingCatalogLaunch() {
  const attempt = currentPendingLaunch()
  if (!attempt) return
  openDetail(translate('catalog.launch.recoverTitle'), (stamp) => <>
    <p>{attempt.name}</p>
    <p>{translate('catalog.launch.recoverHint')}</p>
    <DetailForm stamp={stamp} submitLabel={translate('catalog.launch.recoverAction')} onSubmit={() => sendCatalogLaunch(attempt)}
      onSaved={(receipt) => showOperation(receipt.id)} />
  </>)
}
