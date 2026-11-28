import { ConsoleRequestError } from '../../../shared/api/requests'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { closeDetail, openDetail } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'
import { optionalOrganization, setProjectOrganization, type ProjectOrganization } from './api'

export function openProjectOrganizationForm(target: string, assignment: ProjectOrganization, refresh: () => void) {
  const title = translate('ui.change_project_organization')
  openDetail(title, (stamp, signal) => <DetailForm stamp={stamp} submitLabel={title} onSubmit={async (form) => {
    const organization = optionalOrganization.safeParse(form.get('organization'))
    if (!organization.success) throw new Error(translate('ui.invalid_organization_fields'))
    try {
      return await setProjectOrganization(target + '/' + encodeURIComponent(assignment.id) + '/organization',
        organization.data, assignment.organization_revision, signal)
    } catch (error) {
      if (error instanceof ConsoleRequestError && (error.status === 404 || error.status === 409)) {
        throw new Error(translate('ui.project_organization_unavailable'))
      }
      throw error
    }
  }} onSaved={() => { closeDetail(); refresh() }}>
    <label>{translate('ui.project_id')}<input value={assignment.id} readOnly /></label>
    <label>{translate('ui.organization_id_optional')}<input name="organization" maxLength={128} defaultValue={assignment.organization} /></label>
  </DetailForm>)
}
