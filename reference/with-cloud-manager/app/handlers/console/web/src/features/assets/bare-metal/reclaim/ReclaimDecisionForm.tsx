import { translate } from '../../../../shared/i18n/runtime'
import { DetailForm } from '../../../../shared/detail/DetailForm'
import { formText } from '../../../../shared/detail/form-values'
import { decisionSchema, type Decision, type Reclaim } from './schema'

type Props = { stamp: number; label: string; canApprove: boolean; submit: (decision: Decision) => Promise<Reclaim>; onSaved: (value: Reclaim) => void }

export function ReclaimDecisionForm({ stamp, label, canApprove, submit, onSaved }: Props) {
  async function decide(data: FormData) {
    const parsed = decisionSchema.safeParse(formText(data, 'decision'))
    if (!parsed.success || (!canApprove && parsed.data === 'approve')) throw new Error(translate('ui.please_select_a_valid_approval_decision'))
    return submit(parsed.data)
  }

  return <DetailForm stamp={stamp} submitLabel={label} onSubmit={decide} onSaved={onSaved}>
    <label>{translate('ui.approval_decision')}<select name="decision" required defaultValue="">
      <option value="">{translate('ui.please_choose')}</option>
      {canApprove ? <option value="approve">{translate('ui.approve')}</option> : null}
      <option value="reject">{translate('ui.reject')}</option>
    </select></label>
  </DetailForm>
}
