import { translate } from '../../../shared/i18n/runtime'
import { SelectField } from '../../../shared/components/SelectField'
import { ownershipOptions } from '../ownership/labels'

const kinds = [
  ['', translate('ui.all_types')], ['instance', translate('ui.instance')], ['bare-metal', translate('ui.naked_metal_servers')], ['volume', translate('ui.volume')], ['snapshot', translate('ui.a_cloud_screenshot')],
  ['network', translate('ui.network')], ['subnet', translate('ui.subnet')], ['elastic-ip', translate('ui.elastic_ip')], ['load-balancer', translate('ui.load_balance')],
  ['dns-zone', translate('ui.dns_trust_area')], ['database-instance', translate('ui.host_database')], ['cache-instance', translate('ui.host_cache')],
  ['kubernetes-cluster', translate('ui.kubernetes_cluster')], ['object-bucket', translate('ui.object_storage_drum')], ['security-group', translate('ui.security_team')], ['security-group-rule', translate('ui.security_team_rules')],
  ['image', translate('ui.image')], ['region', translate('ui.geographical_data_centre')], ['zone', translate('ui.availability_zone')],
] as const

export function AssetFilters({ values }: { values: URLSearchParams }) {
  return <>
    <label>{translate('ui.resources_search')}<input name="q" defaultValue={values.get('q') ?? ''} maxLength={256} placeholder={translate('ui.name_id_domain_name_or_address')} /></label>
    <label>{translate('ui.account')}<input name="account" defaultValue={values.get('account') ?? ''} maxLength={128} /></label>
    <label>{translate('ui.region')}<input name="region" defaultValue={values.get('region') ?? ''} maxLength={256} /></label>
    <SelectField label={translate('ui.type')} name="kind" initialValue={values.get('kind')} options={kinds} />
    <SelectField label={translate('ui.asset_ownership')} name="ownership" initialValue={values.get('ownership')} options={ownershipOptions} />
  </>
}
