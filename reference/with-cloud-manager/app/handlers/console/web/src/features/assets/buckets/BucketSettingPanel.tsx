import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { bucketEncryptionLabels, bucketVersioningLabels } from '../../../shared/display/bucket-settings'
import { timestamp } from '../../../shared/display/time'
import { request } from '../../session/client'
import { EncryptionEnableForm, VersioningChangeForm, type BucketWriteTarget } from './BucketSettingForm'
import { bucketEncryptionSchema, bucketVersioningSchema } from './schema'

type Snapshot = { state: string; observedAt: string } & (
  | { setting: 'versioning'; value: keyof typeof bucketVersioningLabels }
  | { setting: 'encryption'; value: keyof typeof bucketEncryptionLabels }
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
}

type Props = { target: string; name: string; signal: AbortSignal; setting: keyof typeof readers; mutation?: BucketWriteTarget; stamp: number }
const headings = { versioning: translate('ui.version_control'), encryption: translate('ui.default_encryption') }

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
  if (result.state === 'loading') return <p role="status">{translate('ui.reading')}{heading}{translate('ui.status_253e210f')}</p>
  if (result.state === 'error') {
    if (result.error instanceof ConsoleRequestError && result.error.status === 404) {
      return <p role="status">{translate('ui.no_currently_available')}{heading}{translate('ui.observation')}</p>
    }
    return <p role="alert">{requestErrorMessage(result.error)}</p>
  }
  return <>
    <DetailFields fields={[
      [translate('ui.object_barrel'), name], [heading, result.data.state], [translate('ui.observation_time'), timestamp(result.data.observedAt)],
    ]} />
    {mutation && result.data.setting === 'versioning' &&
      <VersioningChangeForm mutation={mutation} current={result.data.value} stamp={stamp} />}
    {mutation && result.data.setting === 'encryption' && result.data.value === 'unconfigured' &&
      <EncryptionEnableForm mutation={mutation} stamp={stamp} />}
  </>
}
