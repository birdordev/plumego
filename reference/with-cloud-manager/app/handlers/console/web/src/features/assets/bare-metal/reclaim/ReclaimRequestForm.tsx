import { translate } from '../../../../shared/i18n/runtime'
import { useRef } from 'react'
import { DetailForm } from '../../../../shared/detail/DetailForm'
import { formText } from '../../../../shared/detail/form-values'
import type { Asset } from '../../types'
import { createReclaim } from './api'
import { operationID, type Reclaim } from './schema'

type Props = { project: string; asset: Asset; stamp: number; onSaved: (value: Reclaim) => void }

export function ReclaimRequestForm({ project, asset, stamp, onSaved }: Props) {
  const attempt = useRef<{ sanitizer: string; key: string } | null>(null)

  async function submit(data: FormData) {
    const sanitizer = operationID.safeParse(formText(data, 'sanitizer').trim())
    if (!sanitizer.success) throw new Error(translate('ui.please_fill_in_the_id_of_the_active_clearing_service'))
    if (attempt.current?.sanitizer !== sanitizer.data) {
      attempt.current = { sanitizer: sanitizer.data, key: crypto.randomUUID() }
    }
    return createReclaim(project, asset, sanitizer.data, attempt.current.key)
  }

  return <DetailForm stamp={stamp} submitLabel={translate('ui.request_for_recycling')} onSubmit={submit} onSaved={onSaved}>
    <p>{translate('ui.after_acceptance_power_and_pxe_changes_are_locked_while_the_reque')}</p>
    <label>{translate('ui.clear_service_main_id')}<input name="sanitizer" required maxLength={128} autoComplete="off" /></label>
  </DetailForm>
}
