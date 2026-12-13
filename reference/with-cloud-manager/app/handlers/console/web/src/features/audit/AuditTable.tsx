import { translate } from '@/shared/i18n/runtime'
import type { z } from 'zod'
import type { auditEventSchema } from './schema'
import { RowAction } from '@/shared/components/RowAction'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { actions } from '@/features/operations/labels'
import { alertRules } from '@/features/alerts/labels'
import { auditActions, auditKinds, auditOutcomes } from './labels'
import { grantPurposes } from '@/features/native-console/labels'
import { statuses } from '@/shared/display/status-labels'
import { timestamp } from '@/shared/display/time'
import { showAlert } from '@/features/alerts/detail'
import { showNativeGrant } from '@/features/native-console/access/detail'
import { showOperation } from '@/features/operations/detail/open'

type AuditEvent = z.infer<typeof auditEventSchema>

function AuditSubject({ event, nativeEnabled }: { event: AuditEvent; nativeEnabled: boolean }) {
  const { category, action, subject_id, related_project, revision } = event
  const hasPolicyRevision = (action === 'reconcile_asset_assignment' || action === 'publish_tag_assignment') && revision !== undefined
  let open: (() => void) | undefined
  if (['operation', 'approval', 'resolution', 'observation'].includes(category)) open = () => showOperation(subject_id)
  else if (category === 'change_ticket' && action === 'record_receipt') open = () => showOperation(subject_id)
  else if (category === 'alert' && ['opened', 'acknowledged', 'resolved'].includes(action)) open = () => showAlert(subject_id)
  else if (category === 'console_access' && nativeEnabled) open = () => showNativeGrant(subject_id)
  return <div>
    {open ? <RowAction onClick={open}>{subject_id}</RowAction> : subject_id}
    {related_project ? <span className="minor">{translate('ui.related_project_reference', related_project)}</span> : null}
    {hasPolicyRevision && <span className="minor">{translate('audit.assignment.policyRevision', revision)}</span>}
  </div>
}

const actionLabels: Partial<Record<string, string>> = { ...statuses, ...actions, ...auditActions }
const outcomes: Partial<Record<string, string>> = { ...statuses, ...alertRules, ...grantPurposes, ...auditOutcomes }

export function AuditTable({ items, nativeEnabled }: { items: readonly AuditEvent[]; nativeEnabled: boolean }) {
  const columns = [translate('ui.time'), translate('ui.events'), translate('ui.actions'), translate('ui.object'), translate('ui.subject'), translate('ui.result')]
  const rows = items.map((item) => ({
    key: item.id,
    cells: [
      timestamp(item.occurred_at), auditKinds[item.category as keyof typeof auditKinds] || item.category,
      item.category === 'tag_policy' && item.action === 'publish' ? translate('ui.release_label_rules') : actionLabels[item.action] || item.action, <AuditSubject event={item} nativeEnabled={nativeEnabled} />, item.actor || translate('ui.system'),
      item.outcome ? outcomes[item.outcome] || item.outcome : '—',
    ],
  }))
  return <ConsoleTable columns={columns} rows={rows} />
}
