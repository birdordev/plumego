import { translate } from '../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import { projectURL } from '../../session/project'

const OperationPanel = lazy(() => import('./OperationPanel'))

export function showOperation(id: string, onReload?: () => void) {
  const base = projectURL()
  const operation = encodeURIComponent(id)
  const target = base + '/operations/' + operation
  openDetail(translate('ui.operation_details'), (stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('ui.loading_21bd738e')}</p>}>
      <OperationPanel project={base} target={target} ticketTarget={base + '/governance/change-tickets/' + operation}
        stamp={stamp} signal={signal} reload={() => {
          onReload?.()
          showOperation(id, onReload)
        }} />
    </Suspense>
  ))
}
