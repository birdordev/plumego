import { DetailFields, type DetailField } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import type { ComposeUninstall } from './uninstall'

export function ComposeUninstallDetails({ resources, complete = false }: { resources: ComposeUninstall; complete?: boolean }) {
  const fields: DetailField[] = []
  if (resources.containers?.length) fields.push([
    complete ? translate('compose_uninstall.removed_containers') : translate('compose_uninstall.remove_containers'),
    <ResourceObjects objects={resources.containers} />,
  ])
  if (resources.networks?.length) fields.push([
    complete ? translate('compose_uninstall.removed_networks') : translate('compose_uninstall.remove_networks'),
    <ResourceObjects objects={resources.networks} />,
  ])
  if (resources.retained_volumes?.length) fields.push([translate('compose_uninstall.retained_volumes'),
    <ResourceObjects objects={resources.retained_volumes} hideIDs />,
  ])
  if (resources.external_networks?.length) fields.push([translate('compose_uninstall.external_networks'),
    <ResourceObjects objects={resources.external_networks} />,
  ])
  const title = complete ? translate('compose_uninstall.readback') : translate('compose_uninstall.scope')
  return <section aria-label={title}>
    <h4>{title}</h4>
    {!complete && <p>{translate('compose_uninstall.impact')}</p>}
    <DetailFields fields={fields} />
  </section>
}

function ResourceObjects({ objects, hideIDs = false }: { objects: { name: string; id: string }[]; hideIDs?: boolean }) {
  return <ul>{objects.map(({ name, id }) => <li key={id}><bdi>{name}</bdi>{!hideIDs && <> <code>{id}</code></>}</li>)}</ul>
}
