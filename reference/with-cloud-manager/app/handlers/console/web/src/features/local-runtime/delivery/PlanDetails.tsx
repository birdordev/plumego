import { readMySQLACLBinding, readPostgresDatabaseACLBinding, readPostgresMembershipBinding } from './api'
import { DetailFields, type DetailField } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import { readArchiveManifest, readRecoverySummary, type LocalPlan } from './api'
import { workspaceArchiveFormat } from './workspace-archive-format'
import { readGatewayReleasePlan } from './gateway-release/schema'
import { gatewayReleaseFields } from './gateway-release/GatewayReleaseFields'
import { readGatewayRetirement } from './gateway-retirement'
import { readGatewayACMEManifest, readGatewayCertificateManifest, readGatewaySelfSignedManifest } from './gateway-certificate'
import { nativeLNMPModeLabel, readNativeLNMPApproval } from './native-lnmp'
import { readNativeLNMPDatabasePlan } from './native-lnmp/database-schema'
import { nativeLNMPProvisionFields } from './native-lnmp/provision-fields'
import { readNativeLNMPProvisionPlan } from './native-lnmp/provision-schema'
import { nativeLNMPPackageFields } from './native-lnmp/package-fields'
import { readNativeLNMPPackagePlan } from './native-lnmp/package-schema'
import { NativeLNMPConfigChanges } from './native-lnmp/NativeLNMPConfigChanges'
import { dateText } from '../format'
import { mysqlObjectKindLabel, operationActionLabel, operationKindLabel, operationReceiptLabel } from './labels'
import { readPVCRecoveryPlan } from './pvcRecovery'
import { readMySQLPITRPlan, readPostgresPITRPlan } from './pitr'
import { readKeeperPlan } from './keeper'
import { KeeperPlanDetails } from './KeeperPlanDetails'
import { readClickHouseRestorePlan } from './clickHouseRestore'
import { ClickHouseRestoreDetails } from './ClickHouseRestoreDetails'
import { readCacheAOFRestorePlan } from './cacheAOFRestore'
import { CacheAOFRestoreDetails } from './CacheAOFRestoreDetails'
import { ComposeConfigDiff } from './compose/ComposeConfigDiff'
import { ComposeUninstallDetails } from './compose/ComposeUninstallDetails'
import { readComposeCatalogManifest, readComposeVolumeCatalogManifest } from './compose-catalog'
import { siteTemplateLabel } from './site-catalog'
import { firewallPlanFields } from './firewall/FirewallPlanDetails'
import { readFirewallPlan } from './firewall/schema'
import { readQuarantineManifest } from './quarantine/schema'
import { readProjectReleaseManifest } from '../projects/release-schema'
import { projectReleaseFields } from '../projects/ProjectReleaseFields'
import { readRuntimeInstallPlan } from './project-runtime/schema'
import { containerRestartPolicyLabel } from './container-lifecycle/restart-policy'
import { readContainerLifecycle } from './container-lifecycle/schema'
import { readEngineResourceBaseline } from './engine-resources/schema'

import { isLVMGrowth, isLVMMembership, isPartitionGrowth, readLVMMembership, readMountGrowth } from './mount-growth'
import { isVolumeGroupAction, readCrossPoolRestoreManifest, readThinPoolCreateManifest, readThinPoolGrowthManifest, readThinPoolRetireManifest, readThinSnapshotManifest, readThinSnapshotRetireManifest, readThinVolumeManifest, readVolumeGroupManifest } from './volume-group'
import { formatHostMetric } from '../host/metrics'

const interruption = () => translate('delivery.impact_interrupt')
const impactLabels: Readonly<Partial<Record<string, () => string>>> = {
  stop: interruption,
  restart: interruption,
  terminate: () => translate('host_process.termination_effect'),
  unmount: interruption,
  'refresh-partition-capacity': () => translate('host_storage.partition_refresh_impact'),
  'retire-thin-pool': () => translate('host_storage.thin_pool_retire_impact'),
  'create-thin-pool': () => translate('host_storage.thin_pool_create_impact'),
  'grow-thin-pool': () => translate('host_storage.thin_pool_impact'),
  'restore-thin-cross-pool': () => translate('host_storage.cross_pool_impact'),
  'retire-thin-snapshot': () => translate('host_storage.thin_snapshot_retire_impact'),
  'restore-thin-snapshot': () => translate('host_storage.thin_restore_impact'),
  'create-thin-snapshot': () => translate('host_storage.thin_snapshot_impact'),
  'create-thin-volume': () => translate('host_storage.thin_impact'),
  'create-volume-group': () => translate('host_storage.vg_create_impact'),
  'retire-volume-group': () => translate('host_storage.vg_retire_impact'),
  'initialize-physical-volume': () => translate('host_storage.lvm_init_impact'),
  'attach-physical-volume': () => translate('host_storage.lvm_membership_attach_impact'),
  'detach-physical-volume': () => translate('host_storage.lvm_membership_detach_impact'),
  'grow-physical-volume': () => translate('host_storage.lvm_pv_impact'),
  'grow-logical-volume': () => translate('host_storage.lvm_growth_impact'),
  'grow-partition-online': () => translate('host_storage.partition_online_impact'),
  'grow-partition': () => translate('host_storage.partition_grow_impact'),
  'grow-filesystem': () => translate('host_storage.grow_impact'),
  recreate: interruption,
  rollback: interruption,
  pause: interruption,
  restore: () => translate('delivery.impact_restore'),
  quarantine: () => translate('quarantine.impact'),
  'remove-volume': () => translate('delivery.impact_volume'),
  'enable-at-boot': () => translate('host_service.boot_impact'),
  'disable-at-boot': () => translate('host_service.boot_impact'),
}

export function PlanDetails({ plan, id }: { plan: LocalPlan['plan']; id?: string }) {
  const impact = Object.hasOwn(impactLabels, plan.action) ? impactLabels[plan.action]?.() : undefined
  const fields: DetailField[] = []
  if (id) fields.push([translate('delivery.operation_id'), id])
  fields.push(
    [translate('ui.resource_type'), plan.kind === 'site-mount' && plan.action === 'create-thin-volume' ? translate('host_storage.thin_volumes')
      : plan.kind === 'site-mount' && plan.action === 'restore-thin-cross-pool' ? translate('host_storage.cross_pool_restores')
      : plan.kind === 'site-mount' && plan.action === 'retire-thin-snapshot' ? translate('host_storage.snapshot_retention')
      : plan.kind === 'site-mount' && plan.action === 'restore-thin-snapshot' ? translate('host_storage.thin_restores')
      : plan.kind === 'site-mount' && plan.action === 'create-thin-snapshot' ? translate('host_storage.thin_snapshots')
      : plan.kind === 'site-mount' && (plan.action === 'grow-thin-pool' || plan.action === 'create-thin-pool' || plan.action === 'retire-thin-pool') ? translate('host_storage.thin_pools')
      : isVolumeGroupAction(plan.action) && plan.kind === 'site-mount' ? translate('host_storage.volume_groups') : operationKindLabel(plan.kind)],
    [translate('ui.operation'), operationActionLabel(plan.kind, plan.action)],
    [translate('pod.release_target'), plan.target],
  )
  if (plan.kind === 'site-kiri') {
    if (plan.size) fields.push([translate('kiri.duration'), translate('kiri.seconds', plan.size)])
    if (plan.manifest) fields.push([translate('kiri.endpoint'), <code>{translate('kiri.address', plan.manifest)}</code>])
    if (plan.source) fields.push([plan.action.startsWith('machine-') ? translate('kiri.distro') : translate('kiri.commit'), <code>{plan.source}</code>])
    fields.push([translate('kiri.scope'), plan.action === 'share' ? translate('kiri.public') :
      plan.action.startsWith('machine-') ? translate('kiri.home') :
      plan.action.startsWith('k3s-') ? translate('kiri.cluster') : translate('kiri.local')])
  }
  const quarantine = plan.kind === 'site-file-quarantine' && readQuarantineManifest(plan.manifest)
  if (quarantine) fields.push([translate('pod.connector'), [quarantine.tenant, quarantine.project, quarantine.connector].join(' / ')])
  const firewall = plan.kind === 'site-firewall' && readFirewallPlan(plan.manifest)
  const engineResource = (plan.kind === 'site-docker-resource' || plan.kind === 'site-podman-resource') &&
    readEngineResourceBaseline(plan.manifest)
  if (engineResource) {
    fields.push([translate('docker.resource_reference'), <code>{engineResource.reference}</code>])
    if (engineResource.registry) fields.push([translate('docker.registry_auth'), <code>{engineResource.registry}</code>])
    if (engineResource.identity) fields.push([translate('docker.resource_identity'), <code>{engineResource.identity}</code>])
    if (plan.action.endsWith('-network')) fields.push([translate('docker.network_mode'),
      engineResource.internal ? translate('docker.network_internal') : translate('docker.network_bridge')])
  }
  if (firewall) fields.push(...firewallPlanFields(firewall))
  const projectRelease = plan.kind === 'site-project-release' && readProjectReleaseManifest(plan.manifest)
  if (projectRelease) fields.push(...projectReleaseFields(projectRelease))
  const compose = plan.kind === 'compose' && readComposeCatalogManifest(plan.manifest)
  const composeVolume = plan.kind === 'compose-volume' && readComposeVolumeCatalogManifest(plan.manifest)
  if (composeVolume) {
    fields.push(
      [translate('delivery.site_target'), composeVolume.target.runtime === 'docker' ? 'Docker' : 'Podman'],
      [translate('delivery.compose_volume_name'), <code>{composeVolume.name}</code>],
      [translate('delivery.compose_volume_engine'), <code>{composeVolume.engine_sha256}</code>],
    )
  }
  if (compose) {
    fields.push(
      [translate('delivery.site_target'), siteTemplateLabel(compose.target.template) + ' · ' + (compose.target.runtime === 'docker' ? 'Docker' : 'Podman')],
      [translate('delivery.compose_volume_engine'), <code>{compose.resolved.engine_sha256}</code>],
      [translate('pod.release_version'), compose.target.version],
      [translate('delivery.compose_catalog_loopback'), <code>127.0.0.1:{compose.target.loopback_port}</code>],
      [translate('delivery.compose_catalog_current'), compose.current_config_sha256 ?
        <code>{compose.current_config_sha256}</code> : translate('delivery.compose_catalog_uninstalled')],
      [translate('delivery.compose_catalog_images'), <ul>{compose.images.map(({ service, reference }) =>
        <li key={service}>
          <bdi>{service}</bdi> <code>{reference}</code>
          {compose.pull_images?.includes(service) && <> <small>{translate('delivery.compose_catalog_pull_after_approval')}</small></>}
        </li>)}</ul>],
    )
    if (compose.readiness_version && compose.target.action !== 'stop') {
      fields.push([translate('delivery.compose_readiness_version'), <code>{compose.readiness_version}</code>])
    }
    if (compose.external_volumes?.length) fields.push([translate('delivery.compose_catalog_volumes'),
      <ul>{compose.external_volumes.map((name) => <li key={name}><bdi>{name}</bdi></li>)}</ul>])
  }
  const nativeLNMP = plan.kind === 'site-native-lnmp-release' && readNativeLNMPApproval(plan.manifest)
  if (nativeLNMP) {
    fields.push([translate('delivery.lnmp_mode'), nativeLNMPModeLabel(nativeLNMP.mode)])
    if (nativeLNMP.require_readiness_evidence) {
      fields.push([translate('native_lnmp_receipt.verification'), translate('native_lnmp_receipt.readiness_required')])
    }
    if (nativeLNMP.require_withdrawal_evidence) {
      fields.push([translate('native_lnmp_receipt.withdrawal'), translate('native_lnmp_receipt.withdrawal_required')])
    }
    fields.push([translate('delivery.lnmp_host'), <code>{nativeLNMP.host_sha256}</code>])
    if (nativeLNMP.current_version) fields.push([translate('delivery.lnmp_previous'), nativeLNMP.current_version])
    if (nativeLNMP.current_sha256) fields.push([translate('delivery.lnmp_previous_sha'), <code>{nativeLNMP.current_sha256}</code>])
    if (nativeLNMP.config_diff) fields.push([
      translate('native_lnmp_diff.title'), <NativeLNMPConfigChanges changes={nativeLNMP.config_diff} />,
    ])
  }
  const gatewayRelease = plan.kind === 'site-gateway' && (plan.action === 'apply' || plan.action === 'adopt') && readGatewayReleasePlan(plan.manifest)
  if (gatewayRelease) fields.push(...gatewayReleaseFields(gatewayRelease))
  if (plan.kind === 'site-native-lnmp-reclaim-cancel') fields.push(
    [translate('delivery.native_reclaim_original_operation'), <bdi>{plan.resource}</bdi>],
    [translate('delivery.native_reclaim_original_approval'), <code>{plan.artifact_sha256}</code>],
    [translate('delivery.recovery_point'), <><bdi>{plan.source}</bdi> <code>{plan.generation}</code></>],
  )
  const retirement = plan.kind === 'site-gateway' && plan.action === 'retire' && readGatewayRetirement(plan.manifest)
  if (retirement) fields.push(
    [translate('delivery.retirement_application'), <><bdi>{retirement.application}</bdi> <code>{retirement.release}</code></>],
    [translate('delivery.retirement_domains'), <ul>{retirement.domains.map((domain) => <li key={domain}><bdi>{domain}</bdi></li>)}</ul>],
    [translate('delivery.recovery_point'), <><bdi>{retirement.recovery_point}</bdi> <code>{retirement.recovery_sha256}</code></>],
    [translate('delivery.retirement_protect_until'), <time dateTime={retirement.protect_until}>{dateText(retirement.protect_until)}</time>],
    [translate('delivery.retirement_runtime'), retirement.native_reclaim_tree_sha256 ?
      translate('delivery.retirement_reclaim_native') : retirement.native_invocation_sha256 ?
      translate('delivery.retirement_keep_native') : retirement.reclaim_runtime ?
      translate('delivery.retirement_reclaim_runtime') : translate('delivery.retirement_keep_runtime')],
  )
  const certificate = plan.kind === 'site-certificate-bind' && readGatewayCertificateManifest(plan.manifest)
  if (certificate) {
    fields.push(
      [translate('certificates.gateway_version_label'), certificate.gateway_version],
      [translate('certificates.fingerprint'), <code>{certificate.leaf_sha256}</code>],
      [translate('certificates.expires_at'), <time dateTime={certificate.expires_at}>{dateText(certificate.expires_at)}</time>],
    )
    if (certificate.self_signed) fields.push([translate('certificates.issuer_label'), translate('certificates.self_signed_trust')])
    if (certificate.tls_ingress) fields.push([translate('certificates.activation_label'), translate('certificates.ingress_activation')])
    if (certificate.previous_leaf_sha256) fields.push([translate('certificates.previous_fingerprint'), <code>{certificate.previous_leaf_sha256}</code>])
  }
  const generation = plan.kind === 'site-certificate-bind' && plan.action === 'generate' && readGatewaySelfSignedManifest(plan.manifest)
  if (generation) fields.push(
    [translate('certificates.gateway_version_label'), generation.gateway_version],
    [translate('certificate_generation.days'), generation.valid_days],
    [translate('certificates.issuer_label'), translate('certificates.self_signed_trust')],
    [translate('certificates.activation_label'), translate('certificate_generation.activation')],
  )
  const acme = plan.kind === 'site-certificate-bind' && plan.action === 'automate' && readGatewayACMEManifest(plan.manifest)
  if (acme) fields.push(
    [translate('certificates.gateway_version_label'), acme.gateway_version],
    [translate('certificates.acme_authority'), <bdi>{acme.issuer_origin}</bdi>],
    [translate('certificates.acme_challenge'), acme.challenge.toUpperCase()],
  )
  if (acme && acme.previous_account_version) fields.push(
    [translate('certificate_rotation.previous'), <code>{acme.previous_account_version}</code>],
    [translate('certificates.activation_label'), translate('certificate_rotation.activation')],
  )
  if (acme && acme.dns_provider) fields.push([translate('certificates.acme_dns_provider'), <bdi>{acme.dns_provider}</bdi>])
  if (acme && acme.tls_ingress) fields.push([translate('certificates.activation_label'), translate('certificates.acme_ingress_activation')])
  const mysqlACL = plan.kind === 'site-mysql-database-acl' && readMySQLACLBinding(plan.manifest)
  if (mysqlACL) {
    fields.push([translate('mysql_inventory.privileges'), mysqlACL.privilege])
    if (mysqlACL.object_kind) fields.push([translate('mysql_inventory.object_name'),
      translate('mysql_inventory.acl_object_scope', mysqlObjectKindLabel(mysqlACL.object_kind),
        [mysqlACL.object, mysqlACL.column].filter(Boolean).join('.'))])
  }
  if (plan.source && plan.kind !== 'site-kiri') fields.push([plan.kind === 'site-mysql-database-acl' ? translate('mysql_inventory.grantee')
    : plan.kind === 'site-mysql-database' ? translate('mysql_inventory.collation')
    : plan.kind === 'site-systemd' ? translate('host_service.unit')
    : plan.kind === 'site-mount' ? translate('host_storage.number')
    : plan.kind === 'site-postgres-membership' ? translate('postgres_access.member')
    : plan.kind === 'site-postgres-database-acl' ? translate('postgres_access.grantee') : translate('workspace_files.copy_source'),
    <bdi>{plan.source}</bdi>])
  const volumeGroupAction = plan.kind === 'site-mount' && isVolumeGroupAction(plan.action)
  const groupManifest = volumeGroupAction && readVolumeGroupManifest(plan.manifest)
  if (groupManifest) fields.push(
    [translate('host_storage.vg_device_count'), groupManifest.device_count],
    [translate('host_storage.lvm_member_capacity'), formatHostMetric(groupManifest.device_bytes, 'bytes')],
    [translate('host_storage.vg_extent_size'), formatHostMetric(groupManifest.extent_bytes, 'bytes')],
  )
  const thinVolume = plan.kind === 'site-mount' && plan.action === 'create-thin-volume' && readThinVolumeManifest(plan.manifest)
  if (thinVolume) fields.push(
    [translate('host_storage.thin_volume'), <bdi>{thinVolume.name}</bdi>],
    [translate('host_storage.thin_pool'), <bdi>{thinVolume.pool}</bdi>],
    [translate('host_storage.thin_capacity'), formatHostMetric(thinVolume.size_bytes, 'bytes')],
  )
  const thinPoolGrowth = plan.kind === 'site-mount' && plan.action === 'grow-thin-pool' && readThinPoolGrowthManifest(plan.manifest)
  if (thinPoolGrowth) fields.push(
    [translate('host_storage.thin_pool'), <bdi>{thinPoolGrowth.pool}</bdi>],
    [translate('host_storage.thin_pool_data'), translate('host_storage.thin_pool_capacity_change',
      formatHostMetric(thinPoolGrowth.data_before_bytes, 'bytes'), formatHostMetric(thinPoolGrowth.data_target_bytes, 'bytes'))],
    [translate('host_storage.thin_pool_metadata'), translate('host_storage.thin_pool_capacity_change',
      formatHostMetric(thinPoolGrowth.metadata_before_bytes, 'bytes'), formatHostMetric(thinPoolGrowth.metadata_target_bytes, 'bytes'))],
  )
  const thinPoolCreate = plan.kind === 'site-mount' && plan.action === 'create-thin-pool' && readThinPoolCreateManifest(plan.manifest)
  if (thinPoolCreate) fields.push(
    [translate('host_storage.thin_pool'), <bdi>{thinPoolCreate.pool}</bdi>],
    [translate('host_storage.thin_pool_data'), formatHostMetric(thinPoolCreate.data_bytes, 'bytes')],
    [translate('host_storage.thin_pool_metadata'), formatHostMetric(thinPoolCreate.metadata_bytes, 'bytes')],
    [translate('host_storage.thin_pool_chunk'), formatHostMetric(thinPoolCreate.chunk_bytes, 'bytes')],
  )
  const thinPoolRetire = plan.kind === 'site-mount' && plan.action === 'retire-thin-pool' && readThinPoolRetireManifest(plan.manifest)
  if (thinPoolRetire) fields.push(
    [translate('host_storage.thin_pool'), <bdi>{thinPoolRetire.pool} ({thinPoolRetire.uuid})</bdi>],
    [translate('host_storage.thin_pool_data'), formatHostMetric(thinPoolRetire.data_bytes, 'bytes')],
    [translate('host_storage.thin_pool_metadata'), formatHostMetric(thinPoolRetire.metadata_bytes, 'bytes')],
  )
  const thinSnapshot = plan.kind === 'site-mount' &&
    (plan.action === 'create-thin-snapshot' || plan.action === 'restore-thin-snapshot') && readThinSnapshotManifest(plan.manifest)
  if (thinSnapshot) fields.push(
    [thinSnapshot.restore ? translate('host_storage.thin_restore_target') : translate('host_storage.thin_snapshot'), <bdi>{thinSnapshot.name}</bdi>],
    [thinSnapshot.restore ? translate('host_storage.thin_restore_source') : translate('host_storage.thin_snapshot_origin'), <bdi>{thinSnapshot.origin} ({thinSnapshot.origin_uuid})</bdi>],
    [translate('host_storage.thin_pool'), <bdi>{thinSnapshot.pool}</bdi>],
    [translate('host_storage.thin_capacity'), formatHostMetric(thinSnapshot.size_bytes, 'bytes')],
  )
  const snapshotRetirement = plan.kind === 'site-mount' && plan.action === 'retire-thin-snapshot' && readThinSnapshotRetireManifest(plan.manifest)
  if (snapshotRetirement) fields.push(
    [translate('host_storage.thin_snapshot'), <bdi>{snapshotRetirement.name} ({snapshotRetirement.uuid})</bdi>],
    [translate('host_storage.thin_pool'), <bdi>{snapshotRetirement.pool}</bdi>],
    [translate('host_storage.snapshot_retain_until'), <time dateTime={snapshotRetirement.retain_until}>{dateText(snapshotRetirement.retain_until)}</time>],
    [translate('host_storage.thin_capacity'), formatHostMetric(snapshotRetirement.size_bytes, 'bytes')],
  )
  const crossPoolRestore = plan.kind === 'site-mount' && plan.action === 'restore-thin-cross-pool' && readCrossPoolRestoreManifest(plan.manifest)
  if (crossPoolRestore) fields.push(
    [translate('host_storage.thin_restore_target'), <bdi>{crossPoolRestore.name}</bdi>],
    [translate('host_storage.thin_restore_source'), <bdi>{crossPoolRestore.source} ({crossPoolRestore.source_uuid})</bdi>],
    [translate('host_storage.cross_pool_source_group'), <bdi>{crossPoolRestore.source_group ?? plan.target}
      {crossPoolRestore.source_group_uuid && ` (${crossPoolRestore.source_group_uuid})`}</bdi>],
    [translate('host_storage.cross_pool_source_pool'), <bdi>{crossPoolRestore.source_pool} ({crossPoolRestore.source_pool_uuid})</bdi>],
    [translate('host_storage.cross_pool_target_pool'), <bdi>{plan.target} / {crossPoolRestore.target_pool} ({crossPoolRestore.target_pool_uuid})</bdi>],
    [translate('host_storage.thin_capacity'), formatHostMetric(crossPoolRestore.size_bytes, 'bytes')],
  )
  if (plan.kind === 'site-mount' && plan.action !== 'restore-thin-cross-pool' && plan.action !== 'retire-thin-snapshot' && plan.action !== 'restore-thin-snapshot' && plan.action !== 'create-thin-snapshot' && plan.action !== 'retire-thin-pool' && plan.action !== 'create-thin-pool' && plan.action !== 'grow-thin-pool' && plan.action !== 'create-thin-volume' && !volumeGroupAction && plan.action !== 'grow-filesystem' && !isLVMGrowth(plan.action) && !isLVMMembership(plan.action) && !isPartitionGrowth(plan.action)) fields.push([translate('host_storage.access'), plan.manifest === '{"read_only":true}'
    ? translate('host_storage.read_only') : translate('host_storage.read_write')])
  if (plan.kind === 'site-mount' && (plan.action === 'enable-mount-at-boot' || plan.action === 'disable-mount-at-boot')) {
    fields.push([translate('host_storage.boot'), translate('host_storage.boot_scope')])
  }
  const refreshPartition = plan.action === 'refresh-partition-capacity'
  const partitionGrowth = isPartitionGrowth(plan.action)
  const lvmGrowth = isLVMGrowth(plan.action)
  const physicalGrowth = plan.action === 'grow-physical-volume'
  const growth = plan.kind === 'site-mount' && (partitionGrowth || lvmGrowth || plan.action === 'grow-filesystem') &&
    readMountGrowth(plan.manifest, partitionGrowth)
  if (growth) fields.push(
    [refreshPartition ? translate('host_storage.partition_kernel_before')
      : partitionGrowth ? translate('host_storage.partition_grow_before')
      : physicalGrowth ? translate('host_storage.lvm_pv_before')
      : lvmGrowth ? translate('host_storage.lvm_growth_before') : translate('host_storage.grow_before'),
    formatHostMetric(growth.before_bytes, 'bytes')],
    [refreshPartition ? translate('host_storage.partition_gpt_target')
      : physicalGrowth ? translate('host_storage.lvm_pv_target') : translate('host_storage.grow_target'),
      formatHostMetric(growth.target_bytes, 'bytes')],
  )
  const membership = plan.kind === 'site-mount' && isLVMMembership(plan.action) && readLVMMembership(plan.manifest)
  if (membership) fields.push([translate('host_storage.lvm_member_capacity'), formatHostMetric(membership.device_bytes, 'bytes')])
  const files = plan.kind === 'workspace-archive' && plan.manifest && readArchiveManifest(plan.manifest)
  if (files) fields.push(
    [translate('workspace_files.archive_format'), workspaceArchiveFormat(plan.action === 'archive' ? plan.resource ?? '' : files[0]?.path ?? '')],
    [translate('workspace_files.archive_sources'), <ul>{files.map((file) =>
      <li key={file.path}><bdi>{file.path}</bdi> <code>{file.sha256}</code>
        {file.size !== undefined && <> <small>{formatHostMetric(file.size, 'bytes')}</small></>}
      </li>)}</ul>],
  )
  const recovery = plan.kind === 'site-recovery-drill' && plan.manifest && readRecoverySummary(plan.manifest)
  if (recovery) fields.push(
    [translate('delivery.recovery_point'), <><bdi>{recovery.point_id}</bdi> <code>{recovery.point_sha256}</code></>],
    [translate('delivery.recovery_failure_time'), <time dateTime={recovery.failure_at}>{recovery.failure_at}</time>],
    [translate('delivery.recovery_objectives'), translate('delivery.recovery_objective_values', recovery.max_rpo_ms, recovery.max_rto_ms)],
  )
  if (recovery && recovery.mode === 'native-lnmp') {
    fields.push([translate('delivery.recovery_mode'), translate('delivery.native_recovery_mode')])
  }
  if (recovery && recovery.protect_until) {
    fields.push([translate('delivery.retirement_protect_until'),
      <time dateTime={recovery.protect_until}>{dateText(recovery.protect_until)}</time>])
  }
  const pvc = plan.kind === 'site-pvc-recovery' && readPVCRecoveryPlan(plan.manifest)
  if (pvc) fields.push(
    [translate('delivery.pvc_recovery_source'), <><bdi>{pvc.source.namespace}/{pvc.source.claim}</bdi> <code>{pvc.source.uid}</code> <code>{pvc.source.cluster_uid}</code></>],
    [translate('delivery.pvc_recovery_target'), <><bdi>{pvc.target.namespace}/{pvc.target.claim}</bdi> <code>{pvc.target.uid}</code> <code>{pvc.target.cluster_uid}</code></>],
    [translate('delivery.recovery_point'), <><bdi>{pvc.backup_id}</bdi> <code>{pvc.payload_sha256}</code></>],
    [translate('delivery.recovery_data_time'), <time dateTime={pvc.recovery_point_at}>{pvc.recovery_point_at}</time>],
    [translate('delivery.recovery_failure_time'), <time dateTime={pvc.failure_at}>{pvc.failure_at}</time>],
    [translate('delivery.pvc_recovery_sample'), <><bdi>{pvc.sample}</bdi> <code>{pvc.sample_sha256}</code></>],
    [translate('delivery.recovery_objectives'), translate('delivery.recovery_objective_values', pvc.max_rpo_ms, pvc.max_rto_ms)],
  )
  const pitr = plan.kind === 'site-postgres-pitr' && readPostgresPITRPlan(plan.manifest)
  if (pitr) fields.push(
    [translate('delivery.pitr_database'), pitr.database],
    [translate('delivery.postgres_pitr_cutoff'), <time dateTime={pitr.recover_until}>{pitr.recover_until}</time>],
    [translate('delivery.recovery_failure_time'), <time dateTime={pitr.failure_at}>{pitr.failure_at}</time>],
    [translate('delivery.postgres_pitr_wal'), <code>{pitr.wal_sha256}</code>],
    [translate('delivery.recovery_row_digest'), <code>{pitr.sample_sha256}</code>],
    [translate('delivery.recovery_objectives'), translate('delivery.recovery_objective_values', pitr.max_rpo_ms, pitr.max_rto_ms)],
  )
  const mysql = plan.kind === 'site-mysql-pitr' && readMySQLPITRPlan(plan.manifest)
  if (mysql) fields.push(
    [translate('delivery.pitr_database'), mysql.database],
    [translate('delivery.mysql_pitr_stop'), <><bdi>{mysql.stop_log}</bdi> <code>{mysql.stop_position}</code></>],
    [translate('delivery.recovery_data_time'), <time dateTime={mysql.last_commit_at}>{mysql.last_commit_at}</time>],
    [translate('delivery.recovery_failure_time'), <time dateTime={mysql.failure_at}>{mysql.failure_at}</time>],
    [translate('delivery.mysql_pitr_logs'), <code>{mysql.logs_sha256}</code>],
    [translate('delivery.recovery_row_digest'), <code>{mysql.sample_sha256}</code>],
    [translate('delivery.recovery_objectives'), translate('delivery.recovery_objective_values', mysql.max_rpo_ms, mysql.max_rto_ms)],
  )
  const provision = plan.kind === 'site-native-lnmp-provision' && readNativeLNMPProvisionPlan(plan.manifest)
  if (provision) fields.push(...nativeLNMPProvisionFields(provision))
  const databaseInit = plan.kind === 'site-native-lnmp-database-init' && readNativeLNMPDatabasePlan(plan.manifest)
  if (databaseInit) fields.push(
    [translate('delivery.pitr_database'), databaseInit.database],
    [translate('delivery.lnmp_database_user'), databaseInit.user],
    [translate('delivery.runtime_host'), <code>{databaseInit.host_sha256}</code>],
    [translate('delivery.lnmp_database_target'), <code>{databaseInit.target_sha256}</code>],
  )
  const packages = plan.kind === 'site-native-lnmp-package-install' && readNativeLNMPPackagePlan(plan.manifest)
  if (packages) fields.push(...nativeLNMPPackageFields(packages))
  const runtimePreview = plan.kind === 'site-project-runtime-install' ? readRuntimeInstallPlan(plan.manifest, plan.generation) : undefined
  const runtime = runtimePreview?.intent
  if (runtimePreview?.previous_state) fields.push([translate('delivery.runtime_previous_state'),
    runtimePreview.previous_state === 'installed' ? translate('delivery.runtime_previously_installed') : translate('delivery.runtime_previously_absent')])
  if (runtime) fields.push(
    [translate('delivery.runtime_architecture'), runtime.arch],
    [translate('delivery.runtime_host'), <code>{runtime.host_sha256}</code>],
    [translate('delivery.runtime_binary'), <code>{runtime.runtime_binary}</code>],
    [translate('delivery.runtime_archive_prefix'), runtime.archive_prefix ?? '—'],
  )
  const container = plan.kind === 'site-container-lifecycle' && plan.manifest && readContainerLifecycle(plan.manifest)
  if (container) {
    fields.push(
      [translate('delivery.container_runtime'), container.runtime],
      [translate('delivery.container_image_id'), <code>{container.image_id}</code>],
      [translate('delivery.container_network'), container.network_id ? <code>{container.network_id}</code> : translate('delivery.container_network_none')],
      [translate('delivery.container_dependencies'), <code>{container.dependencies_sha256}</code>],
    )
    if (container.restart_policy) fields.push([translate('container_lifecycle.restart_policy'), containerRestartPolicyLabel(container.restart_policy)])
    if (container.limits?.cpu_millis) fields.push([translate('delivery.project_release_cpu_milli'), container.limits.cpu_millis])
    if (container.limits?.memory_mib) fields.push([translate('container_lifecycle.memory_limit'), container.limits.memory_mib])
    if (container.container_id) fields.push([translate('container_monitor.container_id'), <code>{container.container_id}</code>])
    if (container.source_status) fields.push([translate('container_lifecycle.source_status'),
      operationReceiptLabel(plan.kind, container.source_status === 'exited' ? 'stopped' : container.source_status)])
    if (container.volumes?.length) fields.push([translate('delivery.container_mounts'), <ul>{container.volumes.map((volume) =>
      <li key={volume.destination}><bdi>{volume.name} → {volume.destination}</bdi>{volume.read_only && <> <small>{translate('ui.read_only')}</small></>}</li>)}</ul>])
  }
  if (plan.resource) fields.push([(plan.kind === 'site-mysql-database' || plan.kind === 'site-mysql-database-acl') ? translate('mysql_inventory.database')
    : plan.kind === 'site-systemd' || plan.kind === 'site-process' || plan.kind === 'site-mount' ? translate('host_threshold.host')
    : plan.kind === 'site-postgres-membership' ? translate('postgres_access.granted_role')
    : plan.kind === 'site-postgres-database-acl' ? translate('postgres_access.database_acl_database')
      : plan.source && plan.kind !== 'site-kiri' ? translate('workspace_files.copy_target') : translate('delivery.plan_resource'), plan.resource])
  const postgresMembership = plan.kind === 'site-postgres-membership' && readPostgresMembershipBinding(plan.manifest)
  if (postgresMembership) fields.push([translate('postgres_access.membership_binding'), <code>{[postgresMembership.role_oid, postgresMembership.member_oid, postgresMembership.grantor_oid].join(' / ')}</code>])
  const postgresACL = plan.kind === 'site-postgres-database-acl' && readPostgresDatabaseACLBinding(plan.manifest)
  if (postgresACL) fields.push(
    [translate('postgres_access.privilege'), <code>{postgresACL.privilege}</code>],
    [translate('postgres_access.database_acl_binding'), <code>{[postgresACL.database_oid, postgresACL.owner_oid, postgresACL.role_oid, postgresACL.grantor_oid].join(' / ')}</code>],
  )
  if (postgresACL && postgresACL.object_kind) fields.push(
    [translate('postgres_access.database_acl_object'), <bdi>{[postgresACL.schema, postgresACL.object].filter(Boolean).join(' / ')} <code>({postgresACL.object_kind})</code></bdi>],
    [translate('postgres_access.database_acl_object_binding'), <code>{postgresACL.schema_oid} / {postgresACL.object_oid}</code>],
  )
  if (plan.generation) fields.push([translate('workspace_files.generation'), <code>{plan.generation}</code>])
  if (plan.kind === 'workspace-blob-upload') fields.push([translate('workspace_files.size'), plan.size ?? 0])
  if ((plan.kind === 'workspace-copy' || plan.kind === 'workspace-move' || plan.kind === 'workspace-recycle') && plan.size !== undefined) fields.push([translate('workspace_files.size'), plan.size])
  if (plan.kind === 'site-process') fields.push([translate('host_process.start_ticks'), plan.size ?? '—'])
  if (plan.origin && plan.action === 'restore') fields.push([translate('workspace_files.recycle_origin'), <code>{plan.origin}</code>])
  if (plan.kind !== 'workspace-archive') fields.push([plan.kind === 'site-process' ? 'PID' : translate('pod.release_version'), plan.version ?? '—'])
  fields.push(
    [translate('delivery.fingerprint'), <code>{plan.sha256}</code>],
    [translate('delivery.artifact_digest'), <code>{plan.artifact_sha256}</code>],
    [translate('delivery.baseline_digest'), plan.baseline_sha256 ? <code>{plan.baseline_sha256}</code> : '—'],
  )
  const keeper = plan.kind === 'site-clickhouse-keeper' && readKeeperPlan(plan.manifest)
  const cacheRecovery = plan.kind === 'site-cache-aof-restore' && readCacheAOFRestorePlan(plan.manifest)
  const chRestore = plan.kind === 'site-clickhouse-restore' && readClickHouseRestorePlan(plan.manifest)
  return <>
    <DetailFields fields={fields} />
    {compose && compose.config_diff && <ComposeConfigDiff diff={compose.config_diff} />}
    {compose && compose.uninstall && <ComposeUninstallDetails resources={compose.uninstall} />}
    {keeper && <KeeperPlanDetails plan={keeper} />}
    {cacheRecovery && <CacheAOFRestoreDetails plan={cacheRecovery} />}
    {chRestore && <ClickHouseRestoreDetails plan={chRestore} />}
    {container && plan.action === 'retire' ? <p>{translate('delivery.container_retire_preserves_volumes')}</p> : impact && <p>{impact}</p>}
  </>
}
