import { translate } from '../../../shared/i18n/runtime'
import { DetailFields } from '../../../shared/components/DetailFields'
import type { Member } from './schema'

export function MemberFields({ member }: { member: Member }) {
  return <DetailFields fields={[
    [translate('ui.virtual_machine'), member.vm_id], [translate('ui.virtual_machine_version'), member.vm_revision], [translate('ui.backup_image'), member.image_id],
    [translate('ui.evidence_sha_256'), member.evidence_sha256], [translate('ui.request_a_valid_backup_reply'), member.require_verified_backup ? translate('ui.yes_b5141d3d') : translate('ui.yes')],
  ]} />
}
