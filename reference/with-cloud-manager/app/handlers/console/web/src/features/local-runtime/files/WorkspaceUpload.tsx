import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { discardWorkspaceUpload, prepareWorkspaceUpload, sendWorkspaceUpload,
  submitWorkspaceUpload, type UploadDraft } from './workspace-uploads'

export function WorkspaceUpload({ target, site, directory, close }: {
  target: string; site: WorkspaceSource; directory: string; close: () => void
}) {
  const [file, selectFile] = useState<File>()
  const [offset, setOffset] = useState(0)
  const [transferred, setTransferred] = useState(false)
  const [pending, setPending] = useState<'transfer' | 'submit' | 'discard'>()
  const [problem, setProblem] = useState('')
  const [receipt, setReceipt] = useState('')
  const draft = useRef<UploadDraft>(null)
  const active = useRef<AbortController>(null)
  useEffect(() => () => active.current?.abort(), [])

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
    const upload = draft.current ?? await prepareWorkspaceUpload(target, site, directory, file)
    draft.current = upload
    signal.throwIfAborted()
    await sendWorkspaceUpload(upload, setOffset, signal)
    setTransferred(true)
  }

  async function submit() {
    if (!draft.current) return
    setReceipt(await submitWorkspaceUpload(draft.current))
    draft.current = null
    selectFile(undefined)
  }

  async function dismiss() {
    if (draft.current && !receipt) await discardWorkspaceUpload(draft.current)
    close()
  }

  return <section>
    <h4>{translate('workspace_files.upload_title')}</h4>
    <p>{translate('workspace_files.upload_note')}</p>
    {!draft.current && !pending && !receipt ? <label>{translate('workspace_files.upload_choose')}
      <input type="file" onChange={(event) => selectFile(event.target.files?.[0])} />
    </label> : null}
    {file ? <p><bdi>{draft.current?.manifest.path ?? file.name}</bdi></p> : null}
    {file && file.size > 0 ? <progress max={file.size} value={offset} aria-label={translate('workspace_files.upload_progress')} /> : null}
    {problem ? <p role="alert">{problem}</p> : null}
    {receipt ? <p role="status">{translate('workspace_files.upload_submitted', receipt)}</p> : null}
    <div className="row-actions">
      {pending === 'transfer' ? <button type="button" onClick={() => active.current?.abort()}>
        {translate('workspace_files.upload_pause')}
      </button> : null}
      {file && !pending && !transferred ? <button type="button" onClick={() => void run('transfer', transfer)}>
        {draft.current ? translate('workspace_files.upload_resume') : translate('workspace_files.upload_start')}
      </button> : null}
      {transferred && !receipt ? <button type="button" disabled={!!pending} onClick={() => void run('submit', submit)}>
        {translate('workspace_files.edit_submit')}
      </button> : null}
      <button type="button" disabled={!!pending} onClick={() => void run('discard', dismiss)}>
        {translate('workspace_files.upload_close')}
      </button>
    </div>
  </section>
}
