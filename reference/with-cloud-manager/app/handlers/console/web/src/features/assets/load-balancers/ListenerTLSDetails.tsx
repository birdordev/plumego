import { translate } from '@/shared/i18n/runtime'
import { DetailFields, type DetailField } from '@/shared/components/DetailFields'
import type { ListenerTLS } from './schema'

export function ListenerTLSDetails({ tls }: { tls: ListenerTLS }) {
  const { security_policy, server_certificate_configured, client_ca_configured, mutual_authentication } = tls
  const fields: DetailField[] = []
  if (security_policy) fields.push([translate('ui.load_balancer_tls_security_policy'), security_policy])
  const bindings = [
    [translate('ui.load_balancer_tls_server_certificate'), server_certificate_configured],
    [translate('ui.load_balancer_tls_client_ca'), client_ca_configured],
  ] as const
  for (const [label, configured] of bindings) {
    if (configured !== undefined) {
      fields.push([label, configured ? translate('ui.load_balancer_tls_configured') : translate('ui.load_balancer_tls_not_configured')])
    }
  }
  if (mutual_authentication !== undefined) {
    fields.push([translate('ui.load_balancer_tls_mutual_authentication'), mutual_authentication ? translate('ui.enabled') : translate('ui.disabled')])
  }
  return fields.length ? <DetailFields fields={fields} /> : null
}
