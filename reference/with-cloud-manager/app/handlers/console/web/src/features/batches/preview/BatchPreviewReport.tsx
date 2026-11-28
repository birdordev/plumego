import { translate } from '../../../shared/i18n/runtime'
import { reasons } from './labels'
import type { BatchPreview } from './schema'

export function BatchPreviewReport({ preview }: { preview: BatchPreview }) {
  return <>
    <h2>{translate('ui.preview_results')}</h2>
    <p className="hint">{(translate('ui.operating_quota_for_remaining_activities') + ' ')}{preview.remaining}</p>
    <ol>
      {preview.items.map((item) => {
        const revisions = [
          item.ownership_revision && (translate('ui.instance_version') + ' ') + item.ownership_revision,
          item.volume_revision && (translate('ui.volume_version') + ' ') + item.volume_revision,
        ].filter(Boolean).join(' / ')
        return <li key={item.index}>
          {reasons[item.reason as keyof typeof reasons] || item.reason}
          {item.ticket_required ? translate('ui.external_change_tickets_and_independent_clearance_required') : item.approval_required ? translate('ui.needs_approval') : ''}
          {revisions ? <span className="minor">{revisions}</span> : null}
        </li>
      })}
    </ol>
  </>
}
