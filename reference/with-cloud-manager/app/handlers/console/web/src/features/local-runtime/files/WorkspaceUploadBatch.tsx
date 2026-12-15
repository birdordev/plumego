import { useEffect, useRef, useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { queueWorkspaceUploads, transferQueuedUpload, workspaceUploadBatchLimit, type QueuedUpload } from './workspace-upload-batch'
import { openUploadCheckpoint } from './workspace-upload-checkpoint'

export function WorkspaceUploadBatch({ target, site, directory, close }: {
  target: string; site: WorkspaceSource; directory: string; close: () => void
}) {
  const [queue, setQueue] = useState<QueuedUpload[]>([])
  const [current, setCurrent] = useState<number>()
  const [running, setRunning] = useState(false)
  const [problem, setProblem] = useState('')
  const active = useRef<AbortController>(undefined)
  useEffect(() => () => active.current?.abort(), [])

  function choose(files: FileList | null) {
    if (!files || active.current) return
    setProblem('')
    try {
      setQueue(queueWorkspaceUploads(files))
    } catch (error) {
      setQueue([])
      setProblem(requestErrorMessage(error))
    }
  }

  async function start() {
    if (active.current) return
    const job = new AbortController()
    active.current = job
    setRunning(true)
    setProblem('')
    try {
      const store = await openUploadCheckpoint(target, site, job.signal)
      if (!store) throw new Error(translate('workspace_files.upload_batch_storage'))
      try {
        for (const [index, entry] of queue.entries()) {
          job.signal.throwIfAborted()
          if (entry.complete) continue
          setCurrent(index)
          const update = (change: Partial<QueuedUpload>) =>
            setQueue((items) => items.map((item, position) => position === index ? { ...item, ...change } : item))
          update({ error: undefined })
          try {
            await transferQueuedUpload(target, site, directory, entry, store, job.signal, update)
          } catch (failure) {
            job.signal.throwIfAborted()
            update({ error: requestErrorMessage(failure) })
            if (failure instanceof ConsoleRequestError && failure.status === 429) break
          }
        }
      } finally {
        store.close()
      }
    } catch (failure) {
      if (!job.signal.aborted) setProblem(requestErrorMessage(failure))
    } finally {
      active.current = undefined
      setCurrent(undefined)
      setRunning(false)
    }
  }

  return <section>
    <h4>{translate('workspace_files.upload_batch_title')}</h4>
    <p>{translate('workspace_files.upload_batch_note', workspaceUploadBatchLimit)}</p>
    <label>{translate('workspace_files.upload_batch_choose')}
      <input type="file" multiple disabled={running} onChange={(event) => choose(event.currentTarget.files)} />
    </label>
    {problem ? <p role="alert">{problem}</p> : null}
    {queue.length ? <ul>
      {queue.map((entry, index) => <li key={entry.file.name}>
        <bdi>{entry.file.name}</bdi>
        {entry.file.size > 0 ? <progress max={entry.file.size} value={entry.offset}
          aria-label={translate('workspace_files.upload_batch_progress', entry.file.name)} /> : null}
        {entry.error ? <p role="alert">{entry.error}</p> : null}
        {current === index && !entry.error && !entry.complete ? <p role="status">{translate('workspace_files.upload_batch_running')}</p> : null}
        {entry.complete ? <p>{translate('workspace_files.upload_batch_ready')}</p> : null}
      </li>)}
    </ul> : null}
    <div className="row-actions">
      {running ? <button type="button" onClick={() => active.current?.abort()}>{translate('workspace_files.upload_pause')}</button> :
        <button type="button" disabled={!queue.some((entry) => !entry.complete)} onClick={() => void start()}>
          {translate('workspace_files.upload_start')}
        </button>}
      <button type="button" onClick={close}>{translate('workspace_files.upload_close')}</button>
    </div>
  </section>
}
