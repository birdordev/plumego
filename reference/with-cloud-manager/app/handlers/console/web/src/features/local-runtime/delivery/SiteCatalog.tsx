import { useState, type FormEvent } from 'react'
import { canExecute } from '@/features/session/project'
import { downloadBlob } from '@/shared/api/download'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'
import { makeLNMPSpec, readSiteCatalog } from './site-catalog'

const titles: Readonly<Partial<Record<string, string>>> = {
  'web': translate('delivery.template_web'),
  'static-site': translate('delivery.template_static'),
  'web-postgres': translate('delivery.template_postgres'),
  'lnmp': translate('delivery.template_lnmp'),
}

export function SiteCatalog({ connector, observedAt }: { connector: string; observedAt?: string }) {
  const target = useResourceRead(connector + '/delivery-catalog', readSiteCatalog)
  if (target.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (target.state === 'error') return <p role="alert">{requestErrorMessage(target.error)}</p>
  const { compose, kubernetes, status, templates } = target.data
  const online = status === 'online'
  return <section>
    <h3>{translate('delivery.site_catalog')}</h3>
    <p>{translate('delivery.catalog_observed', dateText(observedAt))}</p>
    <ConsoleTable columns={[translate('ui.name'), translate('delivery.site_target')]} rows={templates.map(({ name }) => {
      const available = online && (compose || (kubernetes && name !== 'lnmp'))
      return {
        key: name,
        cells: [titles[name] ?? name, available ? translate('delivery.target_observed') : translate('delivery.target_unverified')],
      }
    })} />
    {online && compose && canExecute() ? <details>
      <summary>{translate('delivery.prepare_lnmp')}</summary>
      <LNMPForm />
    </details> : null}
  </section>
}

const fields = [
  { name: 'name', label: translate('delivery.site_name') },
  { name: 'version', label: translate('pod.release_version') },
  { name: 'image', label: translate('delivery.nginx_image') },
  { name: 'php_image', label: translate('delivery.php_image') },
  { name: 'mysql_image', label: translate('delivery.mysql_image') },
  { name: 'database', label: translate('delivery.database_name') },
  { name: 'database_user', label: translate('delivery.database_user') },
  { name: 'content', label: translate('delivery.content_volume') },
  { name: 'database_credentials', label: translate('delivery.database_credentials') },
  { name: 'admin_credentials', label: translate('delivery.admin_credentials') },
]

function LNMPForm() {
  const [invalid, setInvalid] = useState(false)
  function prepare(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const app = makeLNMPSpec(new FormData(event.currentTarget))
    setInvalid(!app)
    if (app) downloadBlob(new Blob([JSON.stringify(app, null, 2) + '\n'], { type: 'application/json' }), app.name + '.json')
  }
  return <form onSubmit={prepare}>
    <p>{translate('delivery.prepare_lnmp_help')}</p>
    {fields.map(({ name, label }) => <label key={name}>{label}<input required name={name} maxLength={300} /></label>)}
    <label>{translate('traffic.access_log_volume')}<input name="access_log_volume" maxLength={63} /></label>
    {invalid ? <p role="alert">{translate('delivery.invalid_lnmp')}</p> : null}
    <button type="submit">{translate('delivery.export_site_spec')}</button>
  </form>
}
