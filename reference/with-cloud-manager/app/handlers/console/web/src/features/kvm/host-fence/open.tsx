import { translate } from '../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import type { Project } from '../../session/store'

const HostFencePanel = lazy(() => import('./HostFencePanel'))

export type FenceContext = {
  target: string; sitePath: string; role: Project['role']; backToHost: () => void
  onChanged: () => Promise<void>; openVM: (id: string, back: () => void) => void
}

export function openHostFence(context: FenceContext) {
  openDetail(translate('ui.host_fencing_and_rejoin'), (stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.loading_fencing_workspace')}</p>}>
    <HostFencePanel context={context} stamp={stamp} signal={signal} refresh={() => openHostFence(context)} />
  </Suspense>)
}
