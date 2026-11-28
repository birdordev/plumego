import { translate } from '../../../../shared/i18n/runtime'
import { useRef } from 'react'
import { DetailForm } from '../../../../shared/detail/DetailForm'
import { formText } from '../../../../shared/detail/form-values'
import { requestRecovery } from './api'
import { evidenceSchema, type Reclaim } from './schema'

type Props = { stamp: number; project: string; reclaim: Reclaim; systemID: string; onSaved: (value: Reclaim) => void }

export function RecoveryRequestForm({ project, reclaim, systemID, stamp, onSaved }: Props) {
  const attempt = useRef<{ evidence: string; id: string } | null>(null)
  async function submit(data: FormData) {
    const parsed = evidenceSchema.safeParse({
      isolation_sha256: formText(data, 'isolation').trim().toLowerCase(),
      evidence_sha256: formText(data, 'evidence').trim().toLowerCase(),
    })
    if (!parsed.success) throw new Error(translate('ui.please_complete_a_valid_summary_of_sha_256_for_both_certificates'))
    const evidence = JSON.stringify(parsed.data)
    if (attempt.current?.evidence !== evidence) attempt.current = { evidence, id: crypto.randomUUID() }
    return requestRecovery(project, reclaim.id, systemID, attempt.current.id, parsed.data)
  }

  return <details>
    <summary>{translate('ui.request_for_reinstatement_when_cleanup_service_is_offline')}</summary>
    <DetailForm stamp={stamp} submitLabel={translate('ui.request_for_reinstatement_of_registration')} onSubmit={submit} onSaved={onSaved}>
      <p>{translate('ui.please_first_disable_the_authorization_of_the_old_service_and_obt')}</p>
      <label>{translate('ui.fencing_evidence_sha_256')}<input name="isolation" required maxLength={64} spellCheck={false} autoComplete="off" /></label>
      <label>{translate('ui.clean_up_certificate_sha_256')}<input name="evidence" required maxLength={64} spellCheck={false} autoComplete="off" /></label>
    </DetailForm>
  </details>
}
