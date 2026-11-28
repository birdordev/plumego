import { translate } from '../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import type { Project } from '../../session/store'
import { volumeCleanupsPath } from './api'
import type { Cleanup, RetainedVolume } from './schema'

const VolumeList = lazy(() => import('./VolumeList'))
const CleanupList = lazy(() => import('./CleanupList'))
const CleanupRequest = lazy(() => import('./CleanupRequest'))
const CleanupReceipt = lazy(() => import('./CleanupReceipt'))

type Context = { target: string; sitePath: string; role: Project['role']; back: () => void }
type JobKey = Pick<Cleanup, 'cleanup_id' | 'placement_id'>

export function openVMVolumes(context: Context) {
  openDetail(translate('ui.virtual_machine_retention_volume'), (_stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.reading_retention_book')}</p>}>
    <VolumeList target={context.target} signal={signal} back={context.back} refresh={() => openVMVolumes(context)}
      select={(volume) => openHistory(context, volume)} />
  </Suspense>)
}

export function openHostCleanups(context: Context & { backLabel?: string }) {
  openDetail(translate('ui.host_retention_volume_cleanup'), (_stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.reading_host_cleanup_tasks')}</p>}>
    <CleanupList target={context.target + '/volume-cleanups'} signal={signal} back={context.back} backLabel={context.backLabel ?? translate('ui.return_host')}
      refresh={() => openHostCleanups(context)} select={(item) => openReceipt(context, item, () => openHostCleanups(context))} />
  </Suspense>)
}

function openHistory(context: Context, volume: RetainedVolume) {
  const target = volumeCleanupsPath(context.sitePath, volume.placement_id)
  openDetail(translate('ui.keep_volume_cleaning_history'), (_stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.reading_clean_history')}</p>}>
    <CleanupList target={target} signal={signal} volume={volume} back={() => openVMVolumes(context)} backLabel={translate('ui.return_save_volume')}
      refresh={() => openHistory(context, volume)} select={(item) => openReceipt(context, item, () => openHistory(context, volume))}
      start={context.role === 'admin' && volume.requestable ? () => openRequest(context, volume, target) : undefined} />
  </Suspense>)
}

function openRequest(context: Context, volume: RetainedVolume, target: string) {
  openDetail(translate('ui.application_for_retention_volume_cleanup'), (stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.loading_application_form')}</p>}>
    <CleanupRequest target={target} sitePath={context.sitePath} volume={volume} stamp={stamp} signal={signal}
      back={() => openHistory(context, volume)} onSaved={(job) => openReceipt(context, job, () => openHistory(context, volume))} />
  </Suspense>)
}

function openReceipt(context: Context, job: JobKey, back: () => void) {
  const target = volumeCleanupsPath(context.sitePath, job.placement_id) + '/' + encodeURIComponent(job.cleanup_id)
  openDetail(translate('ui.retain_volume_clearback'), (stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.reading_cleanup_reply')}</p>}>
    <CleanupReceipt target={target} sitePath={context.sitePath} role={context.role} stamp={stamp} signal={signal}
      back={back} refresh={() => openReceipt(context, job, back)} />
  </Suspense>)
}
