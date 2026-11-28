import { ConsoleRequestError } from '../../../shared/api/requests'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { closeDetail, openDetail } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'
import { createTenantProject, tenantProjectInput } from './api'

export function openTenantProjectCreate(target: string, principal: string, refresh: () => void) {
  openDetail(translate('ui.create_tenant_project'), (stamp, signal) => <DetailForm
    stamp={stamp} submitLabel={translate('ui.create_tenant_project')} onSubmit={async (form) => {
      const input = tenantProjectInput.safeParse({
        id: form.get('project_id'), initial_admin: form.get('initial_admin'), organization: form.get('organization'),
      })
      if (!input.success) throw new Error(translate('ui.tenant_project_identifiers_invalid'))
      try {
        return await createTenantProject(target, input.data, signal)
      } catch (error) {
        if (error instanceof ConsoleRequestError && error.status === 404) {
          throw new Error(input.data.organization ? translate('ui.tenant_project_admin_or_organization_missing')
            : translate('ui.tenant_project_initial_admin_missing'))
        }
        if (error instanceof ConsoleRequestError && error.status === 409) {
          throw new Error(input.data.organization ? translate('ui.tenant_project_id_or_organization_conflict')
            : translate('ui.tenant_project_id_conflicts'))
        }
        throw error
      }
    }} onSaved={() => {
      closeDetail()
      refresh()
    }}>
    <label>{translate('ui.project_id')}<input name="project_id" maxLength={128} required /></label>
    <label>{translate('ui.tenant_project_initial_admin')}<input name="initial_admin" maxLength={128} defaultValue={principal} required /></label>
    <label>{translate('ui.organization_id_optional')}<input name="organization" maxLength={128} /></label>
  </DetailForm>)
}
