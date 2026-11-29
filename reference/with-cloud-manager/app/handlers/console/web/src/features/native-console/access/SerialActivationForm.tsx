import { translate } from '../../../shared/i18n/runtime'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { clockTime } from '../../../shared/display/time'
import { grantsCollection } from '../grants/collection'
import { SerialKeyField } from '../SerialKeyField'
import { activateSerialKey } from './api'

export function SerialActivationForm({ target, revision, stamp }: { target: string; revision: number; stamp: number }) {
  return <DetailForm stamp={stamp} submitLabel={translate('ui.issue_a_serial_public_key')}
    onSubmit={(data) => activateSerialKey(target, revision, formText(data, 'ssh_public_key').trim())} onSaved={({ ssh }) => {
    void grantsCollection.refresh()
    const { host, username, port, valid_until: until } = ssh
    const command = `ssh -o StrictHostKeyChecking=yes -o IdentitiesOnly=yes -i /path/to/private-key -p ${port} ${username}@${host}`
    openDetail(translate('ui.aws_serial_console_public_key_issued'), () => <>
      <p>{translate('ui.serial_connection_deadline', clockTime(until))}</p>
      <code dir="ltr">{command}</code>
    </>)
  }}>
    <p>{translate('ui.please_use_the_corresponding_local_private_key_connection_immedia')}</p>
    <SerialKeyField />
  </DetailForm>
}
