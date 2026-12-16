import { useCallback, useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { listDownloadCheckpoints, openDownloadCheckpoint } from './workspace-download-checkpoint'
import { WorkspaceDownloadBatch } from './WorkspaceDownloadBatch'
import { listDownloadManifests, withDownloadManifest, type DownloadManifest } from './workspace-download-manifests'
import { allowsWorkspaceRead } from './workspace-read-paths'

const bytes = new Intl.NumberFormat(consoleLocale, { style: 'unit', unit: 'byte', unitDisplay: 'narrow' })

export function WorkspaceDownloadQueue({ target, site, activePath, resume }: {
  target: string
  site: WorkspaceSource
  activePath?: string
  resume: (entry: { path: string; size: number }) => void
}) {
  const { name, generation } = site
  const read = useCallback((url: string, signal: AbortSignal) =>
    listDownloadCheckpoints(url, { name, generation }, signal), [name, generation])
  const readBatches = useCallback((url: string, signal: AbortSignal) =>
    listDownloadManifests(url, site, signal), [site])
  const [batch, selectBatch] = useState<DownloadManifest>()
  const [revision, refresh] = useState(0)
  const [discarding, setDiscarding] = useState('')
  const [error, setError] = useState('')
  const discardTask = useRef<AbortController>(undefined)
  const state = useMonitorRead(target, read, 5_000, revision)
  const manifests = useMonitorRead(target, readBatches, 5_000, revision)
  const entries = state?.data?.filter(({ path }) => allowsWorkspaceRead(site, path))
  useEffect(() => () => discardTask.current?.abort(), [])

  async function discard(entry: string | DownloadManifest) {
    if (discardTask.current) return
    const task = new AbortController()
    discardTask.current = task
    setDiscarding(typeof entry === 'string' ? entry : entry.id)
    setError('')
    try {
      if (typeof entry !== 'string') {
        await withDownloadManifest(target, site, entry.items, task.signal, { id: entry.id, discard: true })
        refresh((value) => value + 1)
        return
      }
      const store = await openDownloadCheckpoint(target, { name, generation }, entry, task.signal)
      if (!store) throw new Error(translate('workspace_files.download_checkpoint_warning'))
      try {
        await store.exclusive(task.signal, store.clear)
      } finally {
        store.close()
      }
      refresh((value) => value + 1)
    } catch (failure) {
      if (!task.signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      discardTask.current = undefined
      if (!task.signal.aborted) setDiscarding('')
    }
  }

  return <section>
    {!state ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {state?.failed ? <p role="alert">{requestErrorMessage(state.error)}</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    {manifests?.failed && <p role="alert">{requestErrorMessage(manifests.error)}</p>}
    {manifests?.data?.damaged && <p role="alert">{translate('workspace_files.zip_damaged')}</p>}
    {batch ? <WorkspaceDownloadBatch key={batch.id} target={target} site={site} items={batch.items} manifestID={batch.id}
      close={() => { selectBatch(undefined); refresh((value) => value + 1) }} /> :
      manifests?.data?.entries.map((entry) => <section key={entry.id}>
        <details>
          <summary>{translate('workspace_files.zip_manifest', entry.items.length, new Date(entry.expiresAt).toLocaleTimeString(consoleLocale))}
            {' '}<bdi>{entry.items[0].path}</bdi>
          </summary>
          <ul>{entry.items.map((item) => <li key={item.path}><bdi>{item.path}</bdi> {bytes.format(item.size)}</li>)}</ul>
        </details>
        <div className="row-actions">
          <button type="button" disabled={!!activePath || !!discarding} onClick={() => selectBatch(entry)}>
            {translate('workspace_files.zip_resume')}
          </button>
          <button type="button" disabled={!!discarding} onClick={() => void discard(entry)}>
            {translate('workspace_files.zip_discard')}
          </button>
        </div>
      </section>)}
    {!batch && entries?.length === 0 && manifests?.data?.entries.length === 0 ? <p>{translate('workspace_files.download_queue_empty')}</p> : null}
    {!batch && entries?.length ? <ul aria-label={translate('workspace_files.download_queue')}>
      {entries.map((entry) => <li key={entry.path}>
        <div><bdi>{entry.path}</bdi></div>
        {entry.size > 0 ? <progress max={entry.size} value={entry.offset} aria-label={entry.path} /> : null}
        <div>{translate('workspace_files.download_expires', new Date(entry.expiresAt).toLocaleString(consoleLocale))}</div>
        <div>{translate('workspace_files.download_queue_progress', bytes.format(entry.offset), bytes.format(entry.size))}</div>
        <div className="row-actions">
          <button type="button" disabled={!!activePath || !!discarding} onClick={() => resume(entry)}>
            {translate('workspace_files.download_resume')}
          </button>
          <button type="button" disabled={activePath === entry.path || !!discarding} onClick={() => void discard(entry.path)}>
            {translate('workspace_files.download_queue_clear')}
          </button>
        </div>
      </li>)}
    </ul> : null}
  </section>
}
