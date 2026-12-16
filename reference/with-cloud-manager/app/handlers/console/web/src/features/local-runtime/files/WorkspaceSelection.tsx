import type { KeyboardEvent, ReactNode } from 'react'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { workspaceFileBatchLimit, type DownloadItem } from './workspace-download-batch'
import { addWorkspaceFiles, workspaceSelectionState } from './workspace-selection'

const bytes = new Intl.NumberFormat(consoleLocale, { style: 'unit', unit: 'byte', unitDisplay: 'narrow' })

export function WorkspaceSelection({ selected, page, update, children }: {
  selected: DownloadItem[]; page: DownloadItem[]; update: (files: DownloadItem[]) => void; children: ReactNode
}) {
  const { pending, hidden, withoutPage, bytes: total } = workspaceSelectionState(selected, page)
  function addPage() {
    if (pending.length) update(addWorkspaceFiles(selected, pending))
  }
  function shortcut(event: KeyboardEvent) {
    if (event.defaultPrevented || event.altKey || event.shiftKey || event.nativeEvent.isComposing) return
    if (event.key === 'Escape' && selected.length) {
      event.preventDefault()
      update([])
    } else if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'a') {
      event.preventDefault()
      addPage()
    }
  }
  return <div onKeyDown={shortcut}>
    <div className="row-actions">
      <button type="button" disabled={!pending.length} aria-keyshortcuts="Control+A Meta+A" onClick={addPage}>
        {translate('workspace_files.add_page', pending.length)}
      </button>
      <button type="button" disabled={withoutPage.length === selected.length} onClick={() => update(withoutPage)}>
        {translate('workspace_files.clear_page')}
      </button>
      <button type="button" disabled={!selected.length} aria-keyshortcuts="Escape" onClick={() => update([])}>
        {translate('workspace_files.clear_selection')}
      </button>
      <span role="status">{translate('workspace_files.selection_summary', selected.length, workspaceFileBatchLimit, bytes.format(total), hidden)}</span>
    </div>
    {selected.length > 0 && <ul className="workspace-file-selection">
      {selected.map(({ path }) => <li key={path}>
        <button type="button" aria-label={translate('workspace_files.remove_selection', path)}
          onClick={() => update(selected.filter((item) => item.path !== path))}>
          <bdi>{path.slice(path.lastIndexOf('/') + 1)}</bdi> ×
        </button>
      </li>)}
    </ul>}
    {children}
  </div>
}
