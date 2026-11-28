import { translate } from '../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import type { Project } from '../../session/store'
import type { VMDetail } from '../schema'

const MigrationHistory = lazy(() => import('./MigrationHistory'))
const MigrationRequest = lazy(() => import('./MigrationRequest'))
const MigrationReceipt = lazy(() => import('./MigrationReceipt'))

export type MigrationContext = {
  target: string; sitePath: string; vm: VMDetail; role: Project['role']; backToVM: () => void
}

export function openLiveMigrations(context: MigrationContext) {
  openDetail(translate('ui.kvm_real_time_migration'), (_stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.loading_migration_records')}</p>}>
    <MigrationHistory context={context} signal={signal} refresh={() => openLiveMigrations(context)}
      start={() => openMigrationRequest(context)} select={(id) => openMigrationReceipt(context, id, () => openLiveMigrations(context))} />
  </Suspense>)
}

function openMigrationRequest(context: MigrationContext) {
  openDetail(translate('ui.request_for_real_time_migration'), (stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.loading_candidate_host')}</p>}>
    <MigrationRequest target={context.target} vm={context.vm} stamp={stamp} signal={signal}
      back={() => openLiveMigrations(context)} refresh={() => openMigrationRequest(context)}
      onSaved={(id) => openMigrationReceipt(context, id, () => openLiveMigrations(context))} />
  </Suspense>)
}

export function openMigrationReceipt(context: Pick<MigrationContext, 'target' | 'sitePath' | 'role'> & { backLabel?: string }, id: string, back: () => void) {
  const target = context.target + '/live-migrations/' + encodeURIComponent(id)
  openDetail(translate('ui.kvm_real_time_migration_reply'), (stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.loading_migration_notification')}</p>}>
    <MigrationReceipt target={target} sitePath={context.sitePath} role={context.role} stamp={stamp} signal={signal}
      back={back} backLabel={context.backLabel} refresh={() => openMigrationReceipt(context, id, back)} />
  </Suspense>)
}
