import { useEffectEvent, useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { readUploadStatuses, type UploadStatus } from './workspace-upload-status'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { recoverWorkspaceUploads } from './workspace-upload-recovery'
import { WorkspaceUpload } from './WorkspaceUpload'
import { canResumeBatch, workspaceUploadBatchLimit } from './workspace-upload-batch'
import { WorkspaceUploadBatch } from './WorkspaceUploadBatch'
import { canDiscardDraft, discardUploadSelection } from './workspace-upload-discard'
import { submitUploadSelection } from './workspace-upload-approval'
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
  const [recovered, setRecovered] = useState<number>()
  const [action, setAction] = useState<'submit' | 'discard' | 'recover'>()
  const submitting = !!action
  const [discarded, setDiscarded] = useState<{ id: string; path: string }[]>([])
  const active = useRef<AbortController>(undefined)
  useEffect(() => () => active.current?.abort(), [])
  const [revision, refresh] = useState(0)
  const [entries, setEntries] = useState<UploadCheckpoint[]>()
  const [readError, setReadError] = useState(false)
  const [statuses, update] = useState<Record<string, UploadStatus>>({})
  const allowed = useEffectEvent(({ manifest }: UploadCheckpoint) => allowsWorkspacePath(site, 'upload', manifest.path))
  const policy = JSON.stringify([site.write_actions, site.upload, site.write_paths?.upload])
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    setEntries(undefined)
    setReadError(false)
    update({})
    async function load() {
      const store = await openUploadCheckpoint(target, { name, generation, write_public_key }, signal)
      if (!store) throw new Error('Upload checkpoint storage unavailable')
      let visible: UploadCheckpoint[]
      try {
        visible = (await store.list()).filter(allowed)
      } finally {
        store.close()
      }
      signal.throwIfAborted()
      setEntries(visible)
      await readUploadStatuses(target, visible, signal, (id, status) => update((old) => ({ ...old, [id]: status })))
    }
    void load().catch(() => {
      if (!signal.aborted) setReadError(true)
    })
    return () => controller.abort()
  }, [target, name, generation, write_public_key, policy, revision])
  const drafts = (entries ?? []).filter(({ manifest }) => allowsWorkspacePath(site, 'upload', manifest.path) &&
    !receipts.some(({ id }) => id === manifest.id))
  const checking = drafts.some(({ manifest }) => !statuses[manifest.id])
  const ready = drafts.filter(({ manifest }) => statuses[manifest.id]?.kind === 'ready')
  const resumable = drafts.filter(({ manifest, recoverUntil }) => !recoverUntil &&
    ['missing', 'queued', 'partial'].includes(statuses[manifest.id]?.kind))
  const checked = drafts.filter(({ manifest }) => selected.includes(manifest.id))

  async function recover() {
    const job = new AbortController()
    active.current = job
    setAction('recover')
    setRecovered(undefined)
    setProblem('')
    try {
      const count = await recoverWorkspaceUploads(target, site, job.signal)
      if (!job.signal.aborted) {
        setRecovered(count)
        refresh((n) => n + 1)
      }
    } catch (error) {
      if (!job.signal.aborted) setProblem(requestErrorMessage(error))
    } finally {
      active.current = undefined
      setAction(undefined)
    }
  }

  async function run(mode: 'submit' | 'discard', entries: UploadCheckpoint[]) {
    if (active.current || entries.length === 0) return
    if (mode === 'discard') {
      const list = entries.map(({ manifest }) => manifest.path + ' · ' + manifest.id).join('\n')
      if (!window.confirm(translate('workspace_files.upload_discard_confirm', entries.length, list))) return
    }
    const job = new AbortController()
    active.current = job
    setRecovered(undefined)
    setAction(mode)
    setProblem('')
    setFailures({})
    try {
      const store = await openUploadCheckpoint(target, site, job.signal)
      if (!store) throw new Error(translate('workspace_files.upload_checkpoint_warning'))
      try {
        const results = mode === 'discard'
          ? discardUploadSelection(target, site, entries, statuses, store, job.signal)
          : submitUploadSelection(target, site, entries, store, job.signal)
        for await (const result of results) {
          if (result.kind === 'submitted') {
            setReceipts((known) => [...known, result.receipt])
            setSelected((ids) => ids.filter((selectedID) => selectedID !== result.receipt.id))
          } else if (result.kind === 'discarded') {
            setDiscarded((items) => [...items, result])
            setEntries((items) => items?.filter(({ manifest }) => manifest.id !== result.id))
            setSelected((ids) => ids.filter((id) => id !== result.id))
          } else {
            setFailures((errors) => ({ ...errors, [result.id]: requestErrorMessage(result.failure) }))
            if (result.remaining) setProblem(mode === 'discard'
              ? translate('workspace_files.upload_discard_paused', result.remaining)
              : translate('workspace_files.upload_approval_paused', result.remaining))
          }
        }
      } finally {
        store.close()
      }
    } catch (failure) {
      if (!job.signal.aborted) setProblem(requestErrorMessage(failure))
    } finally {
      active.current = undefined
      setAction(undefined)
    }
  }

  return <section>
    <h4>{translate('workspace_files.upload_queue')}</h4>
    {!entries && !readError ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {readError ? <p role="alert">{translate('workspace_files.upload_checkpoint_warning')}</p> : null}
    {entries && drafts.length === 0 ? <p>{translate('workspace_files.upload_queue_empty')}</p> : null}
    {recovered !== undefined && <p role="status">{translate('workspace_files.recovered', recovered)}</p>}
    <div className="row-actions">
      <button type="button" disabled={submitting || !entries} onClick={() => void recover()}>
        {translate('workspace_files.recover')}
      </button>
      <button type="button" disabled={submitting} onClick={() => { setFailures({}); setProblem(''); refresh((n) => n + 1) }}>
        {translate('workspace_files.upload_refresh')}
      </button>
      {ready.length ? <button type="button" disabled={submitting || checking} onClick={() => setSelected(ready.map((d) => d.manifest.id))}>
        {translate('workspace_files.upload_select_ready')}
      </button> : null}
      {canResumeBatch(resumable) ? <button type="button" disabled={submitting || checking} onClick={() => setSelected(resumable.map((d) => d.manifest.id))}>
        {translate('workspace_files.upload_select_partial')}
      </button> : null}
    </div>
    {drafts.length ? <ul aria-label={translate('workspace_files.upload_queue')}>
      {drafts.map(({ manifest }) => <li key={manifest.id}>
        <input type="checkbox" aria-label={translate('workspace_files.recycle_select', manifest.path)}
          disabled={submitting} checked={selected.includes(manifest.id)} onChange={({ currentTarget: { checked } }) =>
            setSelected((ids) => checked ? [...ids, manifest.id] : ids.filter((id) => id !== manifest.id))} />
        <button type="button" disabled={submitting} onClick={() => select({ kind: 'resume', id: manifest.id })}><bdi>{manifest.path}</bdi></button>
        {' '}<code>{manifest.id}</code>
        <Progress manifest={manifest} status={statuses[manifest.id]} />
        {failures[manifest.id] ? <p role="alert">{failures[manifest.id]}</p> : null}
      </li>)}
    </ul> : null}
    {problem ? <p role="alert">{problem}</p> : null}
    {discarded.length ? <ul aria-live="polite">
      {discarded.map(({ id, path }) => <li key={id}><bdi>{path}</bdi> {translate('workspace_files.upload_discarded', id)}</li>)}
    </ul> : null}
    {receipts.length ? <ul aria-label={translate('workspace_files.upload_approval_receipts')}>
      {receipts.map(({ id, path, checkpointRetained }) => <li key={id}>
        <bdi>{path}</bdi> {translate('workspace_files.upload_submitted', id)}
        {checkpointRetained ? <p role="status">{translate('workspace_files.upload_approval_cache_cleanup')}</p> : null}
      </li>)}
    </ul> : null}
    <div className="row-actions">
      {drafts.length ? <button type="button" disabled={submitting || checked.length === 0} onClick={() => void run('submit', checked)}>
        {translate('workspace_files.upload_approval_selected', checked.length)}
      </button> : null}
      {checked.length ? <button type="button" disabled={submitting || !canResumeBatch(checked)}
        onClick={() => select({ kind: 'batch', saved: checked })}>
        {translate('workspace_files.upload_batch_resume_selected', checked.length)}
      </button> : null}
      {checked.length && !canResumeBatch(checked) ? <p role="status">{translate('workspace_files.upload_batch_resume_limit', workspaceUploadBatchLimit)}</p> : null}
      {checked.length ? <button type="button"
        disabled={submitting || !checked.every((entry) => canDiscardDraft(entry, statuses[entry.manifest.id]))}
        onClick={() => void run('discard', checked)}>
        {translate('workspace_files.upload_discard_selected', checked.length)}
      </button> : null}
      {submitting ? <span role="status">{action === 'discard' ? translate('workspace_files.upload_discard_pending')
        : translate('workspace_files.upload_approval_pending')}</span> : null}
      <button type="button" disabled={submitting} onClick={() => select({ kind: 'single' })}>{translate('workspace_files.upload_title')}</button>
      <button type="button" disabled={submitting} onClick={() => select({ kind: 'batch' })}>{translate('workspace_files.upload_batch_title')}</button>
      <button type="button" disabled={submitting} onClick={close}>{translate('workspace_files.upload_close')}</button>
    </div>
  </section>
}

function Progress({ manifest, status }: { manifest: UploadCheckpoint['manifest']; status?: UploadStatus }) {
  const size = bytes.format(manifest.size)
  if (!status) return <p>{translate('workspace_files.upload_size_status', size, translate('ui.loading_21bd738e'))}</p>
  if (status.kind === 'error') return <p role="alert">{translate('workspace_files.upload_size_status', size, status.message)}</p>
  if (status.kind === 'missing') return <p>{translate('workspace_files.upload_size_status', size, translate('workspace_files.upload_missing'))}</p>
  return <div>
    {manifest.size > 0 ? <progress max={manifest.size} value={status.offset}
      aria-label={translate('workspace_files.upload_batch_progress', manifest.path)} /> : null}
    {translate('workspace_files.upload_progress_status', bytes.format(status.offset), size, status.kind === 'ready' ? translate('workspace_files.upload_batch_ready')
      : status.kind === 'queued' ? translate('workspace_files.upload_queued')
      : status.kind === 'submitted' ? translate('workspace_files.upload_check_receipt') : translate('workspace_files.upload_partial'))}
    {status.expires ? <p>{translate('workspace_files.upload_expires', new Date(status.expires).toLocaleString(consoleLocale))}</p> : null}
  </div>
}
