import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { readOperations } from './delivery/api'
import { operationActionLabel, operationStatuses } from './delivery/labels'

type Props = { target: string; project: string; connector: string; actions: string[] }
export function SiteHistory(props: Props) {
  const [after, setAfter] = useState('')
  const [open, setOpen] = useState(false)
  return <section>
    <button type="button" aria-expanded={open} onClick={() => setOpen(!open)}>{translate('container_operations.history')}</button>
    {open && <HistoryPage key={after} {...props} after={after} next={setAfter} />}
  </section>
}

function HistoryPage({ target, project, connector, actions, after, next }: Props & { after: string; next: (cursor: string) => void }) {
  const path = target + '/operations' + (after ? '?' + new URLSearchParams({ after }) : '')
  const result = useResourceRead(path, readOperations)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const matches = result.data.items.filter(item => item.plan.kind === 'site-kiri' && actions.includes(item.plan.action))
  return <>
    <ConsoleTable columns={[translate('ui.name'), translate('kiri.scope'), translate('ui.operation'), translate('ui.status')]}
      rows={matches.map(entry => ({
        key: entry.id,
        cells: [<a href={workspaceHref(project, 'local-runtime', new URLSearchParams({ connector, delivery:'1', operation:entry.id }).toString())}>{entry.id}</a>,
          entry.plan.resource, operationActionLabel(entry.plan.kind, entry.plan.action), operationStatuses[entry.status]],
      }))} />
    {after && <button type="button" onClick={() => next('')}>{translate('ui.back_to_first_page')}</button>}
    {result.data.next && <button type="button" onClick={() => next(result.data.next ?? '')}>{translate('ui.next_page')}</button>}
  </>
}
