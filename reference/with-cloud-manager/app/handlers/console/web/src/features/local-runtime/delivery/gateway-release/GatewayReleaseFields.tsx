import type { DetailField } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import type { GatewayReleasePreview } from './schema'

export function gatewayReleaseFields(preview: GatewayReleasePreview): DetailField[] {
  const fields: DetailField[] = [[translate('gateway_release.changes'), <ul>{preview.changes.map(({ domain, action, diff }) =>
    <li key={domain}>
      {action === 'adopt' ? translate('gateway_release.adopt_domain', domain)
        : action === 'add' ? translate('gateway_release.add_domain', domain) : translate('gateway_release.update_domain', domain)}
      {diff && <ul>
        {diff.backend && <li>{translate('gateway_release.backend_changed')}</li>}
        {diff.routing && <li>{translate('gateway_release.routing_changed')}</li>}
        {diff.access && <li>
          {translate('gateway_release.access_changed', diff.access.before, diff.access.after, diff.access.added, diff.access.removed)}
          {diff.access.reordered && <div>{translate('gateway_release.access_reordered')}</div>}
        </li>}
      </ul>}
    </li>)}</ul>]]
  if (preview.project_origins) fields.push([
    translate('gateway_release.project_origins'), <ul>{preview.project_origins.map((origin) =>
      <li key={origin.domain}><bdi>{origin.domain}</bdi> · <bdi>{origin.project}</bdi> · <code>{origin.version}</code>
        <div><code>{origin.revision_sha256}</code></div>
      </li>)}</ul>,
  ])
  return fields
}
