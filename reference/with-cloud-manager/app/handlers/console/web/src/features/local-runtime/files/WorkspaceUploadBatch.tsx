import { useEffect, useRef, useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { persistUploadQueue, prepareUploadBatch, queueWorkspaceUploads, transferQueuedUpload, workspaceUploadBatchLimit, type QueuedUpload } from './workspace-upload-batch'
import { openUploadCheckpoint, type UploadCheckpoint } from './workspace-upload-checkpoint'

export function WorkspaceUploadBatch({ target, site, directory, saved, close }: {
  target: string; site: WorkspaceSource; directory: string; saved?: UploadCheckpoint[]; close: () => void
}) {
  const [queue, setQueue] = useState<QueuedUpload[]>([])
  const [current, setCurrent] = useState<number>()
  const [preparing, setPreparing] = useState(false)
  const [running, setRunning] = useState(false)
  const [problem, setProblem] = useState('')
  const active = useRef<AbortController>(undefined)
  useEffect(() => () => active.current?.abort(), [])

  function choose(files: FileList | null) {
    if (!files || active.current) return
    setProblem('')
    try {
      setQueue(queueWorkspaceUploads(files, saved))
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
        const pending = queue.map((entry, index) => ({ entry, index })).filter(({ entry }) => !entry.complete)
        setPreparing(true)
        const prepared = await prepareUploadBatch(target, site, directory, pending.map(({ entry }) => entry), store,
          job.signal, (position) => setCurrent(pending[position].index))
        const checkpoints = new Map(prepared.map(({ checkpoint }, i) => [pending[i].index, checkpoint]))
        setQueue((items) => items.map((item, i) => ({ ...item, checkpoint: checkpoints.get(i) ?? item.checkpoint })))
        await persistUploadQueue(target, prepared.map(({ upload }) => upload), store, job.signal)
        setPreparing(false)
        for (const [position, { upload }] of prepared.entries()) {
          const { index } = pending[position]
          job.signal.throwIfAborted()
          setCurrent(index)
          const update = (change: Partial<QueuedUpload>) =>
            setQueue((items) => items.map((item, position) => position === index ? { ...item, ...change } : item))
          update({ error: undefined })
          try {
            await transferQueuedUpload(upload, store, job.signal, update)
          } catch (failure) {
            job.signal.throwIfAborted()
            update({ error: requestErrorMessage(failure) })
            if (failure instanceof ConsoleRequestError && [401, 403, 409, 429].includes(failure.status)) {
              if (failure.status === 409 || failure.status === 429) {
                setProblem(translate('workspace_files.upload_batch_paused'))
              }
              break
            }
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
      setPreparing(false)
      setRunning(false)
    }
  }

  return <section>
    <h4>{translate('workspace_files.upload_batch_title')}</h4>
    {saved ? <>
      <p>{translate('workspace_files.upload_batch_reselect', saved.length)}</p>
      <ul>{saved.map(({ manifest }) => <li key={manifest.id}><bdi>{manifest.path}</bdi> · <code>{manifest.id}</code></li>)}</ul>
    </> : <p>{translate('workspace_files.upload_batch_note', workspaceUploadBatchLimit)}</p>}
    <label>{translate('workspace_files.upload_batch_choose')}
      <input type="file" multiple disabled={running || (!saved && queue.some((entry) => !!entry.checkpoint))} onChange={(event) => choose(event.currentTarget.files)} />
    </label>
    {problem ? <p role="alert">{problem}</p> : null}
    {queue.length ? <ul>
      {queue.map((entry, index) => <li key={entry.file.name}>
        <bdi>{entry.file.name}</bdi>
        {entry.file.size > 0 ? <progress max={entry.file.size} value={entry.offset}
          aria-label={translate('workspace_files.upload_batch_progress', entry.file.name)} /> : null}
        {entry.error ? <p role="alert">{entry.error}</p> : null}
        {current === index && !entry.error && !entry.complete ? <p role="status">{preparing ? translate('workspace_files.upload_batch_preparing') : translate('workspace_files.upload_batch_running')}</p> : null}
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
