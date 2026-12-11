import { useEffect, useRef, useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { readUploadCheckpoint, workspaceUploadStorageKey, writeUploadCheckpoint, type UploadCheckpoint } from './workspace-upload-checkpoint'
import { discardWorkspaceUpload, getWorkspaceUpload, prepareWorkspaceUpload, sendWorkspaceUpload,
  submitWorkspaceUpload, type UploadDraft } from './workspace-uploads'

export function WorkspaceUpload({ target, site, directory, close }: {
  target: string; site: WorkspaceSource; directory: string; close: () => void
}) {
  const [file, selectFile] = useState<File>()
  const [offset, setOffset] = useState(0)
  const [transferred, setTransferred] = useState(false)
  const [loading, setLoading] = useState(true)
  const [checkpoint, setCheckpoint] = useState<UploadCheckpoint>()
  const [pending, setPending] = useState<'transfer' | 'submit' | 'discard'>()
  const [problem, setProblem] = useState('')
  const [receipt, setReceipt] = useState('')
  const draft = useRef<UploadDraft>(null)
  const active = useRef<AbortController>(null)
  const storage = useRef<string>(undefined)
  useEffect(() => {
    const job = new AbortController()
    async function restore() {
      const key = await workspaceUploadStorageKey(target, site)
      job.signal.throwIfAborted()
      storage.current = key
      const saved = readUploadCheckpoint(key)
      if (!saved) return
      setCheckpoint(saved)
      try {
        const state = await getWorkspaceUpload(target, saved.manifest, job.signal)
        job.signal.throwIfAborted()
        setOffset(state.next_offset)
        setTransferred(state.next_offset === saved.manifest.size)
        if (state.submitted) {
          setReceipt(state.id)
          setCheckpoint(undefined)
          writeUploadCheckpoint(key)
        }
      } catch (error) {
        if (!(error instanceof ConsoleRequestError && error.status === 404)) throw error
      }
    }
    void restore().catch((error: unknown) => {
      if (!job.signal.aborted) setProblem(requestErrorMessage(error))
    }).finally(() => {
      if (!job.signal.aborted) setLoading(false)
    })
    return () => { job.abort(); active.current?.abort() }
  }, [target, site])

  async function run(action: NonNullable<typeof pending>, task: (signal: AbortSignal) => Promise<void>) {
    if (active.current) return
    const job = new AbortController()
    active.current = job
    setPending(action)
    setProblem('')
    try {
      await task(job.signal)
    } catch (reason) {
      if (!job.signal.aborted) setProblem(requestErrorMessage(reason))
    } finally {
      active.current = null
      setPending(undefined)
    }
  }

  async function transfer(signal: AbortSignal) {
    if (!file) return
    const previous = checkpoint?.manifest
    const folder = previous ? previous.path.split('/').slice(0, -1).join('/') || '.' : directory
    const upload = draft.current ?? await prepareWorkspaceUpload(target, site, folder, file, previous)
    signal.throwIfAborted()
    draft.current = upload
    const next = checkpoint ?? { manifest: upload.manifest, expiresAt: Date.now() + 60 * 60 * 1000 }
    setCheckpoint(next)
    writeUploadCheckpoint(storage.current, next)
    await sendWorkspaceUpload(upload, (offset, expiresAt) => {
      setOffset(offset)
      writeUploadCheckpoint(storage.current, { manifest: upload.manifest, expiresAt })
    }, signal)
    setTransferred(true)
  }

  async function submit() {
    if (!checkpoint) return
    setReceipt(await submitWorkspaceUpload(target, checkpoint.manifest.id))
    writeUploadCheckpoint(storage.current)
    setCheckpoint(undefined)
    draft.current = null
    selectFile(undefined)
  }

  async function discard() {
    if (!checkpoint) return
    await discardWorkspaceUpload(target, checkpoint.manifest.id)
    writeUploadCheckpoint(storage.current)
    draft.current = null
    setCheckpoint(undefined)
    selectFile(undefined)
    setOffset(0)
    setTransferred(false)
  }

  return <section>
    <h4>{translate('workspace_files.upload_title')}</h4>
    <p>{translate('workspace_files.upload_note')}</p>
    {loading ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {!loading && !draft.current && !transferred && !pending && !receipt ? <label>
      {checkpoint ? translate('workspace_files.upload_choose_resume') : translate('workspace_files.upload_choose')}
      <input type="file" onChange={(event) => selectFile(event.target.files?.[0])} />
    </label> : null}
    {checkpoint || file ? <p><bdi>{checkpoint?.manifest.path ?? file?.name}</bdi></p> : null}
    {(checkpoint?.manifest.size ?? file?.size ?? 0) > 0 ? <progress max={checkpoint?.manifest.size ?? file?.size}
      value={offset} aria-label={translate('workspace_files.upload_progress')} /> : null}
    {problem ? <p role="alert">{problem}</p> : null}
    {receipt ? <p role="status">{translate('workspace_files.upload_submitted', receipt)}</p> : null}
    <div className="row-actions">
      {pending === 'transfer' ? <button type="button" onClick={() => active.current?.abort()}>
        {translate('workspace_files.upload_pause')}
      </button> : null}
      {file && !loading && !pending && !transferred ? <button type="button" onClick={() => void run('transfer', transfer)}>
        {checkpoint ? translate('workspace_files.upload_resume') : translate('workspace_files.upload_start')}
      </button> : null}
      {transferred && checkpoint && !receipt ? <button type="button" disabled={!!pending} onClick={() => void run('submit', submit)}>
        {translate('workspace_files.edit_submit')}
      </button> : null}
      {checkpoint && !receipt ? <button type="button" disabled={!!pending || loading} onClick={() => void run('discard', discard)}>
        {translate('workspace_files.upload_discard')}
      </button> : null}
      <button type="button" disabled={pending === 'submit' || pending === 'discard'} onClick={close}>
        {translate('workspace_files.upload_close')}
      </button>
    </div>
  </section>
}
