import type { DetailField } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import type { readNativeLNMPPackagePlan } from './package-schema'

export function nativeLNMPPackageFields(plan: NonNullable<ReturnType<typeof readNativeLNMPPackagePlan>>): DetailField[] {
  return [
    [translate('delivery.runtime_host'), <code>{plan.host_sha256}</code>],
    [translate('delivery.lnmp_packages_fixed_versions'), <ul>{Object.entries(plan.packages).map(([name, version]) =>
      <li key={name}><code>{name}={version}</code></li>)}</ul>],
    [translate('delivery.lnmp_packages_changes'), plan.installed
      ? translate('delivery.lnmp_packages_current') : <pre>{plan.changes.join('\n')}</pre>],
  ]
}
