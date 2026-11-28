import { translate } from '../../shared/i18n/runtime'
export function SerialKeyField() {
  return <label>{translate('ui.openssh_rsa_public_key_pub')}<textarea name="ssh_public_key" rows={3} maxLength={4096} required spellCheck={false} />
  </label>
}
