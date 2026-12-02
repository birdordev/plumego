import { translate } from '../../../shared/i18n/runtime'
import { requestErrorMessage } from '../../../shared/api/requests'
import { DetailFields, type DetailField } from '../../../shared/components/DetailFields'
import { StateBadge } from '../../../shared/components/RowAction'
import { timestamp } from '../../../shared/display/time'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { actions, operationOutcomeLabel } from '../labels'
import { request } from '../../session/client'
import { sessionSnapshot } from '../../session/store'
import { ChangeTicketReview } from './review/ChangeTicketReview'
import { OperationDecisions } from './review/OperationDecisions'
import { OperationCancellation } from './review/OperationCancellation'
import { OperationTimeline } from './events/OperationTimeline'
import { BareMetalDeploymentSection } from './bare-metal-deployment/BareMetalDeploymentSection'
import { cacheBackupFields } from './fields/cache-backup'
import { assetRenameFields } from './fields/asset-rename'
import { databaseRecoveryFields } from './fields/database-recovery'
import { databaseBackupFields } from './fields/database-backup'
import { dnsOperationFields } from './fields/dns'
import { bucketSettingFields } from './fields/bucket-settings'
import { instanceResizeFields } from './fields/instance-resize'
import { powerCorrectionFields } from './fields/power-correction'
import { imageOperationFields } from './fields/image'
import { loadBalancerOperationFields } from './fields/load-balancer'
import { retirementFields } from './fields/retirement'
import { networkOperationFields } from './fields/network'
import { readOperationEvents } from './events/api'
import { operationDetailSchema } from './schema'
import { workloadScaleFields } from './fields/workload'
import { snapshotOperationFields } from './fields/snapshot'
import { volumeOperationFields } from './fields/volume'

function readDetails(target: string, signal: AbortSignal) {
  return Promise.all([
    request(target, { signal }, operationDetailSchema),
    readOperationEvents(target, signal),
  ])
}

export default function OperationPanel({ project, target, ticketTarget, stamp, signal, reload }:
  { project: string; target: string; ticketTarget: string; stamp: number; signal: AbortSignal; reload: () => void }) {
  const result = useResourceRead(target, readDetails, signal)
  if (result.state === 'error') return <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  const [op, events] = result.data
  const fields: DetailField[] = [
    [translate('ui.operation_id'), op.id], [translate('ui.actions'), actions[op.action] || op.action],
    [translate('ui.status'), <StateBadge status={op.status} label={operationOutcomeLabel(op.outcome_reason)} />],
    [translate('ui.resources'), op.asset_id || translate('ui.to_be_distributed')], [translate('ui.vendor_request'), op.provider_request_id || '—'],
  ]
  if (op.catalog_template) fields.push([translate('ui.template_version'), op.catalog_template + ' / ' + op.catalog_version])
  if (op.approval_expires_at) fields.push([translate('ui.operation_approval_deadline'), timestamp(op.approval_expires_at)])
  fields.push(...assetRenameFields(op), ...cacheBackupFields(op), ...databaseRecoveryFields(op), ...databaseBackupFields(op), ...dnsOperationFields(op), ...loadBalancerOperationFields(op), ...networkOperationFields(op),
    ...retirementFields(op), ...instanceResizeFields(op), ...powerCorrectionFields(op), ...bucketSettingFields(op),
    ...imageOperationFields(op), ...snapshotOperationFields(op), ...workloadScaleFields(op), ...volumeOperationFields(op))
  const canReview = sessionSnapshot()?.project.role === 'approver'

  return <>
    <DetailFields fields={fields} />
    {op.can_cancel_before_dispatch && <OperationCancellation target={target} stamp={stamp} onSaved={reload} />}
    <BareMetalDeploymentSection operation={op} project={project} stamp={stamp} reload={reload} />
    <OperationTimeline initial={events} target={target} signal={signal} reload={reload} />
    {op.ticket_policy_revision ? <ChangeTicketReview target={ticketTarget} signal={signal} reload={reload}>
      {(ready) => canReview ? <OperationDecisions operation={op} target={target} stamp={stamp}
        approvalReady={ready} onSaved={reload} /> : null}
    </ChangeTicketReview> : canReview ?
      <OperationDecisions operation={op} target={target} stamp={stamp} onSaved={reload} /> : null}
  </>
}
