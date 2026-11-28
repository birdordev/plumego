import { translate } from '../../shared/i18n/runtime'
import { useState } from 'react'
import { ConsoleIcon } from '../../shared/components/ConsoleIcon'

export function PageLink({ href }: { href: string }) {
  const [result, setResult] = useState<'copied' | 'error'>()
  const label = result === 'copied' ? translate('ui.link_copied') : translate('ui.copy_page_link')

  async function copyLink() {
    try {
      await navigator.clipboard.writeText(href)
      setResult('copied')
    } catch {
      setResult('error')
    }
  }

  return <div className="page-link">
    <button type="button" className="icon-button" aria-label={label} title={label} onClick={() => void copyLink()}>
      <ConsoleIcon name={result === 'copied' ? 'check' : 'copy'} />
    </button>
    <span className={result === 'error' ? 'page-link-error' : 'sr-only'} role="status">
      {result === 'copied' ? translate('ui.link_is_copied') : result === 'error' ? translate('ui.can_not_delete_folder_s_no_such_folder') : ''}
    </span>
  </div>
}
