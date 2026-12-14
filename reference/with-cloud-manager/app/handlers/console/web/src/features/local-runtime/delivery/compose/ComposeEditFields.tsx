import { translate } from '@/shared/i18n/runtime'
import { composeEditableServices, restartPolicies } from './configuration-draft'

export function ComposeEditFields({ template, disabled }: { template: string; disabled: boolean }) {
  const serviceLabels = {
    web: translate('compose_edit.web'),
    database: translate('compose_edit.database'),
    php: translate('compose_edit.php'),
  }
  const restartLabels = {
    'unless-stopped': translate('compose_edit.restart_unless_stopped'),
    'always': translate('compose_edit.restart_always'),
    'on-failure': translate('compose_edit.restart_failure'),
    'no': translate('compose_edit.restart_no'),
  }
  return <div>
    <p>{translate('compose_edit.inherit_help')}</p>
    {template === 'static-site' && <label>{translate('compose_edit.site_title')}
      <input name="site_title" type="text" maxLength={120} disabled={disabled} />
    </label>}
    {composeEditableServices(template).map((service) =>
      <fieldset key={service} disabled={disabled}>
        <legend>{serviceLabels[service]}</legend>
        <label>{translate('compose_edit.cpu')}
          <input type="number" name={service + '_cpu'} min={100} max={32000} step={1} />
        </label>
        <label>{translate('compose_edit.memory')}
          <input type="number" name={service + '_memory'} min={64} max={65536} step={1} />
        </label>
        <label>{translate('compose_edit.restart')}
          <select name={service + '_restart'}>
            <option value="">{translate('compose_edit.inherit')}</option>
            {restartPolicies.map((policy) => <option key={policy} value={policy}>{restartLabels[policy]}</option>)}
          </select>
        </label>
      </fieldset>)}
  </div>
}
