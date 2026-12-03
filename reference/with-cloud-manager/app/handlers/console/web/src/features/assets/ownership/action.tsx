import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'
import { sessionSnapshot } from '../../session/store'
import { projectPath } from '../../session/project'
import type { ListAssetActions } from '../row-action'

const OwnershipPanel = lazy(() => import('./OwnershipPanel'))
const handledSeparately = new Set(['bare-metal', 'security-group-rule', 'snapshot'])

export const ownershipActions: ListAssetActions = (asset) => {
  const session = sessionSnapshot()
  if (!session || session.project.role !== 'admin' || session.project.id !== asset.project ||
    handledSeparately.has(asset.kind) || asset.ownership_revision < 1) return []
  const pending = asset.ownership_source === 'pending'
  const projects = session.profile.projects.filter((project) => project.role === 'admin' && (pending || project.id !== asset.project))
  if (projects.length === 0) return []
  const title = pending ? translate('ui.asset_ownership_resolve') : translate('ui.asset_ownership_transfer')
  return [{ label: title, run: () => openDetail(title, (stamp, signal) =>
    <Suspense fallback={<p role="status">{translate('ui.loading_page')}</p>}>
      <OwnershipPanel asset={asset} base={projectPath(session)} projects={projects.map(({ id }) => id)} stamp={stamp} signal={signal} />
    </Suspense>) }]
}
