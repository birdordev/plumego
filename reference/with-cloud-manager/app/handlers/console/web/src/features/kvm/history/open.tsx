import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'

const VMHistoryPanel = lazy(() => import('./VMHistoryPanel'))

export function openVMHistory(target: string, vm: string, back: () => void) {
  openDetail(translate('kvm.history.title'), (_stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.loading_21bd738e')}</p>}>
    <VMHistoryPanel target={target} vm={vm} signal={signal} back={back} />
  </Suspense>)
}
