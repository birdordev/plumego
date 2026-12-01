import { useState } from 'react'
import { z } from 'zod'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { translate } from '../../../shared/i18n/runtime'
import { request } from '../../session/client'

const editable = z.enum(['observe', 'platform', 'external'])
const modeSchema = z.union([z.literal('account'), editable])
const revision = z.string().regex(/^(0|[1-9][0-9]{0,18})$/)
const schema = z.object({ mode: modeSchema, revision, ownership_revision: revision })
type Management = z.infer<typeof schema>

const labels: Record<z.infer<typeof modeSchema>, string> = {
  account: translate('ui.instance_power_mode_account'),
  observe: translate('ui.instance_power_mode_observe'),
  platform: translate('ui.instance_power_mode_platform'),
  external: translate('ui.instance_power_mode_external'),
}

function readManagement(target: string, signal: AbortSignal) {
  return request(target, { signal }, schema)
}

export default function VolumeManagementPanel({ target, stamp, signal, admin }: {
  target: string; stamp: number; signal: AbortSignal; admin: boolean
}) {
  const [saved, setSaved] = useState<Management>()
  const initial = useResourceRead(target, readManagement, signal)
  if (initial.state === 'loading') return <p role="status">{translate('ui.loading_page')}</p>
  if (initial.state === 'error') return <p role="alert">{requestErrorMessage(initial.error)}</p>
  const value = saved ?? initial.data
  return <>
    <DetailFields fields={[
      [translate('ui.volume_management'), labels[value.mode]],
      [translate('ui.version_5f76b2bf'), value.revision],
    ]} />
    <p>{translate('ui.volume_management_help')}</p>
    {admin && <DetailForm key={value.revision} stamp={stamp} submitLabel={translate('ui.volume_management_save')}
      onSaved={setSaved} onSubmit={(form) => {
        const parsed = editable.safeParse(form.get('mode'))
        if (!parsed.success) throw new Error(translate('ui.volume_management_invalid'))
        return request(target, { method: 'PUT', match: value.revision, signal,
          body: JSON.stringify({ mode: parsed.data, ownership_revision: value.ownership_revision }),
        }, schema)
      }}>
      <label>{translate('ui.volume_management')}<select name="mode" defaultValue={value.mode}>
        {value.mode === 'account' && <option value="account" disabled>{labels.account}</option>}
        {editable.options.map((mode) => <option key={mode} value={mode}>{labels[mode]}</option>)}
      </select></label>
    </DetailForm>}
  </>
}
