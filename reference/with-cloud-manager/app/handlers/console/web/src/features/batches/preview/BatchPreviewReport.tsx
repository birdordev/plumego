import { formatList } from '../../../shared/display/list'
import { formatNumber } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import { reasons } from './labels'
import type { BatchPreview } from './schema'

export function BatchPreviewReport({ preview }: { preview: BatchPreview }) {
  return <>
    <h2>{translate('ui.preview_results')}</h2>
    <p className="hint">{translate('ui.batch_remaining_quota', formatNumber(preview.remaining))}</p>
    <ol>
      {preview.items.map((item) => {
        const revisions: string[] = []
        if (item.ownership_revision) revisions.push(translate('ui.batch_instance_revision', item.ownership_revision))
        if (item.volume_revision) revisions.push(translate('ui.batch_volume_revision', item.volume_revision))
        return <li key={item.index}>
          {reasons[item.reason as keyof typeof reasons] || item.reason}
          {item.ticket_required ? translate('ui.external_change_tickets_and_independent_clearance_required') : item.approval_required ? translate('ui.needs_approval') : ''}
          {revisions.length ? <span className="minor">{formatList(revisions)}</span> : null}
        </li>
      })}
    </ol>
  </>
}
