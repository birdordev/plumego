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
  openDetail(translate('ui.application_to_retest_an_instance'), (stamp) => <>
    <p>{attempt.name}</p>
    <DetailForm stamp={stamp} submitLabel={translate('ui.try_again_using_original_key_etc')} onSubmit={() => sendCatalogLaunch(attempt)}
      onSaved={(receipt) => showOperation(receipt.id)} />
  </>)
}
