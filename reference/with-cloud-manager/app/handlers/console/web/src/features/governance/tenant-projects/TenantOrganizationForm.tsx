import { ConsoleRequestError } from '../../../shared/api/requests'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { closeDetail, openDetail } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'
import { identifier } from './api'
import { organizationInput, setOrganization, type TenantOrganization } from './organization-api'

export function openOrganizationForm(target: string, unit: TenantOrganization | undefined, refresh: () => void) {
  const title = unit ? translate('ui.edit_tenant_organization') : translate('ui.create_tenant_organization')
  openDetail(title, (stamp, signal) => <DetailForm stamp={stamp} submitLabel={title} onSubmit={async (form) => {
    const id = identifier.safeParse(unit?.id ?? form.get('organization_id'))
    const input = organizationInput.safeParse({
      name: form.get('name'), parent: form.get('parent'), active: form.has('active'),
    })
    if (!id.success || !input.success) throw new Error(translate('ui.invalid_organization_fields'))
    try {
      return await setOrganization(target, id.data, input.data, unit?.revision ?? '0', signal)
    } catch (error) {
      if (error instanceof ConsoleRequestError && error.status === 404) throw new Error(translate('ui.organization_parent_missing'))
      if (error instanceof ConsoleRequestError && error.status === 409) throw new Error(translate('ui.organization_hierarchy_conflict'))
      throw error
    }
  }} onSaved={() => { closeDetail(); refresh() }}>
    <label>{translate('ui.organization_id')}<input name="organization_id" maxLength={128} required defaultValue={unit?.id} readOnly={Boolean(unit)} /></label>
    <label>{translate('ui.organization_name')}<input name="name" maxLength={256} required defaultValue={unit?.name} /></label>
    <label>{translate('ui.organization_parent_optional')}<input name="parent" maxLength={128} defaultValue={unit?.parent} /></label>
    <label><input name="active" type="checkbox" defaultChecked={unit?.active ?? true} />{translate('ui.tenant_organization_active')}</label>
  </DetailForm>)
}
