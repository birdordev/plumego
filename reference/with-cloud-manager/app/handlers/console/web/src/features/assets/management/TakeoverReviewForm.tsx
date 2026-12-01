import { DetailForm } from '../../../shared/detail/DetailForm'
import { translate } from '../../../shared/i18n/runtime'
import { reviewTakeover, type Takeover } from './takeover-api'

export function TakeoverReviewForm({ path, stamp, signal, id, onSaved, refresh }: {
  path: string; stamp: number; signal: AbortSignal; id: string
  onSaved: (takeover: Takeover) => void; refresh?: () => Promise<void>
}) {
  return <DetailForm key={id} stamp={stamp}
    submitLabel={translate('ui.management_takeover_review')} onSaved={onSaved}
    onSubmit={async (form) => {
      const decision = form.get('decision')
      if (decision !== 'approve' && decision !== 'reject') throw new Error(translate('ui.management_takeover_choose'))
      const result = await reviewTakeover(path, id, decision, signal)
      if (result.status === 'approved') await refresh?.()
      return result
    }}>
    <label>{translate('ui.approval')}<select name="decision" required defaultValue="">
      <option value="" disabled>{translate('ui.management_takeover_choose')}</option>
      <option value="approve">{translate('ui.approve')}</option>
      <option value="reject">{translate('ui.management_takeover_reject')}</option>
    </select></label>
  </DetailForm>
}
