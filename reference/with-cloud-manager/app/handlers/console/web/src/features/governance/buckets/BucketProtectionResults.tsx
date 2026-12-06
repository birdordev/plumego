import { translate } from '@/shared/i18n/runtime'
import type { ComponentProps } from 'react'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { MetricStrip } from '@/shared/components/MetricStrip'
import { bucketACLLabels, bucketEncryptionLabels, bucketLifecycleLabels, bucketPublicAccessBlockLabels,
  bucketReplicationLabels, bucketRetentionLabels, bucketVersioningLabels } from '@/shared/display/bucket-settings'
import { timestamp } from '@/shared/display/time'
import type { BucketProtectionReport } from './api'
import { Observation } from './Observation'

const providerLabels = { 'tencent-cvm': translate('ui.quest_clouds_cos'), 'alibaba-ecs': translate('ui.aliyun_oss'), 'huawei-ecs': translate('ui.obs') }

export type BucketAssetLink = (bucket: { id: string; account: string }) => Pick<ComponentProps<'a'>, 'href' | 'onClick'>

export function BucketProtectionResults({ report, assetLink }: { report: BucketProtectionReport; assetLink: BucketAssetLink }) {
  const { summary, items } = report
  return <>
    <section aria-label={translate('ui.summary_of_protection_of_the_object_drums')}>
      <MetricStrip values={[
        [translate('ui.visible_object_barrel'), summary.total], [translate('ui.asset_inventory_pending_confirmation'), summary.inventory_unavailable],
        [translate('ui.clear_unconfigured_default_encryption'), summary.encryption.flagged], [translate('ui.version_control_not_enabled'), summary.versioning.flagged],
        [translate('ui.bucket_acl_public'), summary.acl?.flagged ?? '—'],
        [translate('ui.bucket_public_access_block_incomplete'), summary.public_access_block?.flagged ?? '—'],
        [translate('ui.bucket_protection_replication_not_active'), summary.replication?.flagged ?? '—'],
        [translate('ui.bucket_protection_lifecycle_expiration_configured'), summary.lifecycle?.flagged ?? '—'],
        [translate('ui.bucket_protection_retention_flagged'), summary.retention?.flagged ?? '—'],
      ]} />
      <p className="minor">{translate('ui.governance_statistics_timestamp', timestamp(report.as_of))}</p>
      <p className="minor">{translate('ui.bucket_acl_scope')}</p>
      <p className="minor">{translate('ui.bucket_public_access_block_scope')}</p>
      <ConsoleTable columns={[translate('ui.observations_6a5f8db0'), translate('ui.active'), translate('ui.expiry'), translate('ui.not_available_for_effective_observations'), translate('ui.bucket_public_access_block_not_applicable')]} rows={[
        { key: 'encryption', cells: [translate('ui.default_encryption'), summary.encryption.fresh, summary.encryption.stale, summary.encryption.unobserved, '—'] },
        { key: 'versioning', cells: [translate('ui.version_control'), summary.versioning.fresh, summary.versioning.stale, summary.versioning.unobserved, '—'] },
        { key: 'acl', cells: [translate('ui.bucket_acl_title'), summary.acl?.fresh ?? 0, summary.acl?.stale ?? 0, summary.acl?.unobserved ?? summary.total, '—'] },
        { key: 'public-access-block', cells: [translate('ui.bucket_public_access_block_title'), summary.public_access_block?.fresh ?? '—',
          summary.public_access_block?.stale ?? '—', summary.public_access_block?.unobserved ?? '—', summary.public_access_block?.not_applicable ?? '—'] },
        ...([
          ['replication', translate('ui.bucket_replication_title'), summary.replication],
          ['lifecycle', translate('ui.bucket_lifecycle_title'), summary.lifecycle],
          ['retention', translate('ui.bucket_retention_title'), summary.retention],
        ] as const).map(([key, label, counts]) => ({ key, cells: [label, counts?.fresh ?? '—', counts?.stale ?? '—', counts?.unobserved ?? '—', '—'] })),
      ]} />
    </section>
    <section aria-label={translate('ui.object_barrel_protection_detail')}>
      <ConsoleTable columns={[translate('ui.object_barrel'), translate('ui.cloud_provider'), translate('ui.account'), translate('ui.actual_geographical_area'),
        translate('ui.asset_inventory'), translate('ui.default_encryption'), translate('ui.version_control'), translate('ui.bucket_acl_title'),
        translate('ui.bucket_public_access_block_title'), translate('ui.bucket_replication_title'), translate('ui.bucket_lifecycle_title'), translate('ui.bucket_retention_title')]}
        rows={items.map((item) => ({
          key: item.account + '/' + item.id,
          cells: [<a {...assetLink(item)}>{item.name}</a>, providerLabels[item.provider], item.account, item.location,
            item.inventory_available ? translate('ui.available') : translate('ui.pending_confirmation'),
            <Observation observation={item.encryption} labels={bucketEncryptionLabels} />,
            <Observation observation={item.versioning} labels={bucketVersioningLabels} />,
            <Observation observation={item.acl ?? { status: 'unobserved' }} labels={bucketACLLabels} />,
            <Observation observation={item.public_access_block ?? { status: 'unobserved' }} labels={bucketPublicAccessBlockLabels} />,
            <Observation observation={item.replication} labels={bucketReplicationLabels} />,
            <>
              <Observation observation={item.lifecycle} labels={bucketLifecycleLabels} />
              {item.lifecycle && item.lifecycle.status !== 'unobserved' && item.lifecycle.expiration_configured &&
                <span className="minor">{translate('ui.bucket_protection_lifecycle_expiration_configured')}</span>}
            </>,
            <Observation observation={item.retention} labels={bucketRetentionLabels} />],
        }))} />
    </section>
  </>
}
