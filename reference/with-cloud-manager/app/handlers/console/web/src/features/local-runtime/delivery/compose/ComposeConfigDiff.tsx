import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import type { ComposeConfigDiff as ConfigDiff } from './config-diff'

const changes = {
  added: translate('compose_diff.added'),
  removed: translate('compose_diff.removed'),
  changed: translate('compose_diff.changed'),
}

export function ComposeConfigDiff({ diff }: { diff: ConfigDiff }) {
  return <section aria-label={translate('compose_diff.title')}>
    <h4>{translate('compose_diff.title')}</h4>
    {diff.current_version && <p>{translate('compose_diff.current_version', diff.current_version)}</p>}
    {diff.baseline === 'unavailable' ? <p role="status">{translate('compose_diff.unavailable')}</p>
      : diff.changes.length === 0 ? <p>{translate('compose_diff.unchanged')}</p>
        : <ConsoleTable columns={[translate('compose_diff.path'), translate('ui.status'),
          translate('compose_diff.before'), translate('compose_diff.after')]}
          rows={diff.changes.map((item) => ({
            key: item.path,
            cells: [<code>{item.path}</code>, changes[item.change],
              value(item.path, item.before, item.change === 'added'),
              value(item.path, item.after, item.change === 'removed')],
          }))} />}
  </section>
}

function value(path: string, text: string | undefined, absent: boolean) {
  if (text !== undefined) {
    const megabytes = Number(text) / (1024 * 1024)
    const content = path.endsWith('/mem_limit') && Number.isInteger(megabytes) ? megabytes + ' MiB' : text
    return <code><bdi>{content}</bdi></code>
  }
  return absent ? translate('compose_diff.absent') : translate('compose_diff.site_only')
}
