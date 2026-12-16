import { useCallback, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { listWorkspacePage, readWorkspaceText, workspaceStreamDownloadLimit, workspaceBufferedDownloadLimit, workspaceTransferLimit, workspaceArchiveInputLimit, workspaceArchiveTreeLimit, type WorkspaceListing, type WorkspaceSource } from './api'
import { WorkspaceBreadcrumbs, WorkspaceListingControls } from './WorkspaceDirectoryControls'
import { WorkspaceTextEditor } from './WorkspaceTextEditor'
import { WorkspaceDownloadQueue } from './WorkspaceDownloadQueue'
import { WorkspaceDownload } from './WorkspaceDownload'
import { WorkspaceStreamDownload } from './WorkspaceStreamDownload'
import { WorkspaceDownloadBatch } from './WorkspaceDownloadBatch'
import { WorkspaceSelection } from './WorkspaceSelection'
import { addWorkspaceFiles, workspaceSelectionState } from './workspace-selection'
import { workspaceFileBatchLimit, type DownloadItem } from './workspace-download-batch'
import { allowsWorkspaceRead } from './workspace-read-paths'
import { WorkspaceFileBatch, type WorkspaceFileBatchAction } from './WorkspaceFileBatch'
import { WorkspaceArchiveForm, type WorkspaceArchiveAction } from './WorkspaceArchiveForm'
import { supportsWorkspaceArchive } from '../delivery/workspace-archive-format'
import { allowsWorkspacePath, allowsWorkspaceWrite } from './workspace-write-actions'
import { WorkspaceUploadQueue } from './WorkspaceUploadQueue'
import './workspace-files.css'

const bytes = new Intl.NumberFormat(consoleLocale, { style: 'unit', unit: 'byte', unitDisplay: 'narrow' })
const fullPath = (directory: string, name: string) => directory === '.' ? name : directory + '/' + name

type DownloadTarget = DownloadItem

type SelectionAction = WorkspaceFileBatchAction | WorkspaceArchiveAction | 'download'

export function WorkspaceDirectory({ target, site }: { target: string; site: WorkspaceSource }) {
  const [action, setAction] = useState<SelectionAction>()
  const [path, setPath] = useState('.')
  const [selected, setSelected] = useState<DownloadItem[]>([])
  const [cursors, page] = useState([''])
  const [file, setFile] = useState('')
  const [download, setDownload] = useState<DownloadTarget>()
  const [showDownloads, setShowDownloads] = useState(false)
  const [uploadPath, setUploadPath] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [listing, setListing] = useState<WorkspaceListing>({ filter: '', descending: false })
  const after = cursors.at(-1) ?? ''
  const canBrowse = site.read_paths?.length !== 0
  function open(next: string) {
    setSelected([])
    setPath(next)
    page([''])
    setFile('')
    setListing({ ...listing, filter: '' })
  }
  function apply(next: WorkspaceListing) {
    page([''])
    setListing(next)
  }
  return <>
    {canBrowse && !action ? <>
      <WorkspaceBreadcrumbs path={path} open={open} />
      <WorkspaceListingControls key={'listing:' + path} value={listing} apply={apply} />
    </> : !canBrowse ? <p role="status">{translate('workspace_files.read_disabled')}</p> : null}
    <div className="row-actions">
      {canBrowse ? <button type="button" aria-expanded={showDownloads} onClick={() => setShowDownloads((open) => !open)}>
        {translate('workspace_files.download_queue')}
      </button> : null}
      {canBrowse && !action ? <button type="button" onClick={() => { setSelected([]); setRefresh((value) => value + 1) }}>{translate('workspace_files.reload')}</button> : null}
      {allowsWorkspaceWrite(site, 'upload') && !uploadPath ? <button type="button" onClick={() => setUploadPath(path)}>{translate('workspace_files.upload_queue')}</button> : null}
    </div>
    {canBrowse && showDownloads ? <WorkspaceDownloadQueue target={target} site={site} activePath={download?.path} resume={setDownload} /> : null}
    {canBrowse ? <DirectoryPage key={JSON.stringify([path, after, refresh, listing, site.write_actions, site.write_paths])}
      target={target} site={site} path={path} after={after} listing={listing} selected={selected} setSelected={setSelected} action={action} setAction={setAction}
      open={open} preview={setFile} download={download ? undefined : setDownload} next={(cursor) => page([...cursors, cursor])}
      previous={cursors.length > 1 ? () => page(cursors.slice(0, -1)) : undefined} /> : null}
    {download && (download.size > workspaceBufferedDownloadLimit ?
      <WorkspaceStreamDownload key={'stream:' + download.path} target={target} site={site}
        path={download.path} size={download.size} close={() => setDownload(undefined)} /> :
      <WorkspaceDownload key={'download:' + download.path} size={download.size} target={target} site={site}
        path={download.path} close={() => setDownload(undefined)} />)}
    {uploadPath && allowsWorkspaceWrite(site, 'upload') ? <WorkspaceUploadQueue key={'upload:' + uploadPath}
      target={target} site={site} directory={uploadPath} close={() => setUploadPath('')} /> : null}
    {file ? <WorkspacePreview key={'preview:' + file} target={target} site={site} path={file} close={() => setFile('')} /> : null}
  </>
}

function DirectoryPage({ target, site, path, after, listing, selected, setSelected, action, setAction, open, preview, download, next, previous }: {
  target: string; site: WorkspaceSource; path: string; after: string; listing: WorkspaceListing
  open: (path: string) => void; preview: (path: string) => void; next: (cursor: string) => void; previous?: () => void
  action?: SelectionAction; setAction: (action?: SelectionAction) => void
  selected: DownloadItem[]; setSelected: (items: DownloadItem[]) => void
  download?: (target: DownloadTarget) => void
}) {
  const load = useCallback((url: string, signal: AbortSignal) => listWorkspacePage(url, site, path, after, listing, signal),
    [site.name, site.generation, path, after, listing])
  const result = useResourceRead(target, load)
  const selectionActions = ['trash', 'copy', 'move', 'archive', 'extract'] as const
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next: cursor } = result.data
  const selectedPaths = selected.map((item) => item.path)
  const entries = items.map((item) => ({ path: fullPath(path, item.name), size: item.directory ? -1 : item.bytes ?? 0 }))
  const itemsByPath = new Map([...selected, ...entries].map((item) => [item.path, item.size]))
  const { changed, bytes: total } = workspaceSelectionState(selected, entries)
  function canSelect(action: typeof selectionActions[number], filePath: string) {
    const entry = itemsByPath.get(filePath)
    const limit = action === 'archive' || action === 'extract' ? workspaceArchiveInputLimit : workspaceTransferLimit
    return entry !== undefined && entry >= 0 && entry <= limit &&
      (action !== 'extract' || supportsWorkspaceArchive(filePath, site.archive_tar_gzip)) &&
      allowsWorkspacePath(site, action, filePath, action === 'trash' ? 'targets' : 'sources')
  }
  function canDownload(filePath: string) {
    const item = itemsByPath.get(filePath)
    return item !== undefined && item >= 0 && item <= workspaceStreamDownloadLimit &&
      allowsWorkspaceRead(site, filePath)
  }
  const eligible = entries.filter(({ path }) => canDownload(path) || selectionActions.some((action) => canSelect(action, path)))
  const selectable = eligible.length > 0 || selected.length > 0
  const rows = items.map((item) => {
    const itemPath = fullPath(path, item.name)
    return { key: item.name, cells: [
      ...(selectable ? [canDownload(itemPath) || selectionActions.some((action) => canSelect(action, itemPath)) ?
        <input type="checkbox" aria-label={translate('workspace_files.recycle_select', item.name)}
          checked={selectedPaths.includes(itemPath)} disabled={!!action || (!selectedPaths.includes(itemPath) && selected.length >= workspaceFileBatchLimit)}
          onChange={({ target: { checked } }) => setSelected(checked ? addWorkspaceFiles(selected, [{ path: itemPath, size: item.bytes ?? 0 }]) : selected.filter((file) => file.path !== itemPath))} />
        : undefined] : []),
      <button type="button" disabled={!!action && item.directory} onClick={() => (item.directory ? open : preview)(fullPath(path, item.name))}>{item.name}</button>,
      item.directory ? translate('workspace_files.directory') : translate('workspace_files.file'),
      item.directory ? undefined : bytes.format(item.bytes ?? 0),
      canDownload(itemPath) ?
        <button type="button" disabled={!download || action === 'download'} onClick={() => download?.({ path: fullPath(path, item.name), size: item.bytes ?? 0 })}>
          {translate('workspace_files.download')}
        </button> : undefined,
    ] }
  })
  const permitsSelection = (action: typeof selectionActions[number]) =>
    !changed && selectedPaths.length > 0 && selectedPaths.every((filePath) => canSelect(action, filePath))
  const archiveSelection = permitsSelection('archive')
  const archiveOverLimit = archiveSelection && total > workspaceArchiveTreeLimit
  function closeBatch() {
    setAction(undefined)
    setSelected([])
  }
  const table = rows.length ? <ConsoleTable columns={[...(selectable ? [translate('workspace_files.recycle_selection')] : []),
      translate('ui.name'), translate('ui.resource_type'), translate('workspace_files.size'),
      translate('workspace_files.download')]} rows={rows} /> :
      <p>{listing.filter ? translate('workspace_files.no_matches') : translate('workspace_files.empty')}</p>
  return <>
    {changed && <p role="alert">{translate('workspace_files.selection_changed')}</p>}
    {!action && !changed && selected.length > 0 && selectedPaths.every(canDownload) ?
      <button type="button" disabled={!download} onClick={() => setAction('download')}>
        {translate('workspace_files.zip_selected', selected.length)}
      </button> : null}
    {!action && archiveSelection ?
      <button type="button" disabled={archiveOverLimit} onClick={() => setAction('archive')}>{translate('workspace_files.archive_title')}</button> : null}
    {!action && archiveOverLimit ? <p role="status">{translate('workspace_files.archive_size_invalid')}</p> : null}
    {!action && selected.length === 1 && permitsSelection('extract') ?
      <button type="button" onClick={() => setAction('extract')}>{translate('workspace_files.extract_title')}</button> : null}
    {!action && permitsSelection('copy') ? <button type="button" onClick={() => setAction('copy')}>
      {translate('workspace_files.copy_selected', selected.length)}
    </button> : null}
    {!action && permitsSelection('move') ? <>
      <button type="button" onClick={() => setAction('move')}>{translate('workspace_files.move_selected', selected.length)}</button>
      <button type="button" onClick={() => setAction('rename')}>{translate('workspace_files.rename_selected', selected.length)}</button>
    </> : null}
    {!action && permitsSelection('trash') ? <button type="button" onClick={() => setAction('trash')}>
      {translate('workspace_files.recycle_selected', selected.length)}
    </button> : null}
    {!action && selectable ?
      <WorkspaceSelection selected={selected} page={eligible} update={setSelected}>{table}</WorkspaceSelection> : table}
    {action === 'download' ?
      <WorkspaceDownloadBatch target={target} site={site} close={closeBatch}
        items={selected} /> :
      action === 'archive' || action === 'extract' ?
      <WorkspaceArchiveForm action={action} target={target} site={site} selection={selected} directory={path} close={closeBatch} /> :
      action ? <WorkspaceFileBatch action={action} target={target} site={site} selection={selected} close={closeBatch} /> : null}
    {!action && (cursor || previous) ? <div className="row-actions">
      {previous ? <button type="button" onClick={previous}>{translate('ui.local_previous_page')}</button> : null}
      {cursor ? <button type="button" onClick={() => next(cursor)}>{translate('ui.next_page')}</button> : null}
    </div> : null}
  </>
}

function WorkspacePreview({ target, site, path, close }: { target: string; site: WorkspaceSource; path: string; close: () => void }) {
  const load = useCallback((url: string, signal: AbortSignal) => readWorkspaceText(url, site, path, signal), [site.name, site.generation, path])
  const result = useResourceRead(target, load)
  return <section>
    <div className="row-actions">
      <h4>{translate('workspace_files.path', '/' + path)}</h4>
      <button type="button" onClick={close}>{translate('workspace_files.close_preview')}</button>
    </div>
    {result.state === 'loading' ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {result.state === 'error' ? <p role="alert">{requestErrorMessage(result.error)}</p> : null}
    {result.state === 'ready' ? <>
      <p className="workspace-file-digest">{translate('workspace_files.checksum', result.data.digest)}</p>
      <pre className="workspace-file-preview">{result.data.text}</pre>
      {site.write_public_key && allowsWorkspacePath(site, 'edit', path) ? <WorkspaceTextEditor key={site.write_public_key + ':' + result.data.digest}
        target={target} site={site} path={path} original={result.data.text} digest={result.data.digest} /> : null}
    </> : null}
  </section>
}
