import { useEffect, useEffectEvent, useRef, useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { allowsWorkspacePath } from './workspace-write-actions'
import { newUploadCheckpoint, openUploadCheckpoint, retainUploadReceipt,
  type UploadCheckpoint, type UploadCheckpointStore } from './workspace-upload-checkpoint'
import { discardWorkspaceUpload, getWorkspaceUpload, prepareWorkspaceUpload, sendWorkspaceUpload,
  submitWorkspaceUpload, type UploadDraft } from './workspace-uploads'

export function WorkspaceUpload({ target, site, directory, close, directoryBound = false, submitted, selectedDraftID }: {
  target: string; site: WorkspaceSource; directory: string; close: () => void
  directoryBound?: boolean; submitted?: (id: string) => void
  selectedDraftID?: string | null
}) {
  const [file, selectFile] = useState<File>()
  const [offset, setOffset] = useState(0)
  const [hashOffset, setHashOffset] = useState<number>()
  const [transferred, setTransferred] = useState(false)
  const [loading, setLoading] = useState(true)
  const [checkpoint, setCheckpoint] = useState<UploadCheckpoint>()
  const [pending, setPending] = useState<'transfer' | 'submit' | 'discard'>()
  const [problem, setProblem] = useState('')
  const [receipt, setReceipt] = useState('')
  const [cacheWarning, setCacheWarning] = useState(false)
  const draft = useRef<UploadDraft>(null)
  const active = useRef<AbortController>(null)
  const cache = useRef<UploadCheckpointStore>(undefined)
  const { name, generation, write_public_key } = site
  const directoryScope = directoryBound ? directory : undefined
  const selectedPath = checkpoint?.manifest.path ?? (file ? (directory === '.' ? file.name : directory + '/' + file.name) : undefined)
  const denied = selectedPath !== undefined && !allowsWorkspacePath(site, 'upload', selectedPath)
  const missing = typeof selectedDraftID === 'string' && !checkpoint
  const showRecoveredReceipt = useEffectEvent((id: string) => showReceipt(id))
  useEffect(() => {
    const job = new AbortController()
    draft.current = null
    setCheckpoint(undefined)
    setOffset(0)
    setTransferred(false)
    setReceipt('')
    setLoading(true)
    setCacheWarning(false)
    async function restore() {
      const store = await openUploadCheckpoint(target, { name, generation, write_public_key }, job.signal, directoryScope).catch(() => undefined)
      if (job.signal.aborted) {
        store?.close()
        return
      }
      if (!store) {
        setCacheWarning(true)
        return
      }
      cache.current = store
      if (selectedDraftID === null) return
      const saved = await store.load(selectedDraftID).catch(() => {
        if (!job.signal.aborted) disableCaching()
        return undefined
      })
      job.signal.throwIfAborted()
      if (!saved) return
      setCheckpoint(saved)
      const clearSaved = async () => {
        await store.exclusive(job.signal, async () => {
          await clearCheckpoint(saved.manifest.id)
        })
        job.signal.throwIfAborted()
        setCheckpoint(undefined)
      }
      try {
        const state = await getWorkspaceUpload(target, saved.manifest, job.signal)
        job.signal.throwIfAborted()
        setOffset(state.next_offset)
        setTransferred(!state.queued && state.next_offset === saved.manifest.size)
        if (state.submitted) {
          await clearSaved()
          showRecoveredReceipt(state.id)
        }
      } catch (error) {
        if (!(error instanceof ConsoleRequestError && error.status === 404)) throw error
        if (saved.expiresAt <= Date.now()) await clearSaved()
      }
    }
    void restore().catch((error: unknown) => {
      if (!job.signal.aborted) setProblem(requestErrorMessage(error))
    }).finally(() => {
      if (!job.signal.aborted) setLoading(false)
    })
    return () => { job.abort(); active.current?.abort(); stopCaching() }
  }, [target, name, generation, write_public_key, directoryScope, selectedDraftID])

  function stopCaching() {
    cache.current?.close()
    cache.current = undefined
  }

  function disableCaching() {
    stopCaching()
    setCacheWarning(true)
  }

  async function persist(value: UploadCheckpoint) {
    if (cache.current && !await cache.current.write(value).catch(() => false)) disableCaching()
  }

  async function clearCheckpoint(id: string) {
    const store = cache.current
    if (!store) return false
    try {
      await store.remove(id)
      return true
    } catch {
      disableCaching()
      return false
    }
  }

  async function run(action: NonNullable<typeof pending>, task: (current: UploadCheckpoint | undefined, signal: AbortSignal) => Promise<void>) {
    if (active.current) return
    const job = new AbortController()
    active.current = job
    setPending(action)
    setProblem('')
    try {
      const store = cache.current
      const execute = async () => {
        let current = checkpoint
        if (store) {
          try {
            const id = checkpoint?.manifest.id ?? selectedDraftID
            current = id === null ? undefined : await store.load(id)
          } catch {
            disableCaching()
          }
          job.signal.throwIfAborted()
          if (checkpoint?.manifest.id !== current?.manifest.id) {
            draft.current = null
            setCheckpoint(current)
            setTransferred(false)
            setOffset(0)
            if (action !== 'transfer' || checkpoint && !current) {
              throw new Error(translate('workspace_files.upload_draft_changed'))
            }
          }
        }
        await task(current, job.signal)
      }
      if (store) await store.exclusive(job.signal, execute)
      else await execute()
    } catch (reason) {
      if (!job.signal.aborted) setProblem(requestErrorMessage(reason))
    } finally {
      setHashOffset(undefined)
      active.current = null
      setPending(undefined)
    }
  }

  async function transfer(current: UploadCheckpoint | undefined, signal: AbortSignal) {
    if (!file) return
    const previous = current?.manifest
    const folder = previous ? previous.path.split('/').slice(0, -1).join('/') || '.' : directory
    const destination = folder === '.' ? file.name : folder + '/' + file.name
    if (!allowsWorkspacePath(site, 'upload', destination)) throw new Error(translate('workspace_files.path_denied'))
    if (!draft.current) setHashOffset(0)
    const upload = draft.current ?? await prepareWorkspaceUpload(target, site, folder, file, signal, previous, setHashOffset)
    signal.throwIfAborted()
    setHashOffset(undefined)
    draft.current = upload
    let next = current ?? newUploadCheckpoint(upload.manifest)
    setCheckpoint(next)
    if (!current) await persist(next)
    await sendWorkspaceUpload(upload, async (offset, expiresAt) => {
      setOffset(offset)
      if (next.expiresAt !== expiresAt) {
        next = { ...next, expiresAt }
        setCheckpoint(next)
        await persist(next)
      }
    }, signal)
    setTransferred(true)
  }

  async function submit(current: UploadCheckpoint | undefined, signal: AbortSignal) {
    if (!current) return
    if (!allowsWorkspacePath(site, 'upload', current.manifest.path)) throw new Error(translate('workspace_files.path_denied'))
    const retained = retainUploadReceipt(current)
    setCheckpoint(retained)
    await persist(retained)
    signal.throwIfAborted()
    const id = await submitWorkspaceUpload(target, current.manifest.id, signal)
    await completeSubmission(id, signal)
  }

  async function completeSubmission(id: string, signal: AbortSignal) {
    signal.throwIfAborted()
    await clearCheckpoint(id)
    signal.throwIfAborted()
    showReceipt(id)
  }

  function showReceipt(id: string) {
    setReceipt(id)
    setCheckpoint(undefined)
    draft.current = null
    selectFile(undefined)
    submitted?.(id)
  }

  async function discard(current: UploadCheckpoint | undefined, signal: AbortSignal) {
    if (!current) return
    const observed = await getWorkspaceUpload(target, current.manifest, signal).catch((error: unknown) => {
      signal.throwIfAborted()
      if (error instanceof ConsoleRequestError && error.status === 404 && !current.recoverUntil) return undefined
      throw error
    })
    if (observed?.submitted) return completeSubmission(observed.id, signal)
    if (observed && observed.next_offset !== offset) throw new Error(translate('workspace_files.upload_draft_changed'))
    try {
      await discardWorkspaceUpload(target, current.manifest.id, signal, observed)
    } catch (error) {
      if (!(error instanceof ConsoleRequestError && error.status === 409)) throw error
      const state = await getWorkspaceUpload(target, current.manifest, signal)
      if (!state.submitted) throw error
      await completeSubmission(state.id, signal)
      return
    }
    const cleared = await clearCheckpoint(current.manifest.id)
    draft.current = null
    setCheckpoint(undefined)
    selectFile(undefined)
    setOffset(0)
    setTransferred(false)
    if (selectedDraftID && cleared) close()
  }

  return <section>
    <h4>{translate('workspace_files.upload_title')}</h4>
    <p>{translate('workspace_files.upload_note')}</p>
    {loading ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {!loading && !missing && !draft.current && !transferred && !pending && !receipt ? <label>
      {checkpoint ? translate('workspace_files.upload_choose_resume') : translate('workspace_files.upload_choose')}
      <input type="file" onChange={(event) => selectFile(event.target.files?.[0])} />
    </label> : null}
    {checkpoint || file ? <p><bdi>{checkpoint?.manifest.path ?? file?.name}</bdi></p> : null}
    {(checkpoint?.manifest.size ?? file?.size ?? 0) > 0 ? <progress max={checkpoint?.manifest.size ?? file?.size}
      value={hashOffset ?? offset} aria-label={hashOffset === undefined ? translate('workspace_files.upload_progress') :
        translate('workspace_files.upload_hash_progress')} /> : null}
    {cacheWarning ? <p role="status">{translate('workspace_files.upload_checkpoint_warning')}</p> : null}
    {denied ? <p role="status">{translate('workspace_files.path_denied')}</p> : null}
    {problem ? <p role="alert">{problem}</p> : null}
    {!loading && missing && !receipt && !problem ? <p role="status">{translate('workspace_files.upload_draft_changed')}</p> : null}
    {receipt ? <p role="status">{translate('workspace_files.upload_submitted', receipt)}</p> : null}
    <div className="row-actions">
      {pending === 'transfer' ? <button type="button" onClick={() => active.current?.abort()}>
        {translate('workspace_files.upload_pause')}
      </button> : null}
      {file && !loading && !missing && !pending && !transferred ? <button type="button" disabled={denied} onClick={() => void run('transfer', transfer)}>
        {checkpoint ? translate('workspace_files.upload_resume') : translate('workspace_files.upload_start')}
      </button> : null}
      {transferred && checkpoint && !receipt ? <button type="button" disabled={!!pending || denied} onClick={() => void run('submit', submit)}>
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
