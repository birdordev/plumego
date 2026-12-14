import { useCallback, useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { listDownloadCheckpoints, openDownloadCheckpoint } from './workspace-download-checkpoint'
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
  const [revision, refresh] = useState(0)
  const [discarding, setDiscarding] = useState('')
  const [error, setError] = useState('')
  const discardTask = useRef<AbortController>(undefined)
  const state = useMonitorRead(target, read, 5_000, revision)
  const entries = state?.data?.filter(({ path }) => allowsWorkspaceRead(site, path))
  useEffect(() => () => discardTask.current?.abort(), [])

  async function discard(path: string) {
    if (discardTask.current) return
    const task = new AbortController()
    discardTask.current = task
    setDiscarding(path)
    setError('')
    try {
      const store = await openDownloadCheckpoint(target, { name, generation }, path, task.signal)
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
    {entries?.length === 0 ? <p>{translate('workspace_files.download_queue_empty')}</p> : null}
    {entries?.length ? <ul aria-label={translate('workspace_files.download_queue')}>
      {entries.map((entry) => <li key={entry.path}>
        <div>{entry.path}</div>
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
