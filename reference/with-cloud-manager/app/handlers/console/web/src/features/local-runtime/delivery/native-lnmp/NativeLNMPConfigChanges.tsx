import { translate } from '@/shared/i18n/runtime'
import type { NativeLNMPConfigDiff } from '../native-lnmp'

const labels = {
  document_root: translate('native_lnmp_diff.document_root'),
  configuration_directory: translate('native_lnmp_diff.configuration_directory'),
  nginx_configuration: translate('native_lnmp_diff.nginx_configuration'),
  php_fpm_configuration: translate('native_lnmp_diff.php_fpm_configuration'),
  mysql_configuration: translate('native_lnmp_diff.mysql_configuration'),
  nginx_unit: translate('native_lnmp_diff.nginx_unit'),
  php_fpm_unit: translate('native_lnmp_diff.php_fpm_unit'),
  mysql_unit: translate('native_lnmp_diff.mysql_unit'),
  access_log: translate('native_lnmp_diff.access_log'),
  nginx_binary: translate('native_lnmp_diff.nginx_binary'),
  php_binary: translate('native_lnmp_diff.php_binary'),
  mysql_binary: translate('native_lnmp_diff.mysql_binary'),
  php_ini: translate('native_lnmp_diff.php_ini'),
} satisfies Record<keyof NativeLNMPConfigDiff, string>

export function NativeLNMPConfigChanges({ changes }: { changes: NativeLNMPConfigDiff }) {
  const keys = Object.keys(labels) as (keyof NativeLNMPConfigDiff)[]
  return <ul>{keys.filter((key) => changes[key]).map((key) => <li key={key}>{labels[key]}</li>)}</ul>
}
