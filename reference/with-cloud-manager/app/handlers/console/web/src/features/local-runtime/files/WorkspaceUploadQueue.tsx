import { useCallback, useState } from 'react'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { WorkspaceUpload } from './WorkspaceUpload'
import { WorkspaceUploadBatch } from './WorkspaceUploadBatch'
import { openUploadCheckpoint } from './workspace-upload-checkpoint'
import { allowsWorkspacePath } from './workspace-write-actions'

type QueueProps = { target: string; site: WorkspaceSource; directory: string; close: () => void }
type UploadPanel = { kind: 'single' | 'batch' } | { kind: 'resume'; id: string }
const bytes = new Intl.NumberFormat(consoleLocale, { style: 'unit', unit: 'byte', unitDisplay: 'narrow' })

export function WorkspaceUploadQueue({ target, site, directory, close }: QueueProps) {
  const [panel, select] = useState<UploadPanel>()
  if (panel?.kind === 'batch') {
    return <WorkspaceUploadBatch target={target} site={site} directory={directory} close={() => select(undefined)} />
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
    ? state.data.filter(({ manifest }) => allowsWorkspacePath(site, 'upload', manifest.path))
    : []

  return <section>
    <h4>{translate('workspace_files.upload_queue')}</h4>
    {state.state === 'loading' ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {state.state === 'error' ? <p role="alert">{translate('workspace_files.upload_checkpoint_warning')}</p> : null}
    {state.state === 'ready' && drafts.length === 0 ? <p>{translate('workspace_files.upload_queue_empty')}</p> : null}
    {drafts.length ? <ul aria-label={translate('workspace_files.upload_queue')}>
      {drafts.map(({ manifest }) => <li key={manifest.id}>
        <button type="button" onClick={() => select({ kind: 'resume', id: manifest.id })}><bdi>{manifest.path}</bdi></button>
        {' '}{bytes.format(manifest.size)} · <code>{manifest.id}</code>
      </li>)}
    </ul> : null}
    <div className="row-actions">
      <button type="button" onClick={() => select({ kind: 'single' })}>{translate('workspace_files.upload_title')}</button>
      <button type="button" onClick={() => select({ kind: 'batch' })}>{translate('workspace_files.upload_batch_title')}</button>
      <button type="button" onClick={close}>{translate('workspace_files.upload_close')}</button>
    </div>
  </section>
}
