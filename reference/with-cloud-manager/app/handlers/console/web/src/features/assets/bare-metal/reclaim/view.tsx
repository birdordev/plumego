import { translate } from '../../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { openDetail } from '../../../../shared/detail/store'
import { projectPath } from '../../../session/project'
import { sessionSnapshot } from '../../../session/store'
import type { Asset } from '../../types'

const ReclaimPanel = lazy(() => import('./ReclaimPanel'))

export function showBareMetalReclaim(asset: Asset) {
  const session = sessionSnapshot()
  if (!session) return
  const project = projectPath(session)
  openDetail(translate('ui.naked_metal_recovery_and_attribution'), (stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('ui.loading_recycling_records')}</p>}>
      <ReclaimPanel key={stamp} asset={asset} project={project} session={session} stamp={stamp} signal={signal}
        reload={() => showBareMetalReclaim(asset)} />
    </Suspense>
  ))
}
