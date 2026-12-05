import type { OperationDetail } from '../schema'

const observationActions = new Set([
  'power-on-bare-metal', 'shutdown-bare-metal', 'stage-bare-metal-pxe', 'cancel-bare-metal-pxe',
  'revoke-security-group-rule', 'release-elastic-ip', 'bind-elastic-ip', 'unbind-elastic-ip',
  'delete-snapshot', 'delete-image', 'delete-network', 'delete-subnet', 'delete-security-group',
  'restore-snapshot', 'resize-instance', 'set-bucket-versioning', 'enable-bucket-encryption', 'enable-bucket-public-access-block', 'resize-volume', 'release-volume', 'rename-load-balancer', 'rename-load-balancer-listener', 'rename-load-balancer-target-group', 'set-load-balancer-tls-policy',
  'set-load-balancer-backend-weight', 'detach-load-balancer-backend', 'attach-load-balancer-backend',
  'set-dns-record-status', 'update-dns-record', 'delete-dns-record', 'scale-workload', 'restart-workload', 'set-cronjob-suspension', 'set-node-scheduling', 'drain-node',
  'rename-database-instance', 'rename-cache-instance', 'recover-cache-instance',
])

export function reviewChoices(op: OperationDetail) {
  const observationOnly = op.action.startsWith('create') || observationActions.has(op.action)
  const recovery = op.action === 'recover-database-instance'
  const volumeChange = op.action === 'attach-volume' || op.action === 'detach-volume'
  const retirement = op.action === 'retire-instance'
  const observe = observationOnly || (recovery && Boolean(op.database_recovery_intent?.can_retry_observation ||
    (op.provider_request_id && op.database_recovery_intent?.target_id))) ||
    Boolean(op.can_retry_power_observation || op.can_retry_deletion_observation || op.can_retry_volume_observation) ||
    (op.action === 'copy-image' && op.image_copy_intent?.can_retry_observation) ||
    (op.action === 'rollback-snapshot' && op.snapshot_intent?.can_retry_observation) ||
    (retirement && (op.instance_retirement_intent?.can_retry_observation ?? Boolean(op.provider_request_id)))
  const succeed = !observationOnly && !recovery && !volumeChange && !retirement && !op.requires_deletion_disk_observation && op.action !== 'copy-image'
  const missingReceipt = op.outcome_reason === 'cache_backup_receipt_missing' || op.outcome_reason === 'database_backup_receipt_missing'
  return { observe: observe && !missingReceipt, succeed, needsRecordID: Boolean(op.dns_record_creation_intent?.needs_record_id) }
}
