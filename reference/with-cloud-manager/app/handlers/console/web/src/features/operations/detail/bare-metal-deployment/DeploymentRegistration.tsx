import { translate, translateRich } from '../../../../shared/i18n/runtime'
import { DetailForm } from '../../../../shared/detail/DetailForm'
import { formText } from '../../../../shared/detail/form-values'
import { registerDeployment } from './api'
import { registrationSchema } from './schema'

type Props = { project: string; stage: string; boot: string; stamp: number; reload: () => void }

export function DeploymentRegistration({ project, stage, boot, stamp, reload }: Props) {
  async function submit(form: FormData) {
    const parsed = registrationSchema.safeParse({
      stage_operation: stage,
      boot_operation: boot,
      installer_id: formText(form, 'installer').trim(),
      image_sha256: formText(form, 'image').trim().toLowerCase(),
    })
    if (!parsed.success) throw new Error(translate('ui.enter_a_valid_installer_service_principal_id_and_a_64_character_i'))
    return registerDeployment(project, parsed.data)
  }

  return <>
    <p>{translateRich('ui.bare_metal_pxe_stage', <code>{stage}</code>)}</p>
    <p>{translate('ui.after_registration_an_independent_approver_verifies_and_approves')}</p>
    <DetailForm stamp={stamp} submitLabel={translate('ui.registration_and_deployment')} onSubmit={submit} onSaved={reload}>
      <label>{translate('ui.installer_service_subject_id')}<input name="installer" autoComplete="off" required maxLength={128} /></label>
      <label>{translate('ui.installation_of_images_sha_256')}<input name="image" autoComplete="off" spellCheck={false} required maxLength={64} /></label>
    </DetailForm>
  </>
}
