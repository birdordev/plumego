import { translate } from '../../../shared/i18n/runtime'
import { operationsCollection } from '../history/collection'
import { showOperationBacklog } from './open'

export function OperationBacklogButton() {
  function openBacklog() {
    const { scope, filters } = operationsCollection.snapshot()
    if (scope) showOperationBacklog(scope.base, filters)
  }

  return <button type="button" onClick={openBacklog}>{translate('ui.view_backlogs')}</button>
}
