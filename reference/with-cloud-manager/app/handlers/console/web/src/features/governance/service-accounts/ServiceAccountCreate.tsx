import { translate } from '../../../shared/i18n/runtime'
import { SelectField } from '../../../shared/components/SelectField'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { closeDetail, openDetail } from '../../../shared/detail/store'
import { roleOptions } from '../members/roles'
import { createServiceAccount, serviceAccountInput } from './api'

export function openServiceAccountCreate(target: string, refresh: () => void) {
  openDetail(translate('ui.register_service_account'), (stamp, signal) => <DetailForm stamp={stamp} submitLabel={translate('ui.register_account')} onSubmit={(form) => {
    const input = serviceAccountInput.safeParse({ principal: form.get('principal'), role: form.get('role') })
    if (!input.success) throw new Error(translate('ui.enter_a_valid_service_account_id_and_role_start_with_a_letter_or'))
    return createServiceAccount(target, input.data, signal)
  }} onSaved={() => {
    closeDetail()
    refresh()
  }}>
    <label>{translate('ui.service_account_id')}<input name="principal" maxLength={128} required /></label>
    <SelectField label={translate('ui.project_role')} name="role" options={roleOptions} initialValue="viewer" />
  </DetailForm>)
}
