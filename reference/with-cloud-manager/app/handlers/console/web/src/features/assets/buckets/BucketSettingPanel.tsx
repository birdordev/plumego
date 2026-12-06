import { translate } from '@/shared/i18n/runtime'
import { useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { DetailFields } from '@/shared/components/DetailFields'
import { bucketACLLabels, bucketEncryptionLabels, bucketLifecycleLabels, bucketPublicAccessBlockLabels,
  bucketReplicationLabels, bucketRetentionLabels, bucketVersioningLabels } from '@/shared/display/bucket-settings'
import { timestamp } from '@/shared/display/time'
import { request } from '@/features/session/client'
import { BucketLifecycleFields } from './lifecycle/BucketLifecycleFields'
import { readBucketLifecycle, type BucketLifecycleSummary } from './lifecycle/schema'
import { BucketRetentionFields } from './retention/BucketRetentionFields'
import { readBucketRetention, type BucketRetention } from './retention/schema'
import { EncryptionEnableForm, PublicAccessBlockEnableForm, VersioningChangeForm, type BucketWriteTarget } from './BucketSettingForm'
import { bucketACLSchema, bucketEncryptionSchema, bucketPublicAccessBlockSchema, bucketReplicationSchema, bucketVersioningSchema } from './schema'

type Snapshot = { state: string; observedAt: string } & (
  | { setting: 'versioning'; value: keyof typeof bucketVersioningLabels }
  | { setting: 'encryption'; value: keyof typeof bucketEncryptionLabels }
  | { setting: 'public-access-block'; value: keyof typeof bucketPublicAccessBlockLabels }
  | { setting: 'lifecycle'; summary: BucketLifecycleSummary }
  | { setting: 'retention'; retention: BucketRetention }
  | { setting: 'acl' | 'replication' }
)

const readers = {
  versioning: async (target: string, signal: AbortSignal): Promise<Snapshot> => {
    const snapshot = await request(target, { signal }, bucketVersioningSchema)
    return { state: bucketVersioningLabels[snapshot.state], observedAt: snapshot.observed_at, setting: 'versioning', value: snapshot.state }
  },
  encryption: async (target: string, signal: AbortSignal): Promise<Snapshot> => {
    const snapshot = await request(target, { signal }, bucketEncryptionSchema)
    return { state: bucketEncryptionLabels[snapshot.state], observedAt: snapshot.observed_at, setting: 'encryption', value: snapshot.state }
  },
  acl: async (target: string, signal: AbortSignal): Promise<Snapshot> => {
    const snapshot = await request(target, { signal }, bucketACLSchema)
    return { state: bucketACLLabels[snapshot.state], observedAt: snapshot.observed_at, setting: 'acl' }
  },
  retention: async (target: string, signal: AbortSignal): Promise<Snapshot> => {
    const snapshot = await readBucketRetention(target, signal)
    return { state: bucketRetentionLabels[snapshot.retention.state], observedAt: snapshot.observed_at, setting: 'retention', retention: snapshot.retention }
  },
  lifecycle: async (target: string, signal: AbortSignal): Promise<Snapshot> => {
    const snapshot = await readBucketLifecycle(target, signal)
    return { state: bucketLifecycleLabels[snapshot.summary.status], observedAt: snapshot.observed_at, setting: 'lifecycle', summary: snapshot.summary }
  },
  replication: async (target: string, signal: AbortSignal): Promise<Snapshot> => {
    const snapshot = await request(target, { signal }, bucketReplicationSchema)
    return { state: bucketReplicationLabels[snapshot.state], observedAt: snapshot.observed_at, setting: 'replication' }
  },
  'public-access-block': async (target: string, signal: AbortSignal): Promise<Snapshot> => {
    const snapshot = await request(target, { signal }, bucketPublicAccessBlockSchema)
    return { state: bucketPublicAccessBlockLabels[snapshot.state], observedAt: snapshot.observed_at, setting: 'public-access-block', value: snapshot.state }
  },
}

export type BucketSetting = keyof typeof readers

type Props = { target: string; name: string; signal: AbortSignal; setting: BucketSetting; mutation?: BucketWriteTarget; stamp: number }
const headings = { versioning: translate('ui.version_control'), encryption: translate('ui.default_encryption'), acl: translate('ui.bucket_acl_title'),
  retention: translate('ui.bucket_retention_title'),
  lifecycle: translate('ui.bucket_lifecycle_title'),
  replication: translate('ui.bucket_replication_title'),
  'public-access-block': translate('ui.bucket_public_access_block_title'),
}

export default function BucketSettingPanel(props: Props) {
  const [reload, setReload] = useState(0)
  return <>
    <BucketSettingSnapshot key={reload} {...props} />
    <button type="button" onClick={() => setReload((value) => value + 1)}>{translate('ui.reread_the_observations')}</button>
  </>
}

function BucketSettingSnapshot({ target, name, setting, signal, mutation, stamp }: Props) {
  const result = useResourceRead<Snapshot>(target, readers[setting], signal)
  const heading = headings[setting]
  if (result.state === 'loading') return <p role="status">{translate('ui.bucket_setting_loading', heading)}</p>
  if (result.state === 'error') {
    if (result.error instanceof ConsoleRequestError && result.error.status === 404) {
      return <p role="status">{translate('ui.bucket_setting_unavailable', heading)}</p>
    }
    return <p role="alert">{requestErrorMessage(result.error)}</p>
  }
  return <>
    <DetailFields fields={[
      [translate('ui.object_barrel'), name], [heading, result.data.state], [translate('ui.observation_time'), timestamp(result.data.observedAt)],
    ]} />
    {result.data.setting === 'retention' && <BucketRetentionFields retention={result.data.retention} />}
    {result.data.setting === 'lifecycle' && <BucketLifecycleFields summary={result.data.summary} />}
    {mutation && result.data.setting === 'versioning' &&
      <VersioningChangeForm mutation={mutation} current={result.data.value} stamp={stamp} />}
    {mutation && result.data.setting === 'encryption' && result.data.value === 'unconfigured' &&
      <EncryptionEnableForm mutation={mutation} stamp={stamp} />}
    {mutation && result.data.setting === 'public-access-block' &&
      (result.data.value === 'disabled' || (result.data.value === 'partial' && mutation.provider === 'huawei-ecs')) &&
      <PublicAccessBlockEnableForm mutation={mutation} current={result.data.value} stamp={stamp} />}
  </>
}
