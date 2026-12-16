import { useCallback, useEffect, useRef, useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { WorkspaceUpload } from './WorkspaceUpload'
import { canResumeBatch, workspaceUploadBatchLimit } from './workspace-upload-batch'
import { WorkspaceUploadBatch } from './WorkspaceUploadBatch'
import { requestWorkspaceUploadApproval } from './workspace-upload-approval'
import { openUploadCheckpoint, type UploadCheckpoint } from './workspace-upload-checkpoint'
import { allowsWorkspacePath } from './workspace-write-actions'

type QueueProps = { target: string; site: WorkspaceSource; directory: string; close: () => void }
type UploadPanel = { kind: 'single' } | { kind: 'batch'; saved?: UploadCheckpoint[] } | { kind: 'resume'; id: string }
type Receipt = { id: string; path: string; checkpointRetained: boolean }
const bytes = new Intl.NumberFormat(consoleLocale, { style: 'unit', unit: 'byte', unitDisplay: 'narrow' })

export function WorkspaceUploadQueue({ target, site, directory, close }: QueueProps) {
  const [panel, select] = useState<UploadPanel>()
  if (panel?.kind === 'batch') {
    return <WorkspaceUploadBatch saved={panel.saved} target={target} site={site} directory={directory} close={() => select(undefined)} />
  }
  if (panel) {
    const id = panel.kind === 'resume' ? panel.id : null
    return <WorkspaceUpload key={id ?? 'new'} target={target} site={site} directory={directory}
      selectedDraftID={id} close={() => select(undefined)} />
  }
  return <SavedUploads target={target} site={site} close={close} select={select} />
}

function SavedUploads({ target, site, close, select }: Pick<QueueProps, 'target' | 'site' | 'close'> & {
  select: (panel: UploadPanel) => void
}) {
  const { name, generation, write_public_key } = site
  const [selected, setSelected] = useState<string[]>([])
  const [receipts, setReceipts] = useState<Receipt[]>([])
  const [failures, setFailures] = useState<Record<string, string>>({})
  const [problem, setProblem] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const active = useRef<AbortController>(undefined)
  useEffect(() => () => active.current?.abort(), [])
  const read = useCallback(async (url: string, signal: AbortSignal) => {
    const store = await openUploadCheckpoint(url, { name, generation, write_public_key }, signal)
    if (!store) throw new Error('Upload checkpoint storage unavailable')
    try {
      return await store.list()
    } finally {
      store.close()
    }
  }, [name, generation, write_public_key])
  const state = useResourceRead(target, read)
  const drafts = state.state === 'ready'
    ? state.data.filter(({ manifest }) => allowsWorkspacePath(site, 'upload', manifest.path) &&
      !receipts.some(({ id }) => id === manifest.id))
    : []
  const checked = drafts.filter(({ manifest }) => selected.includes(manifest.id))

  async function submit(entries: UploadCheckpoint[]) {
    if (active.current || entries.length === 0) return
    const job = new AbortController()
    active.current = job
    setSubmitting(true)
    setProblem('')
    setFailures({})
    try {
      const store = await openUploadCheckpoint(target, site, job.signal)
      if (!store) throw new Error(translate('workspace_files.upload_approval_storage'))
      try {
        for (const { manifest: { id, path } } of entries) {
          job.signal.throwIfAborted()
          try {
            const receipt = await requestWorkspaceUploadApproval(target, site, id, store, job.signal)
            setReceipts((known) => [...known, { ...receipt, path }])
            setSelected((ids) => ids.filter((selectedID) => selectedID !== id))
          } catch (failure) {
            job.signal.throwIfAborted()
            setFailures((errors) => ({ ...errors, [id]: requestErrorMessage(failure) }))
            if (failure instanceof ConsoleRequestError && failure.status === 401) break
          }
        }
      } finally {
        store.close()
      }
    } catch (failure) {
      if (!job.signal.aborted) setProblem(requestErrorMessage(failure))
    } finally {
      active.current = undefined
      setSubmitting(false)
    }
  }

  return <section>
    <h4>{translate('workspace_files.upload_queue')}</h4>
    {state.state === 'loading' ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {state.state === 'error' ? <p role="alert">{translate('workspace_files.upload_checkpoint_warning')}</p> : null}
    {state.state === 'ready' && drafts.length === 0 ? <p>{translate('workspace_files.upload_queue_empty')}</p> : null}
    {drafts.length ? <ul aria-label={translate('workspace_files.upload_queue')}>
      {drafts.map(({ manifest }) => <li key={manifest.id}>
        <input type="checkbox" aria-label={translate('workspace_files.recycle_select', manifest.path)}
          disabled={submitting} checked={selected.includes(manifest.id)} onChange={({ currentTarget: { checked } }) =>
            setSelected((ids) => checked ? [...ids, manifest.id] : ids.filter((id) => id !== manifest.id))} />
        <button type="button" disabled={submitting} onClick={() => select({ kind: 'resume', id: manifest.id })}><bdi>{manifest.path}</bdi></button>
        {' '}{bytes.format(manifest.size)} · <code>{manifest.id}</code>
        {failures[manifest.id] ? <p role="alert">{failures[manifest.id]}</p> : null}
      </li>)}
    </ul> : null}
    {problem ? <p role="alert">{problem}</p> : null}
    {receipts.length ? <ul aria-label={translate('workspace_files.upload_approval_receipts')}>
      {receipts.map(({ id, path, checkpointRetained }) => <li key={id}>
        <bdi>{path}</bdi> {translate('workspace_files.upload_submitted', id)}
        {checkpointRetained ? <p role="status">{translate('workspace_files.upload_approval_cache_cleanup')}</p> : null}
      </li>)}
    </ul> : null}
    <div className="row-actions">
      {drafts.length ? <button type="button" disabled={submitting || checked.length === 0} onClick={() => void submit(checked)}>
        {translate('workspace_files.upload_approval_selected', checked.length)}
      </button> : null}
      {checked.length ? <button type="button" disabled={submitting || !canResumeBatch(checked)}
        onClick={() => select({ kind: 'batch', saved: checked })}>
        {translate('workspace_files.upload_batch_resume_selected', checked.length)}
      </button> : null}
      {checked.length && !canResumeBatch(checked) ? <p role="status">{translate('workspace_files.upload_batch_resume_limit', workspaceUploadBatchLimit)}</p> : null}
      {submitting ? <span role="status">{translate('workspace_files.upload_approval_pending')}</span> : null}
      <button type="button" disabled={submitting} onClick={() => select({ kind: 'single' })}>{translate('workspace_files.upload_title')}</button>
      <button type="button" disabled={submitting} onClick={() => select({ kind: 'batch' })}>{translate('workspace_files.upload_batch_title')}</button>
      <button type="button" disabled={submitting} onClick={close}>{translate('workspace_files.upload_close')}</button>
    </div>
  </section>
}
